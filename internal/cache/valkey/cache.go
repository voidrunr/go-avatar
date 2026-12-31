package valkey

import (
	"context"
	"fmt"
	"time"

	"github.com/valkey-io/valkey-go"
	"github.com/voidrunr/go-avatar/internal/resilience"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

type Cache struct {
	client  valkey.Client
	breaker *resilience.Breaker
}

func New(addr, password string, db int) (*Cache, error) {
	client, err := valkey.NewClient(valkey.ClientOption{
		InitAddress: []string{addr},
		Password:    password,
		SelectDB:    db,
	})
	if err != nil {
		return nil, fmt.Errorf("valkey client: %w", err)
	}
	return &Cache{client: client, breaker: resilience.New(resilience.Config{Name: "valkey"})}, nil
}

func (c *Cache) record(ctx context.Context, permit *resilience.Permit, err error) {
	if permit == nil {
		return
	}
	switch {
	case resilience.IsCanceled(ctx, err):
		permit.Cancel()
	case err == nil:
		permit.Success()
	default:
		permit.Failure()
	}
}

func (c *Cache) Close() { c.client.Close() }

func (c *Cache) Get(ctx context.Context, key string) (_ []byte, _ bool, retErr error) {
	permit, err := c.breaker.Allow()
	if err != nil {
		return nil, false, err
	}
	defer func() { c.record(ctx, permit, retErr) }()
	ctx, span := otel.Tracer("go-avatar/cache/valkey").Start(ctx, "valkey.get")
	defer span.End()
	span.SetAttributes(attribute.String("db.system", "valkey"), attribute.String("db.operation", "GET"))
	cmd := c.client.B().Get().Key(key).Build()
	resp := c.client.Do(ctx, cmd)
	if err := resp.Error(); err != nil {
		if valkey.IsValkeyNil(err) {
			return nil, false, nil
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, false, err
	}
	b, err := resp.AsBytes()
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, false, err
	}
	return b, true, nil
}

func (c *Cache) Set(ctx context.Context, key string, value []byte, ttl time.Duration) (retErr error) {
	permit, err := c.breaker.Allow()
	if err != nil {
		return err
	}
	defer func() { c.record(ctx, permit, retErr) }()
	ctx, span := otel.Tracer("go-avatar/cache/valkey").Start(ctx, "valkey.set")
	defer span.End()
	span.SetAttributes(attribute.String("db.system", "valkey"), attribute.String("db.operation", "SET"))
	cmd := c.client.B().Set().Key(key).Value(valkey.BinaryString(value)).Ex(ttl).Build()
	err = c.client.Do(ctx, cmd).Error()
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	return err
}

func (c *Cache) Delete(ctx context.Context, key string) (retErr error) {
	permit, err := c.breaker.Allow()
	if err != nil {
		return err
	}
	defer func() { c.record(ctx, permit, retErr) }()
	ctx, span := otel.Tracer("go-avatar/cache/valkey").Start(ctx, "valkey.del")
	defer span.End()
	span.SetAttributes(attribute.String("db.system", "valkey"), attribute.String("db.operation", "DEL"))
	cmd := c.client.B().Del().Key(key).Build()
	err = c.client.Do(ctx, cmd).Error()
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	return err
}

var allowScript = valkey.NewLuaScript(`local key = KEYS[1]
local now = tonumber(ARGV[1])
local refill_ms = tonumber(ARGV[2])
local burst = tonumber(ARGV[3])
local ttl_ms = tonumber(ARGV[4])
local data = redis.call('HMGET', key, 'tokens', 'ts')
local tokens = tonumber(data[1])
local ts = tonumber(data[2])
if tokens == nil then tokens = burst ts = now end
local delta = math.max(0, now - ts)
tokens = math.min(burst, tokens + (delta / refill_ms))
local allowed = 0
local retry_ms = 0
if tokens >= 1 then
  allowed = 1
  tokens = tokens - 1
else
  retry_ms = math.ceil((1 - tokens) * refill_ms)
end
redis.call('HMSET', key, 'tokens', tokens, 'ts', now)
redis.call('PEXPIRE', key, ttl_ms)
return {allowed, retry_ms}`)

func (c *Cache) Allow(ctx context.Context, key string, rps int, burst int, now time.Time) (_ bool, _ time.Duration, retErr error) {
	permit, err := c.breaker.Allow()
	if err != nil {
		return false, 0, err
	}
	defer func() { c.record(ctx, permit, retErr) }()
	ctx, span := otel.Tracer("go-avatar/cache/valkey").Start(ctx, "valkey.rate_limit")
	defer span.End()
	span.SetAttributes(attribute.String("db.system", "valkey"), attribute.String("db.operation", "EVAL"))
	refillMS := max(int64(time.Second/time.Millisecond)/int64(rps), 1)
	ttlMS := int64(burst) * 2000
	resp := allowScript.Exec(ctx, c.client, []string{key}, []string{
		fmt.Sprintf("%d", now.UnixMilli()),
		fmt.Sprintf("%d", refillMS),
		fmt.Sprintf("%d", burst),
		fmt.Sprintf("%d", ttlMS),
	})
	fail := func(err error) (bool, time.Duration, error) {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return false, 0, err
	}
	if err := resp.Error(); err != nil {
		return fail(err)
	}
	arr, err := resp.ToArray()
	if err != nil || len(arr) < 2 {
		return fail(fmt.Errorf("unexpected rate limit response"))
	}
	allowed, err := arr[0].AsInt64()
	if err != nil {
		return fail(err)
	}
	retryMS, err := arr[1].AsInt64()
	if err != nil {
		return fail(err)
	}
	return allowed == 1, time.Duration(retryMS) * time.Millisecond, nil
}

func (c *Cache) Ping(ctx context.Context) (retErr error) {
	permit, err := c.breaker.Allow()
	if err != nil {
		return err
	}
	defer func() { c.record(ctx, permit, retErr) }()
	ctx, span := otel.Tracer("go-avatar/cache/valkey").Start(ctx, "valkey.ping")
	defer span.End()
	err = c.client.Do(ctx, c.client.B().Ping().Build()).Error()
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	return err
}

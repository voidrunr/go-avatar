package valkey

import (
	"context"
	"fmt"
	"time"

	"github.com/valkey-io/valkey-go"
)

type Cache struct {
	client valkey.Client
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
	return &Cache{client: client}, nil
}

func (c *Cache) Close() { c.client.Close() }

func (c *Cache) Get(ctx context.Context, key string) ([]byte, bool, error) {
	cmd := c.client.B().Get().Key(key).Build()
	resp := c.client.Do(ctx, cmd)
	if err := resp.Error(); err != nil {
		if valkey.IsValkeyNil(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	b, err := resp.AsBytes()
	if err != nil {
		return nil, false, err
	}
	return b, true, nil
}

func (c *Cache) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	cmd := c.client.B().Set().Key(key).Value(valkey.BinaryString(value)).Ex(ttl).Build()
	return c.client.Do(ctx, cmd).Error()
}

func (c *Cache) Delete(ctx context.Context, key string) error {
	cmd := c.client.B().Del().Key(key).Build()
	return c.client.Do(ctx, cmd).Error()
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

func (c *Cache) Allow(ctx context.Context, key string, rps int, burst int, now time.Time) (bool, time.Duration, error) {
	refillMS := max(int64(time.Second/time.Millisecond)/int64(rps), 1)
	ttlMS := int64(burst) * 2000
	resp := allowScript.Exec(ctx, c.client, []string{key}, []string{
		fmt.Sprintf("%d", now.UnixMilli()),
		fmt.Sprintf("%d", refillMS),
		fmt.Sprintf("%d", burst),
		fmt.Sprintf("%d", ttlMS),
	})
	if err := resp.Error(); err != nil {
		return false, 0, err
	}
	arr, err := resp.ToArray()
	if err != nil || len(arr) < 2 {
		return false, 0, fmt.Errorf("unexpected rate limit response")
	}
	allowed, err := arr[0].AsInt64()
	if err != nil {
		return false, 0, err
	}
	retryMS, err := arr[1].AsInt64()
	if err != nil {
		return false, 0, err
	}
	return allowed == 1, time.Duration(retryMS) * time.Millisecond, nil
}

func (c *Cache) Ping(ctx context.Context) error {
	return c.client.Do(ctx, c.client.B().Ping().Build()).Error()
}

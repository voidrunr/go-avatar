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

func (c *Cache) Incr(ctx context.Context, key string, window time.Duration) (int64, error) {
	// Simple fixed window counter.
	incr := c.client.B().Incr().Key(key).Build()
	n, err := c.client.Do(ctx, incr).AsInt64()
	if err != nil {
		return 0, err
	}
	if n == 1 {
		expire := c.client.B().Expire().Key(key).Seconds(int64(window.Seconds())).Build()
		_ = c.client.Do(ctx, expire).Error()
	}
	return n, nil
}

func (c *Cache) Ping(ctx context.Context) error {
	return c.client.Do(ctx, c.client.B().Ping().Build()).Error()
}

// Package redisstore implements session.Store on Redis.
package redisstore

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

type Store struct{ RDB redis.UniversalClient }

func (s Store) Put(ctx context.Context, key, value string, ttl time.Duration) error {
	return s.RDB.Set(ctx, key, value, ttl).Err()
}

func (s Store) Take(ctx context.Context, key string) (string, bool, error) {
	v, err := s.RDB.GetDel(ctx, key).Result()
	if errors.Is(err, redis.Nil) {
		return "", false, nil
	}
	return v, err == nil, err
}

func (s Store) Delete(ctx context.Context, key string) error {
	return s.RDB.Del(ctx, key).Err()
}

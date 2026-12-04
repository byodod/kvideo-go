package api

import (
	"sync"
	"time"
)

// ttlCache is a tiny generic TTL cache used for detail and Douban responses.
type ttlCache[T any] struct {
	mu   sync.Mutex
	ttl  time.Duration
	data map[string]ttlItem[T]
}

type ttlItem[T any] struct {
	val T
	exp time.Time
}

func newTTLCache[T any](ttl time.Duration) *ttlCache[T] {
	return &ttlCache[T]{ttl: ttl, data: map[string]ttlItem[T]{}}
}

func (c *ttlCache[T]) Get(key string) (T, bool) {
	var zero T
	if c == nil {
		return zero, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	it, ok := c.data[key]
	if !ok || time.Now().After(it.exp) {
		if ok {
			delete(c.data, key)
		}
		return zero, false
	}
	return it.val, true
}

func (c *ttlCache[T]) Put(key string, val T) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.data[key] = ttlItem[T]{val: val, exp: time.Now().Add(c.ttl)}
	// Opportunistic cleanup.
	if len(c.data) > 512 {
		now := time.Now()
		for k, v := range c.data {
			if now.After(v.exp) {
				delete(c.data, k)
			}
		}
	}
}

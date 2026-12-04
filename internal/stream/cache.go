package stream

import (
	"container/list"
	"sync"
	"time"
)

// Cache is a byte-bounded LRU used to keep recently played media segments so
// that seeking backwards and segment retries do not hit the origin again.
type Cache struct {
	mu       sync.Mutex
	maxBytes int64
	curBytes int64
	ttl      time.Duration
	ll       *list.List
	items    map[string]*list.Element
}

type cacheEntry struct {
	key     string
	data    []byte
	ctype   string
	expires time.Time
}

// NewCache builds an LRU with the given byte budget and TTL.
func NewCache(maxBytes int64, ttl time.Duration) *Cache {
	if maxBytes <= 0 {
		return nil
	}
	return &Cache{
		maxBytes: maxBytes,
		ttl:      ttl,
		ll:       list.New(),
		items:    map[string]*list.Element{},
	}
}

// Get returns a cached segment.
func (c *Cache) Get(key string) ([]byte, string, bool) {
	if c == nil {
		return nil, "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return nil, "", false
	}
	ent := el.Value.(*cacheEntry)
	if time.Now().After(ent.expires) {
		c.removeLocked(el)
		return nil, "", false
	}
	c.ll.MoveToFront(el)
	return ent.data, ent.ctype, true
}

// Put stores a segment if it fits the budget.
func (c *Cache) Put(key string, data []byte, ctype string) {
	if c == nil || int64(len(data)) > c.maxBytes/4 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.removeLocked(el)
	}
	ent := &cacheEntry{key: key, data: data, ctype: ctype, expires: time.Now().Add(c.ttl)}
	el := c.ll.PushFront(ent)
	c.items[key] = el
	c.curBytes += int64(len(data))
	for c.curBytes > c.maxBytes {
		back := c.ll.Back()
		if back == nil {
			break
		}
		c.removeLocked(back)
	}
}

func (c *Cache) removeLocked(el *list.Element) {
	ent := el.Value.(*cacheEntry)
	c.ll.Remove(el)
	delete(c.items, ent.key)
	c.curBytes -= int64(len(ent.data))
}

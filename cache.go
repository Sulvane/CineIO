package main

import (
	"container/list"
	"sync"
	"time"
)

type cacheItem[V any] struct {
	key     string
	value   V
	expires time.Time
}

type cache[V any] struct {
	mu    sync.Mutex
	max   int
	ttl   time.Duration
	now   func() time.Time
	items map[string]*list.Element
	order *list.List
}

func newCache[V any](max int, ttl time.Duration, now func() time.Time) *cache[V] {
	return &cache[V]{max: max, ttl: ttl, now: now, items: make(map[string]*list.Element), order: list.New()}
}

func (c *cache[V]) get(key string) (V, bool) {
	var zero V
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return zero, false
	}
	item := el.Value.(*cacheItem[V])
	if c.ttl > 0 && !c.now().Before(item.expires) {
		delete(c.items, key)
		c.order.Remove(el)
		return zero, false
	}
	c.order.MoveToFront(el)
	return item.value, true
}

func (c *cache[V]) set(key string, value V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var expires time.Time
	if c.ttl > 0 {
		expires = c.now().Add(c.ttl)
	}
	if el, ok := c.items[key]; ok {
		item := el.Value.(*cacheItem[V])
		item.value, item.expires = value, expires
		c.order.MoveToFront(el)
		return
	}
	for c.order.Len() >= c.max {
		back := c.order.Back()
		item := back.Value.(*cacheItem[V])
		delete(c.items, item.key)
		c.order.Remove(back)
	}
	c.items[key] = c.order.PushFront(&cacheItem[V]{key: key, value: value, expires: expires})
}

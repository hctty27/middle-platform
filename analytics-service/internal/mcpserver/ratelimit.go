package mcpserver

import (
	"sync"
	"time"
)

type keyBucket struct {
	windowStart time.Time
	count       int
}

// RateLimiter 提供按 key_id 的固定分钟窗口限流。
type RateLimiter struct {
	mu      sync.Mutex
	buckets map[uint64]*keyBucket
	nowFunc func() time.Time
}

func NewRateLimiter() *RateLimiter {
	return &RateLimiter{
		buckets: make(map[uint64]*keyBucket),
		nowFunc: time.Now,
	}
}

func (l *RateLimiter) Allow(keyID uint64, limitPerMin int) bool {
	if limitPerMin <= 0 {
		limitPerMin = 60
	}
	now := l.nowFunc()
	l.mu.Lock()
	defer l.mu.Unlock()

	b, ok := l.buckets[keyID]
	if !ok || now.Sub(b.windowStart) >= time.Minute {
		l.buckets[keyID] = &keyBucket{windowStart: now, count: 1}
		return true
	}
	if b.count >= limitPerMin {
		return false
	}
	b.count++
	return true
}

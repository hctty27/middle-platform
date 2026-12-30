package query

import (
	"container/list"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
)

const (
	defaultCacheMaxEntries = 512
	realtimeCacheTTL       = 30 * time.Second
	todayRangeCacheTTL     = 45 * time.Second
	historyRangeCacheTTL   = 10 * time.Minute
	serverListCacheTTL     = 5 * time.Minute
	professionNameCacheTTL = 10 * time.Minute
)

// queryCache 为高频运营看板提供有界 LRU + TTL 内存缓存与并发 singleflight 合并。
// 同一筛选条件下 100 人并发刷新只会向 ClickHouse 发出 1 次真实查询；
// 采用引用计数取消机制：单个调用方取消不会中断其他仍在等待的调用方，全部调用方取消时立即取消底层 ClickHouse 查询。
type queryCache struct {
	mu         sync.Mutex
	maxEntries int
	now        func() time.Time
	ll         *list.List
	items      map[string]*list.Element
	flights    map[string]*cacheFlight
}

type cacheEntry struct {
	key       string
	value     any
	expiresAt time.Time
}

type cacheFlight struct {
	done    chan struct{}
	val     any
	err     error
	waiters int
	cancel  context.CancelFunc
}

func newQueryCache(maxEntries int, nowFn func() time.Time) *queryCache {
	if maxEntries <= 0 {
		maxEntries = defaultCacheMaxEntries
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	return &queryCache{
		maxEntries: maxEntries,
		now:        nowFn,
		ll:         list.New(),
		items:      make(map[string]*list.Element, maxEntries),
		flights:    make(map[string]*cacheFlight),
	}
}

func (c *queryCache) get(key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return nil, false
	}
	ent := el.Value.(*cacheEntry)
	if !c.now().Before(ent.expiresAt) {
		c.ll.Remove(el)
		delete(c.items, key)
		return nil, false
	}
	c.ll.MoveToFront(el)
	return ent.value, true
}

func (c *queryCache) set(key string, val any, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	exp := c.now().Add(ttl)
	if el, ok := c.items[key]; ok {
		ent := el.Value.(*cacheEntry)
		ent.value = val
		ent.expiresAt = exp
		c.ll.MoveToFront(el)
		return
	}
	el := c.ll.PushFront(&cacheEntry{key: key, value: val, expiresAt: exp})
	c.items[key] = el
	for c.ll.Len() > c.maxEntries {
		back := c.ll.Back()
		if back == nil {
			break
		}
		c.ll.Remove(back)
		delete(c.items, back.Value.(*cacheEntry).key)
	}
}

func cachedDo[T any](ctx context.Context, s *Service, key string, ttl time.Duration, fn func(context.Context) (T, error)) (T, error) {
	var zero T
	if s == nil || s.cache == nil || ttl <= 0 {
		return fn(ctx)
	}
	if v, ok := s.cache.get(key); ok {
		if typed, ok := v.(T); ok {
			return typed, nil
		}
	}
	c := s.cache
	c.mu.Lock()
	if el, ok := c.items[key]; ok {
		ent := el.Value.(*cacheEntry)
		if c.now().Before(ent.expiresAt) {
			c.ll.MoveToFront(el)
			val := ent.value
			c.mu.Unlock()
			if typed, ok := val.(T); ok {
				return typed, nil
			}
		} else {
			c.ll.Remove(el)
			delete(c.items, key)
		}
	}

	fl, existing := c.flights[key]
	if !existing {
		flightCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		fl = &cacheFlight{
			done:    make(chan struct{}),
			waiters: 1,
			cancel:  cancel,
		}
		c.flights[key] = fl
		c.mu.Unlock()

		go func() {
			defer cancel()
			val, err := fn(flightCtx)
			fl.val = val
			fl.err = err
			if err == nil {
				c.set(key, val, ttl)
			}
			c.mu.Lock()
			if c.flights[key] == fl {
				delete(c.flights, key)
			}
			c.mu.Unlock()
			close(fl.done)
		}()
	} else {
		fl.waiters++
		c.mu.Unlock()
	}

	select {
	case <-fl.done:
		if fl.err != nil {
			return zero, fl.err
		}
		return fl.val.(T), nil
	case <-ctx.Done():
		c.mu.Lock()
		fl.waiters--
		if fl.waiters <= 0 {
			if c.flights[key] == fl {
				delete(c.flights, key)
			}
			fl.cancel()
		}
		c.mu.Unlock()
		return zero, ctx.Err()
	}
}

func (s *Service) rangeCacheTTL(endDate string) time.Duration {
	today := s.nowShanghai().Format("2006-01-02")
	if endDate != "" && endDate < today {
		return historyRangeCacheTTL
	}
	return todayRangeCacheTTL
}

// buildCacheKey 规范化所有影响结果的数据范围、筛选条件与可查期限，杜绝跨租户/跨权限串缓存。
func (s *Service) buildCacheKey(method string, f Filter, extra ...string) string {
	var b strings.Builder
	b.Grow(192)
	b.WriteString(method)
	b.WriteByte('|')
	b.WriteString(strconv.FormatInt(f.GameID, 10))
	b.WriteByte('|')
	b.WriteString(f.Env)
	b.WriteByte('|')
	b.WriteString(f.ScopeClause("original_server_id"))
	b.WriteByte('|')
	b.WriteString(f.ScopeClause(""))
	b.WriteByte('|')
	if minDate, days, limited := f.MinQueryDate(s.nowShanghai()); limited {
		b.WriteString(strconv.Itoa(days))
		b.WriteByte(':')
		b.WriteString(minDate)
	}
	b.WriteByte('|')
	if len(f.ChannelAppIDs) > 0 {
		chs := slices.Clone(f.ChannelAppIDs)
		slices.Sort(chs)
		for i, id := range chs {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(strconv.FormatInt(id, 10))
		}
	}
	b.WriteByte('|')
	if len(f.ServerIDs) > 0 {
		srvs := slices.Clone(f.ServerIDs)
		slices.Sort(srvs)
		for i, srv := range srvs {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(srv)
		}
	}
	b.WriteByte('|')
	if len(f.ServerRanges) > 0 {
		rngs := slices.Clone(f.ServerRanges)
		slices.Sort(rngs)
		for i, rng := range rngs {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(rng)
		}
	}
	for _, ex := range extra {
		b.WriteByte('|')
		b.WriteString(ex)
	}
	return b.String()
}

// orderCreatedAtClauses 为按 paid_at 过滤的 dwd_game_order FINAL 查询补充 created_at 分区裁剪边界。
// 订单支付时间不可能早于创建时间，且绝大多数订单在下单后远小于 30 天内完成支付。
func orderCreatedAtClauses(col, startParam, endParam string) []string {
	out := []string{
		fmt.Sprintf("%s >= toDateTime(@%s, 'Asia/Shanghai') - INTERVAL 30 DAY", col, startParam),
	}
	if endParam != "" {
		out = append(out, fmt.Sprintf("%s < toDateTime(@%s, 'Asia/Shanghai') + INTERVAL 1 DAY", col, endParam))
	}
	return out
}

func orderCreatedAtDateListClauses(col string, dates []string) ([]string, []any) {
	if len(dates) == 0 {
		return nil, nil
	}
	minD, maxD := dates[0], dates[0]
	for _, d := range dates[1:] {
		if d < minD {
			minD = d
		}
		if d > maxD {
			maxD = d
		}
	}
	clauses := []string{
		fmt.Sprintf("%s >= toDateTime(@ord_c_min, 'Asia/Shanghai') - INTERVAL 30 DAY", col),
		fmt.Sprintf("%s < toDateTime(@ord_c_max, 'Asia/Shanghai') + INTERVAL 1 DAY", col),
	}
	args := []any{
		clickhouse.Named("ord_c_min", minD),
		clickhouse.Named("ord_c_max", maxD),
	}
	return clauses, args
}

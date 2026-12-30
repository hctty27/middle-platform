package query

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"hitall.com/middle-platform/analytics-service/internal/auth"
)

func TestQueryCacheTTLAndLRUEviction(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	c := newQueryCache(2, func() time.Time { return now })
	s := &Service{cache: c, now: func() time.Time { return now }}

	var calls int
	fetch := func(v string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) {
			calls++
			return v, nil
		}
	}

	got, err := cachedDo(context.Background(), s, "k1", time.Minute, fetch("v1"))
	if err != nil || got != "v1" || calls != 1 {
		t.Fatalf("first fetch = (%q, %v, calls=%d)", got, err, calls)
	}
	got, err = cachedDo(context.Background(), s, "k1", time.Minute, fetch("v1-new"))
	if err != nil || got != "v1" || calls != 1 {
		t.Fatalf("cache hit failed = (%q, %v, calls=%d)", got, err, calls)
	}

	// Fill capacity (2) and touch k1 so k2 is evicted on k3 insert
	_, _ = cachedDo(context.Background(), s, "k2", time.Minute, fetch("v2"))
	_, _ = cachedDo(context.Background(), s, "k1", time.Minute, fetch("v1"))
	_, _ = cachedDo(context.Background(), s, "k3", time.Minute, fetch("v3"))

	if _, ok := c.get("k2"); ok {
		t.Fatal("expected k2 to be evicted by LRU")
	}
	if _, ok := c.get("k1"); !ok {
		t.Fatal("expected k1 to remain in LRU")
	}

	// Advance clock past TTL
	now = now.Add(2 * time.Minute)
	got, err = cachedDo(context.Background(), s, "k1", time.Minute, fetch("v1-expired"))
	if err != nil || got != "v1-expired" || calls != 4 {
		t.Fatalf("expired entry should re-fetch, got (%q, %v, calls=%d)", got, err, calls)
	}
}

func TestQueryCacheSingleflightAndRefCountedCancel(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	s := &Service{cache: newQueryCache(16, func() time.Time { return now }), now: func() time.Time { return now }}

	// 1) 40 concurrent callers coalesce into 1 backend call
	var backendCalls atomic.Int32
	gate := make(chan struct{})
	const n = 40
	var wg sync.WaitGroup
	wg.Add(n)
	results := make([]int, n)
	for i := 0; i < n; i++ {
		go func(idx int) {
			defer wg.Done()
			v, err := cachedDo(context.Background(), s, "hot-key", time.Minute, func(ctx context.Context) (int, error) {
				backendCalls.Add(1)
				<-gate
				return 42, nil
			})
			if err != nil {
				t.Errorf("caller %d err: %v", idx, err)
				return
			}
			results[idx] = v
		}(i)
	}
	// Give goroutines time to enter singleflight
	time.Sleep(30 * time.Millisecond)
	close(gate)
	wg.Wait()
	if got := backendCalls.Load(); got != 1 {
		t.Fatalf("expected 1 singleflight execution for %d callers, got %d", n, got)
	}
	for i, v := range results {
		if v != 42 {
			t.Fatalf("caller %d got %d, want 42", i, v)
		}
	}

	// 2) One waiter cancels while another stays -> backend continues and serves second waiter
	ctx1, cancel1 := context.WithCancel(context.Background())
	started := make(chan struct{})
	proceed := make(chan struct{})
	errCh1 := make(chan error, 1)
	resCh2 := make(chan string, 1)
	go func() {
		_, err := cachedDo(ctx1, s, "shared-cancel", time.Minute, func(fCtx context.Context) (string, error) {
			close(started)
			select {
			case <-proceed:
				return "ok", nil
			case <-fCtx.Done():
				return "", fCtx.Err()
			}
		})
		errCh1 <- err
	}()
	<-started
	go func() {
		v, err := cachedDo(context.Background(), s, "shared-cancel", time.Minute, func(context.Context) (string, error) {
			return "unexpected", nil
		})
		if err != nil {
			resCh2 <- "ERR:" + err.Error()
			return
		}
		resCh2 <- v
	}()
	time.Sleep(20 * time.Millisecond)
	cancel1()
	if err := <-errCh1; !errors.Is(err, context.Canceled) {
		t.Fatalf("waiter 1 expected context.Canceled, got %v", err)
	}
	close(proceed)
	if v := <-resCh2; v != "ok" {
		t.Fatalf("waiter 2 should still succeed after waiter 1 cancelled, got %q", v)
	}

	// 3) Sole waiter cancels -> backend flight context is immediately cancelled
	ctxSole, cancelSole := context.WithCancel(context.Background())
	soleStarted := make(chan struct{})
	backendCancelled := make(chan struct{})
	go func() {
		_, _ = cachedDo(ctxSole, s, "sole-cancel", time.Minute, func(fCtx context.Context) (string, error) {
			close(soleStarted)
			<-fCtx.Done()
			close(backendCancelled)
			return "", fCtx.Err()
		})
	}()
	<-soleStarted
	cancelSole()
	select {
	case <-backendCancelled:
	case <-time.After(time.Second):
		t.Fatal("expected backend flight context to be cancelled when sole waiter cancels")
	}
}

func TestCacheKeyIsolatesScopeAndLookback(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	s := &Service{now: func() time.Time { return now }}
	d7 := 7
	d30 := 30
	f1 := Filter{GameID: 7, Env: "prod", Bindings: metricBindings, Scope: auth.DataScope{GameID: 7, RegionIDs: []int64{12}}, MaxLookbackDays: &d7}
	f2 := Filter{GameID: 7, Env: "prod", Bindings: metricBindings, Scope: auth.DataScope{GameID: 7, RegionIDs: []int64{12}}, MaxLookbackDays: &d30}
	f3 := Filter{GameID: 7, Env: "prod", Bindings: metricBindings, Scope: auth.DataScope{GameID: 7, ServerGroupIDs: []int64{35}}, MaxLookbackDays: &d7}
	k1 := s.buildCacheKey("overview_summary", f1, "2026-12-01", "2026-12-10")
	k2 := s.buildCacheKey("overview_summary", f2, "2026-12-01", "2026-12-10")
	k3 := s.buildCacheKey("overview_summary", f3, "2026-12-01", "2026-12-10")
	if k1 == k2 || k1 == k3 || k2 == k3 {
		t.Fatalf("cache keys collided across lookback/scope: %q | %q | %q", k1, k2, k3)
	}
}

func TestSQLPruningAndOverviewDailySkipSummary(t *testing.T) {
	var sqls []string
	var mu sync.Mutex
	conn := metricTestConn{check: func(sql string) {
		mu.Lock()
		sqls = append(sqls, sql)
		mu.Unlock()
	}}
	s := &Service{
		ch:  metricTestDB{conn},
		now: func() time.Time { return time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC) },
	}
	f := Filter{GameID: 7, Env: "prod", Bindings: metricBindings}

	// OverviewDaily with includeSummary=false should NOT execute summary period queries
	if _, err := s.GetOverviewDailyWithSummary(context.Background(), f, "2026-12-01", "2026-12-10", EntityOpenID, false); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	dailyOnlyCount := len(sqls)
	for _, q := range sqls {
		if strings.Contains(q, "'__total__'") {
			t.Fatalf("includeSummary=false unexpectedly ran total summary SQL: %s", q)
		}
		if strings.Contains(q, "dwd_game_order") && !strings.Contains(q, "created_at >=") {
			t.Fatalf("dwd_game_order query missing created_at partition pruning: %s", q)
		}
		if strings.Contains(q, "v_daily_activity") {
			t.Fatalf("overview open_id query should use dwd_user_daily_activity + role_offline instead of v_daily_activity: %s", q)
		}
	}
	sqls = nil
	mu.Unlock()

	if _, err := s.GetOverviewDailyWithSummary(context.Background(), f, "2026-12-01", "2026-12-10", EntityOpenID, true); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	withSummaryCount := len(sqls)
	sqls = nil
	mu.Unlock()
	if withSummaryCount <= dailyOnlyCount {
		t.Fatalf("expected includeSummary=false (%d queries) < includeSummary=true (%d queries)", dailyOnlyCount, withSummaryCount)
	}

	// Profession stats name lookup must NOT scan dwd_role_event FINAL without date filter
	if _, err := s.GetProfessionStats(context.Background(), f, "2026-12-01", "2026-12-10", BehaviorScopeCreated, 7); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	for _, q := range sqls {
		if strings.Contains(q, "profession_name") {
			if strings.Contains(q, "dwd_role_event FINAL") || !strings.Contains(q, "toDate(event_time) >=") {
				t.Fatalf("profession name lookup should avoid FINAL and bound event_time: %s", q)
			}
		}
		if strings.Contains(q, "dwd_game_order") && !strings.Contains(q, "role_id IN (SELECT r_role_id FROM roles)") {
			t.Fatalf("profession role_orders should prune by target roles: %s", q)
		}
	}
	mu.Unlock()
	var _ driver.Conn = conn
}

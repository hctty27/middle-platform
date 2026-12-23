// Package meta 直接从只读 config_center 内存缓存游戏和渠道包元数据，无需在 ClickHouse 建小维表。
package meta

import (
	"context"
	"database/sql"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

type GameInfo struct {
	ID         int64  `json:"id"`
	Code       string `json:"code"`
	Name       string `json:"name"`
	MarketType string `json:"market_type"`
	Status     int    `json:"status"`
}

type ChannelAppInfo struct {
	ID     int64  `json:"id"`
	GameID int64  `json:"game_id"`
	Code   string `json:"code"`
	Name   string `json:"name"`
	Status int    `json:"status"`
}

type snapshot struct {
	games      map[int64]GameInfo
	appsByID   map[int64]ChannelAppInfo
	appsByKey  map[string]ChannelAppInfo
	gameHasApp map[int64]bool
	loadedAt   time.Time
}

// Cache 定时从只读 MySQL config_center 刷新游戏与渠道包名称映射。
type Cache struct {
	db          *sql.DB
	refreshMu   sync.Mutex
	snap        atomic.Pointer[snapshot]
	lastRefresh time.Time
}

func NewCache(db *sql.DB) *Cache {
	c := &Cache{db: db}
	c.snap.Store(&snapshot{
		games:      map[int64]GameInfo{},
		appsByID:   map[int64]ChannelAppInfo{},
		appsByKey:  map[string]ChannelAppInfo{},
		gameHasApp: map[int64]bool{},
	})
	return c
}

// Refresh 从 config_center 全量加载 config_node(game) 与 sdk_channel_app。
func (c *Cache) Refresh(ctx context.Context) error {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()

	games := map[int64]GameInfo{}
	rows, err := c.db.QueryContext(ctx,
		"SELECT id, code, name, COALESCE(market_type, ''), status FROM config_node WHERE node_type = 'game'")
	if err != nil {
		return err
	}
	for rows.Next() {
		var g GameInfo
		if err := rows.Scan(&g.ID, &g.Code, &g.Name, &g.MarketType, &g.Status); err != nil {
			rows.Close()
			return err
		}
		games[g.ID] = g
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	appsByID := map[int64]ChannelAppInfo{}
	appsByKey := map[string]ChannelAppInfo{}
	gameHasApp := map[int64]bool{}
	aRows, err := c.db.QueryContext(ctx,
		"SELECT id, game_id, code, name, status FROM sdk_channel_app")
	if err != nil {
		return err
	}
	for aRows.Next() {
		var a ChannelAppInfo
		if err := aRows.Scan(&a.ID, &a.GameID, &a.Code, &a.Name, &a.Status); err != nil {
			aRows.Close()
			return err
		}
		appsByID[a.ID] = a
		appsByKey[a.Code] = a
		if a.GameID > 0 {
			gameHasApp[a.GameID] = true
		}
	}
	if err := aRows.Err(); err != nil {
		aRows.Close()
		return err
	}
	aRows.Close()

	now := time.Now().UTC()
	c.lastRefresh = now
	c.snap.Store(&snapshot{
		games:      games,
		appsByID:   appsByID,
		appsByKey:  appsByKey,
		gameHasApp: gameHasApp,
		loadedAt:   now,
	})
	return nil
}

// Run 周期刷新元数据缓存，直到 ctx 取消。
func (c *Cache) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			rCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			_ = c.Refresh(rCtx)
			cancel()
		}
	}
}

// ChannelAppIDByCode 返回 appid 对应的 channel_app_id（不存在时返回 0）。
func (c *Cache) ChannelAppIDByCode(appCode string) int64 {
	if c == nil {
		return 0
	}
	if a, ok := c.snap.Load().appsByKey[appCode]; ok {
		return a.ID
	}
	return 0
}

// ListGames 按 ID 升序返回当前缓存中至少存在一个渠道包的游戏拷贝。
func (c *Cache) ListGames() []GameInfo {
	if c == nil {
		return nil
	}
	s := c.snap.Load()
	out := make([]GameInfo, 0, len(s.gameHasApp))
	for _, g := range s.games {
		if !s.gameHasApp[g.ID] {
			continue
		}
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// ListChannelApps 按 ID 升序返回指定游戏下的全部渠道应用拷贝。
func (c *Cache) ListChannelApps(gameID int64) []ChannelAppInfo {
	if c == nil {
		return nil
	}
	s := c.snap.Load()
	out := make([]ChannelAppInfo, 0)
	for _, a := range s.appsByID {
		if a.GameID == gameID {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// ChannelApp 按 ID 查找渠道应用元数据。
func (c *Cache) ChannelApp(id int64) (ChannelAppInfo, bool) {
	if c == nil {
		return ChannelAppInfo{}, false
	}
	a, ok := c.snap.Load().appsByID[id]
	return a, ok
}

// Game 返回游戏元数据。
func (c *Cache) Game(gameID int64) (GameInfo, bool) {
	if c == nil {
		return GameInfo{}, false
	}
	g, ok := c.snap.Load().games[gameID]
	return g, ok
}

// Stats 返回当前内存缓存条目数与最近刷新时间。
type Stats struct {
	GameCount       int       `json:"game_count"`
	ChannelAppCount int       `json:"channel_app_count"`
	LoadedAt        time.Time `json:"loaded_at"`
}

func (c *Cache) Stats() Stats {
	if c == nil {
		return Stats{}
	}
	s := c.snap.Load()
	return Stats{
		GameCount:       len(s.games),
		ChannelAppCount: len(s.appsByID),
		LoadedAt:        s.loadedAt,
	}
}

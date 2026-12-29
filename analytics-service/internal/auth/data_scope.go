package auth

import (
	"slices"
	"strconv"
	"strings"
)

// DataScope 是单个游戏内的部分授权：完整大区与单独区服组取并集。
// 整个游戏仍由 all_games 或 analytics_user_game 授予，不能用空的部分授权表示。
type DataScope struct {
	GameID         int64   `json:"game_id"`
	RegionIDs      []int64 `json:"region_ids"`
	ServerGroupIDs []int64 `json:"server_group_ids"`
}

func ScopeFor(scopes []DataScope, gameID int64) DataScope {
	for _, scope := range scopes {
		if scope.GameID == gameID {
			return scope
		}
	}
	return DataScope{}
}

func (p Principal) Scopes() []DataScope {
	if p.User == nil || p.User.AllGames {
		return nil
	}
	return p.User.DataScopes
}

func (s DataScope) Restricted() bool { return len(s.RegionIDs)+len(s.ServerGroupIDs) > 0 }
func (s DataScope) Allows(regionID, groupID int64) bool {
	return !s.Restricted() || regionID > 0 && (slices.Contains(s.RegionIDs, regionID) || groupID > 0 && slices.Contains(s.ServerGroupIDs, groupID))
}

func validScopes(scopes []DataScope) bool {
	seen := map[int64]bool{}
	for _, s := range scopes {
		if s.GameID <= 0 || seen[s.GameID] || !s.Restricted() {
			return false
		}
		seen[s.GameID] = true
		for _, ids := range [][]int64{s.RegionIDs, s.ServerGroupIDs} {
			if len(ids) > 0 && slices.Min(ids) <= 0 {
				return false
			}
		}
	}
	return true
}

func (s DataScope) ServerPredicate() string {
	if !s.Restricted() {
		return "1"
	}
	if s.GameID <= 0 {
		return "0"
	}
	var conditions []string
	add := func(col string, ids []int64) {
		if len(ids) == 0 {
			return
		}
		values := make([]string, len(ids))
		for i, id := range ids {
			values[i] = strconv.FormatInt(id, 10)
		}
		conditions = append(conditions, col+" IN ("+strings.Join(values, ",")+")")
	}
	add("region_id", s.RegionIDs)
	add("server_group_id", s.ServerGroupIDs)
	return "(region_id > 0 AND server_group_id > 0 AND (" + strings.Join(conditions, " OR ") + "))"
}

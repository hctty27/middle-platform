package query

import (
	"slices"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/meta"
)

// Authorize 先确定可见游戏，再对筛选与授权取交集。下级全选仅在授权范围内展开。
func (f *Filter) Authorize(p auth.Principal, cache *meta.Cache) error {
	if f.GameID <= 0 {
		return badReq("缺少有效的游戏 ID")
	}
	if err := CheckGameAccess(p, f.GameID); err != nil {
		return err
	}
	if f.Env == "" {
		f.Env = "prod"
	}
	if f.Env != "prod" && f.Env != "test" && f.Env != "all" {
		return badReq("环境应为 prod、test 或 all")
	}
	if len(f.RegionIDs) > MaxSliceFilterItems || len(f.ServerGroupIDs) > MaxSliceFilterItems || len(f.ChannelAppIDs) > MaxSliceFilterItems || len(f.ServerIDs) > MaxSliceFilterItems || len(f.ServerRanges) > MaxSliceFilterItems {
		return badReq("筛选条件过多")
	}
	f.MaxLookbackDays = p.MaxLookbackDays()
	f.Bindings = cache.Bindings(f.GameID)
	if err := f.authorizeNodes(p, cache); err != nil {
		return err
	}
	return f.ValidateServers(cache)
}

func (f *Filter) authorizeNodes(p auth.Principal, cache *meta.Cache) error {
	grant := auth.ScopeFor(p.Scopes(), f.GameID)
	f.Scope = grant
	if len(f.RegionIDs) == 0 && len(f.ServerGroupIDs) == 0 {
		return nil
	}
	scope := auth.DataScope{GameID: f.GameID}
	// 对仅获个别组授权的人，选择其父级不能把同级组一起纳入。
	for _, id := range f.RegionIDs {
		if id <= 0 || !cache.ValidNode(f.GameID, id, 0) {
			return ErrForbidden
		}
		if grant.Allows(id, 0) {
			if len(f.ServerGroupIDs) == 0 {
				scope.RegionIDs = append(scope.RegionIDs, id)
			}
			continue
		}
		found := false
		for _, gid := range grant.ServerGroupIDs {
			if cache.ValidNode(f.GameID, id, gid) {
				found = true
				if len(f.ServerGroupIDs) == 0 {
					scope.ServerGroupIDs = append(scope.ServerGroupIDs, gid)
				}
			}
		}
		if !found {
			return ErrForbidden
		}
	}
	for _, id := range f.ServerGroupIDs {
		group, ok := cache.ServerGroup(id)
		if !ok || group.GameID != f.GameID || !grant.Allows(group.RegionID, id) || (len(f.RegionIDs) > 0 && !slices.Contains(f.RegionIDs, group.RegionID)) {
			return ErrForbidden
		}
		scope.ServerGroupIDs = append(scope.ServerGroupIDs, id)
	}
	if !scope.Restricted() {
		return ErrForbidden
	}
	f.Scope = scope
	return nil
}

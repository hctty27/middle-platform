package meta

import "testing"

func TestListGamesFiltersGamesWithoutChannelApps(t *testing.T) {
	c := NewCache(nil)
	c.snap.Store(&snapshot{
		games: map[int64]GameInfo{
			1: {ID: 1, Code: "g1", Name: "有包游戏"},
			2: {ID: 2, Code: "g2", Name: "无包游戏"},
		},
		appsByID: map[int64]ChannelAppInfo{
			10: {ID: 10, GameID: 1, Code: "app10", Name: "官包"},
		},
		appsByKey: map[string]ChannelAppInfo{
			"app10": {ID: 10, GameID: 1, Code: "app10", Name: "官包"},
		},
		gameHasApp: map[int64]bool{
			1: true,
		},
	})

	games := c.ListGames()
	if len(games) != 1 || games[0].ID != 1 {
		t.Fatalf("expected only game 1, got %+v", games)
	}

	g2, ok := c.Game(2)
	if !ok || g2.ID != 2 || g2.Name != "无包游戏" {
		t.Fatalf("expected Game(2) to still resolve, got (%+v, %v)", g2, ok)
	}
}

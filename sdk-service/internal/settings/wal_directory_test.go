package settings

import (
	"path/filepath"
	"testing"
)

func TestWALDirectoryResolution(t *testing.T) {
	for _, tc := range []struct {
		id, yaml, override, want string
	}{
		{"sdk-service-1", "", "", filepath.Join("/data/middle-platform/data", "sdk-service-1", "wal")},
		{"sdk-service-2", "", "", filepath.Join("/data/middle-platform/data", "sdk-service-2", "wal")},
		{"", "/existing", "", "/existing"},
		{"sdk-service-3", "/existing", "/custom", "/custom"},
	} {
		w := WAL{Enabled: true, Directory: tc.yaml}
		if err := resolveWALDirectory(&w, tc.override, tc.id); err != nil || w.Directory != tc.want {
			t.Fatalf("%+v: got %q, err=%v", tc, w.Directory, err)
		}
	}
	for _, id := range []string{"", ".", "..", "../a", "a/b", "a\\b", " a", "a\n"} {
		if resolveWALDirectory(&WAL{Enabled: true}, "", id) == nil {
			t.Fatalf("accepted unsafe instance %q", id)
		}
	}
	if err := resolveWALDirectory(&WAL{}, "", ""); err != nil {
		t.Fatal(err)
	}
}

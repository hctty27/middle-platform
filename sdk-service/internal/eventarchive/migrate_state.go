package eventarchive

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const migrationVersion = "v1"

// One directory belongs to one immutable scope. Snapshot/Target are
// operator-supplied opaque identities, never connection strings.
type Migration struct {
	Mode, Table, Env, Snapshot, Target, Directory, Manifest string
	Channel                                                 int64
	From, Until                                             time.Time
	ApproveReverse, All                                     bool
	Pause                                                   time.Duration
}

func (m Migration) Validate() error {
	if m.All {
		if (m.Mode != "preflight" && m.Mode != "history") || m.ApproveReverse || m.Manifest != "" || m.Table != "all" || m.Channel != 0 || m.Env != "" || !m.From.IsZero() || !m.Until.IsZero() || m.Directory == "" || m.Pause < 0 || m.Snapshot != "" || m.Target != "" {
			return errors.New("invalid full migration scope")
		}
		return nil
	}
	switch m.Mode {
	case "preflight", "history":
	case "verify", "reverse":
		if m.Manifest == "" {
			return errors.New("explicit frozen worker manifest required")
		}
	default:
		return errors.New("mode must be preflight, history, verify or reverse")
	}
	if (m.Mode == "reverse") != m.ApproveReverse {
		return errors.New("reverse requires explicit approval; never approve other modes")
	}
	if m.Channel <= 0 || (m.Env != "prod" && m.Env != "test") || (m.Table != "all" && m.Table != "event" && m.Table != "chat") {
		return errors.New("invalid channel, env or table")
	}
	if m.From.IsZero() || !m.From.Before(m.Until) || m.From.Nanosecond()%1e6 != 0 || m.Until.Nanosecond()%1e6 != 0 || m.Pause < 0 {
		return errors.New("invalid half-open millisecond range or pause")
	}
	if m.Directory == "" || m.Snapshot == "" || m.Target == "" {
		return errors.New("directory, snapshot and target identity are required")
	}
	return nil
}

func (m Migration) includes(chat bool) bool { return m.Table == "all" || chat == (m.Table == "chat") }

type migrationWindow struct {
	From, Until      time.Time
	Chat, TargetScan bool
}

func (m Migration) windows() []migrationWindow {
	var out []migrationWindow
	// Modern Shanghai business days (archive timestamps are Unix milliseconds).
	zone := time.FixedZone("Asia/Shanghai", 8*3600)
	for end := m.Until.UTC(); end.After(m.From); {
		day := end.Add(-time.Millisecond).In(zone)
		start := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, zone).UTC()
		if start.Before(m.From) {
			start = m.From.UTC()
		}
		for _, target := range []bool{false, true} {
			if target && m.Mode != "verify" && m.Mode != "reverse" || !target && m.Mode == "reverse" {
				continue
			}
			for _, chat := range []bool{false, true} {
				// Legacy role_chat may be present in the ordinary source alone.
				if !m.includes(chat) && (target || chat) {
					continue
				}
				out = append(out, migrationWindow{start, end, chat, target})
			}
		}
		end = start
	}
	return out
}

type migrationCursor struct {
	Created time.Time
	ID      string
}
type migrationInventory struct {
	Count, Invalid, MissingRole int64
	MinCreatedMS, MaxCreatedMS  int64
	MinEventMS, MaxEventMS      int64
}

func (j *migrationJournal) inventory(key migrationCursor, source []chRow, entry migrationEntry) {
	if j.Types == nil {
		j.Types = map[string]migrationInventory{}
	}
	kind := chatEventType
	if !j.Window.Chat {
		kind = source[0].values[3].(string)
	}
	stats := j.Types[kind]
	stats.Count++
	created := key.Created.UnixMilli()
	if stats.Count == 1 {
		stats.MinCreatedMS = created
	}
	stats.MaxCreatedMS = created
	if entry.Issue != "" {
		stats.Invalid++
	} else if row, err := normalizeFrozen(source); err == nil {
		index := 3
		if !row.chat {
			index = 12
			if row.values[4] == "" || row.values[5] == "" || row.values[7] == "" {
				stats.MissingRole++
			}
		}
		event := row.values[index].(time.Time).UnixMilli()
		if stats.MinEventMS == 0 || stats.MinEventMS > event {
			stats.MinEventMS = event
		}
		if stats.MaxEventMS < event {
			stats.MaxEventMS = event
		}
	}
	j.Types[kind] = stats
}

type migrationProgress struct {
	Types                                          map[string]migrationInventory `json:",omitempty"`
	Window                                         migrationWindow
	Cursor                                         migrationCursor
	Scanned, Accepted, Overlap, Exceptions, Offset int64
	Done, Verified                                 bool
}
type migrationEntry struct {
	ID     string `json:"id"`
	Chat   bool   `json:"chat"`
	Digest string `json:"sha256,omitempty"`
	Issue  string `json:"issue,omitempty"`
}
type liveEntry struct {
	ID      string `json:"id"`
	Chat    bool   `json:"chat"`
	Digest  string `json:"sha256"`
	Channel int64  `json:"channel_app_id"`
	Env     string `json:"env"`
	Created int64  `json:"created_ms"`
}

func (m Migration) liveRows() (map[string]liveEntry, error) {
	out := map[string]liveEntry{}
	if m.Mode != "verify" && m.Mode != "reverse" {
		return out, nil
	}
	file, err := os.Open(m.Manifest)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var e liveEntry
		if json.Unmarshal(scanner.Bytes(), &e) != nil || len(e.ID) != 32 || len(e.Digest) != 64 || e.Created <= 0 || e.Channel <= 0 || (e.Env != "test" && e.Env != "prod") {
			return nil, ErrInvalidRecord
		}
		if _, err := hex.DecodeString(e.ID + e.Digest); err != nil {
			return nil, ErrInvalidRecord
		}
		if e.Channel != m.Channel || e.Env != m.Env || !m.includes(e.Chat) || e.Created < m.From.UnixMilli() || e.Created >= m.Until.UnixMilli() {
			continue
		}
		if old, ok := out[e.ID]; ok && old != e {
			return nil, ErrInvalidRecord
		}
		out[e.ID] = e
	}
	return out, scanner.Err()
}

func atomicMigrationFile(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".checkpoint-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (m Migration) lock() (func(), error) {
	if err := os.MkdirAll(m.Directory, 0700); err != nil {
		return nil, err
	}
	lock := filepath.Join(m.Directory, "running")
	if err := os.Mkdir(lock, 0700); err != nil {
		return nil, err
	}
	release := func() { _ = os.Remove(lock) }
	scope := struct {
		Version, Mode, Snapshot, Target, Table, Env string
		Channel, From, Until                        int64
	}{migrationVersion, m.Mode, m.Snapshot, m.Target, m.Table, m.Env, m.Channel, m.From.UnixMilli(), m.Until.UnixMilli()}
	want, err := json.Marshal(scope)
	if err != nil {
		release()
		return nil, err
	}
	path := filepath.Join(m.Directory, "scope.json")
	got, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		err = atomicMigrationFile(path, want)
	} else if err == nil && string(got) != string(want) {
		err = errors.New("checkpoint scope mismatch")
	}
	if err != nil {
		release()
		return nil, err
	}
	return release, nil
}

type migrationJournal struct {
	migrationProgress
	path string
	file *os.File
}

func (m Migration) openJournal(w migrationWindow) (*migrationJournal, error) {
	path := filepath.Join(m.Directory, fmt.Sprintf("%d-%d-%t-%t", w.From.UnixMilli(), w.Until.UnixMilli(), w.Chat, w.TargetScan))
	j := &migrationJournal{migrationProgress: migrationProgress{Window: w}, path: path + ".json"}
	// Verification and reverse always rescan the frozen range. No previous
	// checkpoint can establish that a target row is still present today.
	if m.Mode == "history" {
		b, err := os.ReadFile(j.path)
		if err == nil {
			if json.Unmarshal(b, &j.migrationProgress) != nil || j.Window != w || j.Offset < 0 {
				return nil, ErrInvalidRecord
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	f, err := os.OpenFile(path+".jsonl", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	j.file = f
	info, err := f.Stat()
	if err == nil && info.Size() < j.Offset {
		err = errors.New("incomplete migration journal")
	}
	if err == nil {
		err = f.Truncate(j.Offset)
	}
	if err == nil {
		_, err = f.Seek(j.Offset, 0)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return j, nil
}

// The committed offset makes crash recovery discard only uncheckpointed
// entries. Neither writes with unknown outcomes nor failed fsyncs advance it.
func (j *migrationJournal) commit(entries []migrationEntry) error {
	buf := bufio.NewWriter(j.file)
	enc := json.NewEncoder(buf)
	for _, e := range entries {
		if err := enc.Encode(e); err != nil {
			return err
		}
	}
	if err := buf.Flush(); err != nil {
		return err
	}
	if err := j.file.Sync(); err != nil {
		return err
	}
	offset, err := j.file.Seek(0, 1)
	if err != nil {
		return err
	}
	j.Offset = offset
	b, err := json.Marshal(j.migrationProgress)
	if err != nil {
		return err
	}
	return atomicMigrationFile(j.path, b)
}

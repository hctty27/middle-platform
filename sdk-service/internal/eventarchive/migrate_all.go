package eventarchive

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"
)

const discoverArchive = `SELECT channel_app_id,env,0 AS chat,MIN(created_at),MAX(created_at),COUNT(*)
 FROM sdk_event_archive GROUP BY channel_app_id,env
 UNION ALL
 SELECT channel_app_id,env,1 AS chat,MIN(created_at),MAX(created_at),COUNT(*)
 FROM sdk_chat_message GROUP BY channel_app_id,env
 ORDER BY channel_app_id,env,chat`

type archiveGroup struct {
	channel       int64
	env           string
	from, until   time.Time
	events, chats int64
}

func discoverGroups(ctx context.Context, db *sql.DB) ([]archiveGroup, error) {
	rows, err := db.QueryContext(ctx, discoverArchive)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var groups []archiveGroup
	for rows.Next() {
		var id, count int64
		var env string
		var chat bool
		var first, last time.Time
		if err := rows.Scan(&id, &env, &chat, &first, &last, &count); err != nil {
			return nil, err
		}
		if id <= 0 || (env != "test" && env != "prod") || first.IsZero() || first.After(last) || last.Year() >= 9999 || count <= 0 {
			return nil, ErrInvalidRecord
		}
		// MySQL DATETIME(3) is inclusive; the page cursor uses an exclusive upper bound.
		first, until := first.UTC(), last.UTC().Add(time.Millisecond)
		if len(groups) == 0 || groups[len(groups)-1].channel != id || groups[len(groups)-1].env != env {
			groups = append(groups, archiveGroup{channel: id, env: env, from: first, until: until})
		}
		g := &groups[len(groups)-1]
		if first.Before(g.from) {
			g.from = first
		}
		if until.After(g.until) {
			g.until = until
		}
		if chat {
			g.chats += count
		} else {
			g.events += count
		}
	}
	return groups, rows.Err()
}

type migrationTotals struct{ events, chats, accepted, overlap, exceptions int64 }

func (t *migrationTotals) add(p migrationProgress) {
	if p.Window.Chat {
		t.chats += p.Scanned
	} else {
		t.events += p.Scanned
	}
	t.accepted += p.Accepted
	t.overlap += p.Overlap
	t.exceptions += p.Exceptions
}
func (t migrationTotals) String() string {
	return fmt.Sprintf("source_events=%d source_chats=%d accepted=%d overlap=%d exceptions=%d", t.events, t.chats, t.accepted, t.overlap, t.exceptions)
}

func (m Migration) migrateAll(ctx context.Context, mysql, ch *sql.DB, out io.Writer) error {
	var source, db string
	if err := mysql.QueryRowContext(ctx, "SELECT @@server_uuid,DATABASE()").Scan(&source, &db); err != nil {
		return err
	}
	groups, err := discoverGroups(ctx, mysql)
	if err != nil {
		fmt.Fprintln(out, "source discovery failed; check both tables, timestamps, channels and environments")
		return err
	}
	if len(groups) == 0 {
		fmt.Fprintln(out, "groups=0 source_events=0 source_chats=0; nothing to migrate")
		return nil
	}
	// Bind checkpoints to the frozen inventory and destination tables, never to credentials.
	m.All = false
	m.Snapshot = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%v", source, db, groups))))
	m.Target = "preflight"
	if m.Mode == "history" {
		var identity string
		err = ch.QueryRowContext(ctx, `SELECT arrayStringConcat(arraySort(groupArray(concat(name,':',toString(uuid)))),',') FROM system.tables WHERE database=currentDatabase() AND name IN ('sdk_event_archive','sdk_chat_message') HAVING count()=2 AND uniqExact(uuid)=2`).Scan(&identity)
		if err != nil {
			fmt.Fprintln(out, "cannot identify both ClickHouse tables; check target database and system.tables permissions")
			return err
		}
		m.Target = fmt.Sprintf("%x", sha256.Sum256([]byte(identity)))
	}
	m.Directory = filepath.Join(m.Directory, m.Mode)
	release, err := m.lock()
	if err != nil {
		fmt.Fprintln(out, "state locked, inaccessible or scope changed; check state directory")
		return err
	}
	defer release()
	var total migrationTotals
	for _, g := range groups {
		if err := ctx.Err(); err != nil {
			return err
		}
		scope := m
		scope.Channel, scope.Env, scope.From, scope.Until = g.channel, g.env, g.from, g.until
		scope.Directory = filepath.Join(m.Directory, fmt.Sprintf("%d-%s", g.channel, g.env))
		if err := scope.Validate(); err != nil {
			return err
		}
		fmt.Fprintf(out, "channel=%d env=%s range=[%s,%s) source_events=%d source_chats=%d\n", g.channel, g.env, g.from.Format(time.RFC3339Nano), g.until.Format(time.RFC3339Nano), g.events, g.chats)
		var part migrationTotals
		err := scope.migrateScope(ctx, mysql, ch, out, &part)
		if err != nil && !(errors.Is(err, ErrInvalidRecord) && part.exceptions > 0) {
			return err
		}
		if part.events != g.events || part.chats != g.chats {
			fmt.Fprintln(out, "source counts changed or scan incomplete; check frozen snapshot")
			return errors.New("source count mismatch")
		}
		fmt.Fprintf(out, "summary channel=%d env=%s %s\n", g.channel, g.env, part)
		total.events += part.events
		total.chats += part.chats
		total.accepted += part.accepted
		total.overlap += part.overlap
		total.exceptions += part.exceptions
	}
	fmt.Fprintf(out, "total groups=%d %s\n", len(groups), total)
	if total.exceptions != 0 {
		return ErrInvalidRecord
	}
	return nil
}

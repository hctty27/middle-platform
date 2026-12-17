package eventarchive

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"time"
)

const migrationPageSize = 2000

func (m Migration) pageQuery(w migrationWindow, c migrationCursor) (string, []any) {
	table := chTable(w.Chat)
	bind := "?"
	stamp := func(t time.Time) any {
		if w.TargetScan {
			return t.UnixMilli()
		}
		return t.UTC()
	}
	if w.TargetScan {
		table += " FINAL"
		bind = "fromUnixTimestamp64Milli(?)"
	}
	q := "SELECT created_at,id FROM " + table + " WHERE channel_app_id=? AND env=? AND created_at >= " + bind + " AND created_at < " + bind
	args := []any{m.Channel, m.Env, stamp(w.From), stamp(w.Until)}
	if !w.TargetScan && !w.Chat && m.Table != "all" {
		if m.Table == "event" {
			q += " AND event_type <> ?"
		} else {
			q += " AND event_type = ?"
		}
		args = append(args, chatEventType)
	}
	if c.ID != "" {
		q += " AND (created_at > " + bind + " OR (created_at = " + bind + " AND id > ?))"
		args = append(args, stamp(c.Created), stamp(c.Created), c.ID)
	}
	return q + " ORDER BY created_at,id LIMIT ?", append(args, migrationPageSize)
}

func (m Migration) page(ctx context.Context, db *sql.DB, w migrationWindow, c migrationCursor) ([]migrationCursor, error) {
	q, args := m.pageQuery(w, c)
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var page []migrationCursor
	for rows.Next() {
		var key migrationCursor
		if err := rows.Scan(&key.Created, &key.ID); err != nil {
			return nil, err
		}
		key.Created = key.Created.UTC()
		page = append(page, key)
	}
	return page, rows.Err()
}

type migrationRunner struct {
	Migration
	mysql, ch *sql.DB
	live      map[string]liveEntry
	output    io.Writer
}

// Migrate runs a single scope or discovers all frozen source scopes. Callers must supply frozen,
// consistent databases for the requested operation and restrict file access.
func (m Migration) Migrate(ctx context.Context, mysql, ch *sql.DB, out io.Writer) error {
	if err := m.Validate(); err != nil {
		return err
	}
	if m.All {
		return m.migrateAll(ctx, mysql, ch, out)
	}
	return m.migrateScope(ctx, mysql, ch, out, nil)
}

func (m Migration) migrateScope(ctx context.Context, mysql, ch *sql.DB, out io.Writer, summary *migrationTotals) error {
	release, err := m.lock()
	if err != nil {
		return err
	}
	defer release()
	live, err := m.liveRows()
	if err != nil {
		return err
	}
	run := migrationRunner{m, mysql, ch, live, out}
	var failures int64
	for _, w := range m.windows() {
		j, err := m.openJournal(w)
		if err != nil {
			return err
		}
		err = run.window(ctx, j)
		if closeErr := j.file.Close(); err == nil {
			err = closeErr
		}
		fmt.Fprintf(out, "window=[%d,%d) table=%s target_scan=%t scanned=%d accepted=%d overlap=%d exceptions=%d done=%t\n", w.From.UnixMilli(), w.Until.UnixMilli(), chTable(w.Chat), w.TargetScan, j.Scanned, j.Accepted, j.Overlap, j.Exceptions, j.Done)
		if err != nil {
			return err
		}
		if summary != nil {
			summary.add(j.migrationProgress)
		}
		failures += j.Exceptions
	}
	if len(run.live) > 0 || failures != 0 {
		fmt.Fprintf(out, "unmatched_worker_ids=%d exceptions=%d\n", len(run.live), failures)
		return ErrInvalidRecord
	}
	return nil
}

type migrationBatch struct {
	entries       []migrationEntry
	events, chats []chRow
	bytes         int
}

func (b *migrationBatch) add(row chRow) {
	if row.chat {
		b.chats = append(b.chats, row)
	} else {
		b.events = append(b.events, row)
	}
	for _, x := range row.values {
		if s, ok := x.(string); ok {
			b.bytes += len(s)
		} else {
			b.bytes += 8
		}
	}
}
func (r *migrationRunner) flush(ctx context.Context, j *migrationJournal, b *migrationBatch) error {
	for _, rows := range [][]chRow{b.events, b.chats} {
		if len(rows) == 0 {
			continue
		}
		if r.Mode == "history" {
			if err := writeCH(ctx, r.ch, rows); err != nil {
				return err
			}
		}
		if r.Mode == "reverse" {
			if err := r.restore(ctx, rows); err != nil {
				return err
			}
		}
	}
	if err := j.commit(b.entries); err != nil {
		return err
	}
	*b = migrationBatch{}
	return nil
}

func (r *migrationRunner) window(ctx context.Context, j *migrationJournal) error {
	db := r.mysql
	if j.Window.TargetScan {
		db = r.ch
	}
	var batch migrationBatch
	for !j.Done {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := r.page(ctx, db, j.Window, j.Cursor)
		if err != nil {
			return err
		}
		ids := make([]any, len(page))
		for i, k := range page {
			ids[i] = k.ID
		}
		source, err := migrationLookup(ctx, r.mysql, true, ids)
		if err != nil {
			return err
		}
		var target map[string][]chRow
		if r.Mode != "preflight" {
			target, err = migrationLookup(ctx, r.ch, false, ids)
			if err != nil {
				return err
			}
		}
		for _, key := range page {
			src, dst := source[key.ID], target[key.ID]
			if !j.Window.TargetScan && len(src) == 0 || j.Window.TargetScan && len(dst) == 0 {
				return errors.New("snapshot changed during scan")
			}
			if len(src) == 2 && !j.Window.TargetScan && !j.Window.Chat {
				j.Overlap++
			}
			entry, row := r.compare(j.Window, key.ID, src, dst)
			if r.Mode == "preflight" {
				j.inventory(key, src, entry)
			}
			if entry.Issue != "" {
				j.Exceptions++
				if r.Mode == "reverse" {
					fmt.Fprintf(r.output, "reverse conflict id=%q type=%s\n", key.ID, entry.Issue)
					return ErrInvalidRecord
				}
			} else if entry.Digest != "" {
				j.Accepted++
			}
			if row.values != nil {
				batch.add(row)
			}
			if entry.Issue != "" || entry.Digest != "" {
				batch.entries = append(batch.entries, entry)
			}
			j.Cursor = key
			j.Scanned++
			if batch.bytes >= 16<<20 || j.Scanned%10000 == 0 {
				if err := r.flush(ctx, j, &batch); err != nil {
					return err
				}
			}
		}
		if len(page) < migrationPageSize {
			if j.Window.TargetScan {
				for id, live := range r.live {
					if live.Chat == j.Window.Chat && live.Created >= j.Window.From.UnixMilli() && live.Created < j.Window.Until.UnixMilli() {
						batch.entries = append(batch.entries, migrationEntry{ID: id, Chat: live.Chat, Issue: "missing_worker_target"})
						j.Exceptions++
					}
				}
			}
			j.Done = true
			j.Verified = r.Mode == "verify" && j.Exceptions == 0
			return r.flush(ctx, j, &batch)
		}
		if r.Pause > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(r.Pause):
			}
		}
	}
	return nil
}

// History and verification both inspect unmerged rows before accepting a
// logical ID. Only identical retries may be collapsed. The reverse scan is
// directional: an old MySQL-only row is never a reason to delete or rewrite.
func (r *migrationRunner) compare(w migrationWindow, id string, src, dst []chRow) (migrationEntry, chRow) {
	entry := migrationEntry{ID: id, Chat: w.Chat}
	issue := func(reason string) (migrationEntry, chRow) { entry.Issue = reason; return entry, chRow{} }
	var historical chRow
	if len(src) > 0 {
		var err error
		historical, err = normalizeFrozen(src)
		if err != nil {
			return issue("invalid_or_conflicting_source")
		}
		if !w.TargetScan && len(src) == 2 && !w.Chat {
			return migrationEntry{}, chRow{}
		}
		entry.Chat = historical.chat
		entry.Digest, err = migrationDigest(historical)
		if err != nil {
			return issue("invalid_json")
		}
	}
	if len(dst) == 0 {
		switch r.Mode {
		case "history":
			return entry, historical
		case "preflight":
			return entry, chRow{}
		default:
			return issue("missing_target")
		}
	}
	actual := dst[0]
	digest, err := migrationDigest(actual)
	if err != nil {
		return issue("invalid_target")
	}
	for _, other := range dst[1:] {
		if !sameMigrationRow(actual, other) {
			return issue("conflicting_target_ids")
		}
	}
	if len(src) > 0 && !sameMigrationRow(actual, historical) {
		return issue("different_fields")
	}
	if !w.TargetScan {
		return entry, chRow{}
	}
	entry.Digest = digest
	live, known := r.live[id]
	if known {
		if live.Chat != actual.chat || live.Digest != digest || live.Created != migrationCreated(actual).UnixMilli() || live.Channel != actual.values[1] || live.Env != actual.values[2] {
			return issue("worker_mismatch")
		}
		delete(r.live, id)
	} else if len(src) == 0 {
		return issue("unexpected_target")
	}
	if r.Mode == "reverse" && len(src) == 0 {
		restored, err := normalizeFrozen([]chRow{mysqlSourceRow(actual)})
		if err != nil || !sameMigrationRow(restored, actual) {
			return issue("not_reversible")
		}
		return entry, actual
	}
	return entry, chRow{}
}

func mysqlSourceRow(row chRow) chRow {
	if row.chat {
		return row
	}
	return chRow{values: mysqlValues(row)}
}

// Read back through the same transaction before committing. This catches
// truncation, JSON number coercion, and lost NULLs even on permissive servers.
func (r *migrationRunner) restore(ctx context.Context, rows []chRow) error {
	if !r.ApproveReverse || r.Mode != "reverse" {
		return errors.New("rollback not approved")
	}
	tx, err := r.mysql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	chat := rows[0].chat
	q := "INSERT INTO " + chTable(chat) + " (" + mysqlColumns(chat) + ") VALUES (" + placeholders(len(mysqlValues(rows[0]))) + ")"
	ids := make([]any, len(rows))
	for i, row := range rows {
		ids[i] = row.values[0]
		if _, err := tx.ExecContext(ctx, q, mysqlValues(row)...); err != nil {
			return err
		}
	}
	got, err := migrationLookup(ctx, tx, true, ids)
	if err != nil {
		return err
	}
	for _, row := range rows {
		v, err := normalizeFrozen(got[row.values[0].(string)])
		if err != nil || !sameMigrationRow(v, row) {
			return ErrInvalidRecord
		}
	}
	return tx.Commit()
}

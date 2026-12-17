package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"hitall.com/middle-platform/sdk-service/internal/eventarchive"
	"hitall.com/middle-platform/shared/bootstrap"
	"hitall.com/middle-platform/shared/charchive"
)

func options(args []string, out io.Writer) (eventarchive.Migration, error) {
	var m eventarchive.Migration
	var from, until string
	f := flag.NewFlagSet("sdk-event-migrate", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.BoolVar(&m.All, "all", false, "discover all MySQL channels, environments and dates (preflight/history only)")
	f.StringVar(&m.Mode, "mode", "", "preflight | history | verify | reverse")
	f.StringVar(&m.Table, "table", "all", "logical table: event | chat | all")
	f.Int64Var(&m.Channel, "channel-app-id", 0, "channel app ID")
	f.StringVar(&m.Env, "env", "", "prod | test")
	f.StringVar(&from, "from", "", "inclusive RFC3339 time")
	f.StringVar(&until, "until", "", "exclusive RFC3339 time")
	f.StringVar(&m.Snapshot, "snapshot", "", "immutable source snapshot identity (not a DSN)")
	f.StringVar(&m.Target, "target", "", "immutable destination identity (not a DSN)")
	f.StringVar(&m.Directory, "state-dir", "", "private directory for this run")
	f.StringVar(&m.Manifest, "manifest", "", "frozen worker JSONL manifest for verify/reverse")
	f.BoolVar(&m.ApproveReverse, "approve-reverse", false, "allow INSERT into MySQL only in reverse mode")
	f.DurationVar(&m.Pause, "page-pause", 0, "optional delay after each full page")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			f.SetOutput(out)
			f.PrintDefaults()
		}
		return m, err
	}
	if f.NArg() != 0 {
		return m, errors.New("unexpected arguments")
	}
	if m.All {
		var conflict, hasPause bool
		f.Visit(func(v *flag.Flag) {
			switch v.Name {
			case "page-pause":
				hasPause = true
			case "mode", "all", "state-dir":
			default:
				conflict = true
			}
		})
		if conflict {
			return m, errors.New("-all only accepts -mode, -state-dir and -page-pause")
		}
		if m.Directory == "" {
			m.Directory = "migration-state/all"
		}
		if !hasPause {
			m.Pause = 100 * time.Millisecond
		}
		return m, m.Validate()
	}
	var err error
	if m.From, err = time.Parse(time.RFC3339Nano, from); err != nil {
		return m, err
	}
	if m.Until, err = time.Parse(time.RFC3339Nano, until); err != nil {
		return m, err
	}
	return m, m.Validate()
}

func run(ctx context.Context, m eventarchive.Migration) error {
	dsn := os.Getenv("SDK_EVENT_MIGRATE_MYSQL_DSN")
	if m.Mode == "reverse" {
		dsn = os.Getenv("SDK_EVENT_MIGRATE_REVERSE_MYSQL_DSN")
	}
	if dsn == "" {
		return errors.New("missing MySQL DSN")
	}
	mysql, err := bootstrap.OpenMySQL(bootstrap.MySQLConfig{DSN: dsn, MaxOpenConns: 2, MaxIdleConns: 1, ConnMaxLifetime: "5m"})
	if err != nil {
		return err
	}
	defer mysql.Close()
	if m.Mode == "preflight" {
		return m.Migrate(ctx, mysql, nil, os.Stdout)
	}
	ch, err := charchive.OpenClickHouse(os.Getenv("SDK_EVENT_MIGRATE_CLICKHOUSE_DSN"))
	if err != nil {
		return err
	}
	defer ch.Close()
	return m.Migrate(ctx, mysql, ch, os.Stdout)
}

func main() {
	m, err := options(os.Args[1:], os.Stdout)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "invalid migration parameters; see -help")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err = run(ctx, m)
	stop()
	if err != nil {
		fmt.Fprintf(os.Stderr, "migration stopped (%T); review private state before retry\n", err)
		os.Exit(1)
	}
}

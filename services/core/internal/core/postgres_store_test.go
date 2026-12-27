package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/pressly/goose/v3"
)

// Requires a disposable PostgreSQL database with CREATE SCHEMA permission.
func pgTestDSN(t *testing.T, ctx context.Context) string {
	t.Helper()
	return pgTestDSNFor(t, ctx, "CORE_TEST_DATABASE_URL")
}

func pgTestDSNFor(t *testing.T, ctx context.Context, variable string) string {
	t.Helper()
	dsn := os.Getenv(variable)
	if dsn == "" {
		t.Skipf("set %s to run PostgreSQL integration tests", variable)
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("CORE_TEST_DATABASE_URL must be a PostgreSQL URL")
	}
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	schema, err := newID("core_test_")
	if err != nil {
		t.Fatal(err)
	}
	identifier := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+identifier); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(cleanup, "DROP SCHEMA "+identifier+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}

func TestPostgresLegacyImportAndPrivateIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dsn := pgTestDSN(t, ctx)
	legacyDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer legacyDB.Close()
	provider, err := goose.NewProvider(goose.DialectPostgres, legacyDB, migrationFiles())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 1); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	legacy := NewState()
	legacy.Sessions["old_session"] = Session{Tenant: "merchant-a", Expires: at.Add(time.Hour)}
	legacy.Instances["instance"] = Instance{ID: "instance", Tenant: "merchant-a", AppID: "copywriter", Version: "1.0.0", Name: "Sample", Config: Config{Product: "中文"}, CreatedAt: at, UpdatedAt: at}
	legacy.Runs["run"] = Run{ID: "run", Tenant: "merchant-a", InstanceID: "instance", Status: pending, Budget: 20, Holds: map[string]int64{"usage": 5}, CreatedAt: at, UpdatedAt: at}
	legacy.Idempotency["merchant-a:request"] = Idempotency{RunID: "run", Fingerprint: "fingerprint"}
	legacy.Logs["run"] = []Log{{At: at, Message: "queued"}, {At: at, Message: "waiting"}}
	legacy.Jobs["start:run"] = Job{RunID: "run", Due: at, LeaseUntil: at.Add(time.Minute), Lease: "lease", Kind: "start", Attempts: 2}
	legacy.Ledger = []Ledger{{Tenant: "merchant-a", RunID: "run", Type: "freeze", Amount: 20, At: at.Add(123 * time.Nanosecond)}}
	orig, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacyDB.ExecContext(ctx, `INSERT INTO core_demo_state (id, document) VALUES (1, $1::jsonb)`, orig); err != nil {
		t.Fatal(err)
	}
	private, err := OpenPGStoreMode(ctx, dsn, "private")
	if err != nil {
		t.Fatal(err)
	}
	defer private.Close()
	if err := private.Read(ctx, func(s *State) error {
		if !reflect.DeepEqual(s, NewState()) {
			return errors.New("private namespace was not empty")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := private.Update(ctx, func(s *State) error {
		const amount = int64(9007199254740993) // deliberately not exactly representable by float64
		s.Ledger = append(s.Ledger, Ledger{Tenant: "private-tenant", Type: "credit", Amount: amount, At: at})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		demo, err := OpenPGStore(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		err = demo.Read(ctx, func(s *State) error {
			if !reflect.DeepEqual(s, legacy) {
				return errors.New("legacy demo state was not imported exactly once")
			}
			return nil
		})
		demo.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := private.Read(ctx, func(s *State) error {
		if len(s.Sessions) != 0 || len(s.Runs) != 0 || len(s.Ledger) != 1 || s.Ledger[0].Amount != 9007199254740993 || s.Ledger[0].RunID != "" {
			return errors.New("private ledger integer grant or namespace isolation was lost")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresSerializedAtomicLedger(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dsn := pgTestDSN(t, ctx)
	first, err := OpenPGStoreMode(ctx, dsn, "private")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := OpenPGStoreMode(ctx, dsn, "private")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	const writers = 12
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	at := time.Now().UTC().Truncate(time.Microsecond)
	for i := 0; i < writers; i++ {
		store := first
		if i%2 == 0 {
			store = second
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- store.Update(ctx, func(s *State) error {
				r := s.Runs["run"]
				r.ID = "run"
				if r.Holds == nil {
					r.Holds = map[string]int64{}
				}
				r.Holds["count"]++ // in-place map changes must persist too
				r.Spent++
				s.Runs[r.ID] = r
				s.Ledger = append(s.Ledger, Ledger{Tenant: "tenant", RunID: r.ID, Type: "charge", Amount: r.Spent, At: at})
				return nil
			})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := first.Update(ctx, func(s *State) error {
		s.Ledger[0].Amount++
		return nil
	}); err == nil {
		t.Fatal("ledger history was mutable through the callback")
	}
	if _, err := first.pool.Exec(ctx, `DELETE FROM core_ledger_entries WHERE namespace = 'private'`); err == nil {
		t.Fatal("ledger history was mutable through SQL")
	}
	if err := first.Update(ctx, func(s *State) error {
		delete(s.Runs, "run")
		s.Ledger = append(s.Ledger, Ledger{Tenant: "tenant", Type: "charge", Amount: 0, At: at})
		return nil
	}); err == nil {
		t.Fatal("invalid integer ledger entry was allowed")
	}
	if err := second.Read(ctx, func(s *State) error {
		if r := s.Runs["run"]; r.Spent != writers || r.Holds["count"] != writers || len(s.Ledger) != writers {
			return fmt.Errorf("lost concurrent writes or failed rollback: spent=%d, holds=%d, ledger=%d", r.Spent, r.Holds["count"], len(s.Ledger))
		}
		for i, entry := range s.Ledger {
			if entry.Amount != int64(i+1) {
				return fmt.Errorf("ledger order or history changed at entry %d: %d", i, entry.Amount)
			}
		}
		delete(s.Runs, "run") // a Read callback cannot persist changes
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := first.Read(ctx, func(s *State) error {
		if s.Runs["run"].Spent != writers {
			return errors.New("read callback mutated persisted state")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

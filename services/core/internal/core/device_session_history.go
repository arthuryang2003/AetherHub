package core

import (
	"context"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
)

// This is the full persistence allowlist. The broker owns the live session and
// never restores a principal, device, stream or lease from a summary.
type deviceSessionSummary struct {
	ID                               string
	Owner                            brokerAccountKey
	CreatedAt, UpdatedAt             time.Time
	StartedAt, StoppedAt, ReleasedAt *time.Time
	Status, Release                  string
	Revision                         int64
}

func summaryTime(at time.Time) time.Time { return at.UTC().Truncate(time.Microsecond) }

func (b *appSessionBroker) recordHistoryLocked(s *brokerSession, at time.Time) {
	if b.history == nil {
		return
	}
	if at = summaryTime(at); at.After(s.history.UpdatedAt) {
		s.history.UpdatedAt = at
	}
	s.history.Status, s.history.Release = s.view.Status, s.view.Release
	s.history.Revision++
	b.history[s.view.ID] = s.history
}

func (b *appSessionBroker) admitHistory(ctx context.Context, pg *PGStore, id string) error {
	b.mu.Lock()
	s := b.byID[id]
	if s == nil {
		b.mu.Unlock()
		return missing()
	}
	snapshot, admitted := s.history, s.historyAdmitted
	b.mu.Unlock()
	if admitted {
		return nil
	}

	// No execution gate or broker lock during I/O. A node can claim only after
	// the reservation is durable. Replays can retry an interrupted insert.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := pg.writeDeviceSessionHistory(ctx, []deviceSessionSummary{snapshot}); err != nil {
		return problem(503, "recent_unavailable", "Task history is temporarily unavailable")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	s.historyAdmitted = true
	b.ackHistoryLocked(snapshot)
	return nil
}

func (b *appSessionBroker) ackHistoryLocked(written deviceSessionSummary) {
	if b.history[written.ID].Revision == written.Revision {
		delete(b.history, written.ID)
	}
}

func (b *appSessionBroker) recentHistory(owner brokerAccountKey) map[string]deviceSessionSummary {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.reapLocked(b.now())
	out := make(map[string]deviceSessionSummary)
	for id, s := range b.byID {
		if s.history.Owner == owner {
			out[id] = s.history
		}
	}
	for id, item := range b.history {
		if item.Owner == owner {
			out[id] = item
		}
	}
	return out
}

const upsertDeviceSessionHistory = `
	INSERT INTO core_device_session_history AS history
	    (session_id, tenant_id, account_id, created_at, updated_at, started_at, stopped_at, released_at, status, release, revision)
	VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
	ON CONFLICT (session_id) DO UPDATE
	SET updated_at = EXCLUDED.updated_at, started_at = EXCLUDED.started_at,
	    stopped_at = EXCLUDED.stopped_at, released_at = EXCLUDED.released_at,
	    status = EXCLUDED.status, release = EXCLUDED.release, revision = EXCLUDED.revision
	WHERE history.tenant_id = EXCLUDED.tenant_id AND history.account_id = EXCLUDED.account_id
	  AND history.revision < EXCLUDED.revision`

func (s deviceSessionSummary) args() []any {
	return []any{s.ID, s.Owner.tenant, s.Owner.account, s.CreatedAt, s.UpdatedAt, s.StartedAt, s.StoppedAt, s.ReleasedAt,
		s.Status, s.Release, s.Revision}
}

func (pg *PGStore) writeDeviceSessionHistory(ctx context.Context, items []deviceSessionSummary) error {
	if len(items) == 1 {
		_, err := pg.pool.Exec(ctx, upsertDeviceSessionHistory, items[0].args()...)
		return err
	}
	batch := &pgx.Batch{}
	for _, item := range items {
		batch.Queue(upsertDeviceSessionHistory, item.args()...)
	}
	return pg.pool.SendBatch(ctx, batch).Close()
}

func (pg *PGStore) readDeviceSessionHistory(ctx context.Context, owner brokerAccountKey, cursor runCursor, limit int) ([]deviceSessionSummary, error) {
	var after any
	if cursor.ID != "" {
		truncated := summaryTime(cursor.UpdatedAt)
		after = truncated
		if !cursor.UpdatedAt.Equal(truncated) {
			// All devices at this microsecond are older than the run cursor.
			cursor.ID = ""
		}
	}
	rows, err := pg.pool.Query(ctx, `
		SELECT session_id, created_at, updated_at, started_at, stopped_at, released_at, status, release
		FROM core_device_session_history
		WHERE tenant_id = $1 AND account_id = $2
		  AND ($3::timestamptz IS NULL OR created_at < $3 OR (created_at = $3 AND session_id > $4))
		ORDER BY created_at DESC, session_id
		LIMIT $5`, owner.tenant, owner.account, after, cursor.ID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []deviceSessionSummary
	for rows.Next() {
		var item deviceSessionSummary
		if err := rows.Scan(&item.ID, &item.CreatedAt, &item.UpdatedAt, &item.StartedAt, &item.StoppedAt, &item.ReleasedAt,
			&item.Status, &item.Release); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (b *appSessionBroker) flushHistory(ctx context.Context, pg *PGStore) error {
	b.mu.Lock()
	items := make([]deviceSessionSummary, 0, len(b.history))
	for _, item := range b.history {
		items = append(items, item)
	}
	b.mu.Unlock()
	if len(items) == 0 {
		return nil
	}

	if err := pg.writeDeviceSessionHistory(ctx, items); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, item := range items {
		b.ackHistoryLocked(item)
	}
	return nil
}

func (a *API) runDeviceSessionHistory(ctx context.Context, pg *PGStore) {
	b := a.appSessions()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	failing := false
	flush := func(parent context.Context) {
		b.Sweep(nil, nil)
		write, cancel := context.WithTimeout(parent, 2*time.Second)
		defer cancel()
		err := b.flushHistory(write, pg)
		if err != nil && !failing {
			log.Print("core: device session history persistence unavailable")
		}
		failing = err != nil
	}
	for {
		select {
		case <-ctx.Done():
			flush(context.Background())
			return
		case <-tick.C:
			flush(ctx)
		}
	}
}

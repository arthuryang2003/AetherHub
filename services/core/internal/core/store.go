package core

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/gofrs/flock"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

// Store provides serialized state transactions. Callbacks must not perform external I/O.
type Store interface {
	Read(context.Context, func(*State) error) error
	Update(context.Context, func(*State) error) error
	Close()
}

type FileStore struct{ path string }

func OpenFileStore(path string) (*FileStore, error) {
	if path == "" {
		return nil, errors.New("empty state path")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	return &FileStore{path: path}, nil
}
func (s *FileStore) Close()                                               {}
func (s *FileStore) Read(ctx context.Context, f func(*State) error) error { return s.tx(ctx, f, false) }
func (s *FileStore) Update(ctx context.Context, f func(*State) error) error {
	return s.tx(ctx, f, true)
}
func (s *FileStore) tx(ctx context.Context, f func(*State) error, write bool) error {
	lock := flock.New(s.path+".lock", flock.SetPermissions(0600))
	ok, err := lock.TryLockContext(ctx, 10*time.Millisecond)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("state lock unavailable")
	}
	defer lock.Close()
	state := NewState()
	b, err := os.ReadFile(s.path)
	switch {
	case err == nil:
		if err := json.Unmarshal(b, state); err != nil {
			return fmt.Errorf("decode state: %w", err)
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	var beforeModels State
	if write && (len(state.ModelServices) != 0 || len(state.ModelServiceDefaults) != 0) {
		var snapshot struct {
			ModelServices        map[string]ModelServiceRecord        `json:"model_services,omitempty"`
			ModelServiceDefaults map[string]ModelServiceDefaultRecord `json:"model_service_defaults,omitempty"`
		}
		if err := json.Unmarshal(b, &snapshot); err != nil {
			return errors.New("decode model service before-image")
		}
		beforeModels.ModelServices, beforeModels.ModelServiceDefaults = snapshot.ModelServices, snapshot.ModelServiceDefaults
	}
	if err := f(state); err != nil || !write {
		return err
	}
	if err := validateModelServicesState(&beforeModels, state); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(s.path), "state-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err = json.NewEncoder(file).Encode(state); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), s.path)
}

//go:embed migrations/*.sql
var migrations embed.FS

func migrationFiles() fs.FS {
	m, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err)
	}
	return m
}

type PGStore struct {
	pool      *pgxpool.Pool
	namespace string
}

// OpenPGStore is the historical demo opener. Services must supply their configured mode.
func OpenPGStore(ctx context.Context, dsn string) (*PGStore, error) {
	return OpenPGStoreMode(ctx, dsn, "demo")
}

func OpenPGStoreMode(ctx context.Context, dsn, mode string) (*PGStore, error) {
	if mode != modeDemo && mode != modePrivate && mode != authModeEmailCookie {
		return nil, errors.New("invalid PostgreSQL core namespace")
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL core configuration")
	}
	if (mode == authModeEmailCookie) != (config.Database == emailDatabaseName) {
		return nil, errors.New("email-cookie and legacy modes require separate databases")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrationFiles())
	if err != nil {
		return nil, err
	}
	// Serialize migrations across API, gateway and worker startup.
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	var database string
	if err := conn.QueryRowContext(ctx, "SELECT current_database()").Scan(&database); err != nil {
		return nil, err
	}
	if (mode == authModeEmailCookie) != (database == emailDatabaseName) {
		return nil, errors.New("email-cookie and legacy modes require separate databases")
	}
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock(426848095)`); err != nil {
		return nil, err
	}
	defer conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock(426848095)`)
	if mode == authModeEmailCookie {
		var exists bool
		if err := conn.QueryRowContext(ctx, "SELECT to_regclass('core_namespaces') IS NOT NULL").Scan(&exists); err != nil {
			return nil, err
		}
		if exists {
			var legacy bool
			if err := conn.QueryRowContext(ctx, "SELECT EXISTS (SELECT FROM core_namespaces WHERE namespace <> $1)", mode).Scan(&legacy); err != nil {
				return nil, err
			}
			if legacy {
				return nil, errors.New("email-cookie cannot initialize a database containing legacy state")
			}
		}
	}
	if _, err := provider.Up(ctx); err != nil {
		return nil, err
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	store := &PGStore{pool: pool, namespace: mode}
	if err := store.initialize(ctx); err != nil {
		store.Close()
		return nil, err
	}
	return store, nil
}

func (s *PGStore) initialize(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO core_namespaces (namespace) VALUES ($1) ON CONFLICT DO NOTHING`, s.namespace)
		if err != nil || tag.RowsAffected() == 0 || s.namespace != "demo" {
			return err
		}
		// Import once, and only to demo. The original table is retained for backup;
		// cutover must stop legacy writers before starting new services.
		var raw []byte
		err = tx.QueryRow(ctx, `SELECT document FROM core_demo_state WHERE id = 1 FOR UPDATE`).Scan(&raw)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		state := NewState()
		if err := json.Unmarshal(raw, state); err != nil {
			return fmt.Errorf("decode legacy demo state: %w", err)
		}
		return s.persist(ctx, tx, NewState(), state)
	})
}

func (s *PGStore) Close() { s.pool.Close() }

func (s *PGStore) Read(ctx context.Context, f func(*State) error) error {
	return s.readState(ctx, true, f)
}

func (s *PGStore) readState(ctx context.Context, withLedger bool, f func(*State) error) error {
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		state, err := s.loadState(ctx, tx, withLedger)
		if err != nil {
			return err
		}
		return f(state)
	})
}

func (s *PGStore) Update(ctx context.Context, f func(*State) error) error {
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		return s.updateTx(ctx, tx, f)
	})
}

func (s *PGStore) updateTx(ctx context.Context, tx pgx.Tx, f func(*State) error) error {
	var namespace string
	if err := tx.QueryRow(ctx, "SELECT namespace FROM core_namespaces WHERE namespace = $1 FOR UPDATE", s.namespace).Scan(&namespace); err != nil {
		return err
	}
	// READ COMMITTED takes a fresh snapshot after a previous writer drops the lock.
	state, err := s.load(ctx, tx)
	if err != nil {
		return err
	}
	// Keep a deep, independent before-image so callbacks may freely mutate nested
	// run details, log slices, and ledger values. It never goes into PostgreSQL.
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	before := NewState()
	if err := json.Unmarshal(raw, before); err != nil {
		return err
	}
	if err := f(state); err != nil {
		return err
	}
	return s.persist(ctx, tx, before, state)
}

func (s *PGStore) load(ctx context.Context, tx pgx.Tx) (*State, error) {
	return s.loadState(ctx, tx, true)
}

func (s *PGStore) loadState(ctx context.Context, tx pgx.Tx, withLedger bool) (*State, error) {
	state := NewState()
	queries := []struct {
		query string
		scan  func(pgx.Rows) error
	}{
		{`SELECT token_hash, tenant_id, expires_at, details FROM core_sessions WHERE namespace = $1`, func(row pgx.Rows) error {
			var key, tenant string
			var expires time.Time
			var details []byte
			var v Session
			if err := row.Scan(&key, &tenant, &expires, &details); err != nil {
				return err
			}
			if err := json.Unmarshal(details, &v); err != nil {
				return err
			}
			v.Tenant, v.Expires = tenant, expires.UTC()
			state.Sessions[key] = v
			return nil
		}},
		{`SELECT id, tenant_id, app_id, version, name, product, script, created_at, updated_at FROM core_instances WHERE namespace = $1`, func(row pgx.Rows) error {
			var v Instance
			if err := row.Scan(&v.ID, &v.Tenant, &v.AppID, &v.Version, &v.Name, &v.Config.Product, &v.Config.Script, &v.CreatedAt, &v.UpdatedAt); err != nil {
				return err
			}
			v.CreatedAt, v.UpdatedAt = v.CreatedAt.UTC(), v.UpdatedAt.UTC()
			state.Instances[v.ID] = v
			return nil
		}},
		{`SELECT id, tenant_id, instance_id, status, budget, spent, details FROM core_runs WHERE namespace = $1`, func(row pgx.Rows) error {
			var id, tenant, instance, status string
			var budget, spent int64
			var details []byte
			if err := row.Scan(&id, &tenant, &instance, &status, &budget, &spent, &details); err != nil {
				return err
			}
			var v Run
			if err := json.Unmarshal(details, &v); err != nil {
				return err
			}
			v.ID, v.Tenant, v.InstanceID, v.Status, v.Budget, v.Spent = id, tenant, instance, status, budget, spent
			state.Runs[id] = v
			return nil
		}},
		{`SELECT request_key, run_id, fingerprint FROM core_idempotency WHERE namespace = $1`, func(row pgx.Rows) error {
			var key string
			var v Idempotency
			if err := row.Scan(&key, &v.RunID, &v.Fingerprint); err != nil {
				return err
			}
			state.Idempotency[key] = v
			return nil
		}},
		{`SELECT job_key, run_id, due_at, lease_until, lease, kind, attempts FROM core_jobs WHERE namespace = $1`, func(row pgx.Rows) error {
			var key string
			var v Job
			if err := row.Scan(&key, &v.RunID, &v.Due, &v.LeaseUntil, &v.Lease, &v.Kind, &v.Attempts); err != nil {
				return err
			}
			v.Due, v.LeaseUntil = v.Due.UTC(), v.LeaseUntil.UTC()
			state.Jobs[key] = v
			return nil
		}},
		{`SELECT run_id, logged_at, message FROM core_logs WHERE namespace = $1 ORDER BY run_id, position`, func(row pgx.Rows) error {
			var id string
			var v Log
			if err := row.Scan(&id, &v.At, &v.Message); err != nil {
				return err
			}
			v.At = v.At.UTC()
			state.Logs[id] = append(state.Logs[id], v)
			return nil
		}},
		{`SELECT id, tenant_id, operator_username, status, details FROM core_gpu_reservation WHERE namespace=$1`, func(row pgx.Rows) error {
			var id, tenant, operator, status string
			var details []byte
			if err := row.Scan(&id, &tenant, &operator, &status, &details); err != nil {
				return err
			}
			var job gpuJob
			if err := json.Unmarshal(details, &job); err != nil {
				return err
			}
			job.ID, job.Tenant, job.Operator, job.Status = id, tenant, operator, status
			state.GPUJob = &job
			return nil
		}},
		{`SELECT device_tag,details FROM core_node_pairings WHERE namespace=$1`, stateMapScan(state.NodePairings)},
		{`SELECT id,details FROM core_nodes WHERE namespace=$1`, stateMapScan(state.Nodes)},
		{`SELECT account_id,node_id FROM core_chat_primary_devices WHERE namespace=$1`, func(row pgx.Rows) error {
			var accountID, nodeID string
			if err := row.Scan(&accountID, &nodeID); err != nil {
				return err
			}
			state.ChatPrimaryDevices[accountID] = nodeID
			return nil
		}},
		{`SELECT id,details FROM core_node_tasks WHERE namespace=$1`, stateMapScan(state.NodeTasks)},
		{`SELECT username, details FROM core_registered_accounts WHERE namespace=$1`, func(row pgx.Rows) error {
			var k string
			var b []byte
			if err := row.Scan(&k, &b); err != nil {
				return err
			}
			var v registeredAccount
			if err := json.Unmarshal(b, &v); err != nil {
				return err
			}
			v.Username = k
			state.Registered[k] = v
			return nil
		}},
		{`SELECT code_hash, details FROM core_wallet_codes WHERE namespace=$1`, func(row pgx.Rows) error {
			var k string
			var b []byte
			if err := row.Scan(&k, &b); err != nil {
				return err
			}
			var v walletCode
			if err := json.Unmarshal(b, &v); err != nil {
				return err
			}
			state.WalletCodes[k] = v
			return nil
		}},
		{`SELECT id, details FROM core_chat_conversations WHERE namespace=$1`, func(row pgx.Rows) error {
			var id string
			var details []byte
			if err := row.Scan(&id, &details); err != nil {
				return err
			}
			var t chatConversation
			if err := json.Unmarshal(details, &t); err != nil {
				return err
			}
			t.ID = id
			state.Chats[id] = t
			return nil
		}},
		{`SELECT id, details FROM core_live_trial WHERE namespace=$1`, func(row pgx.Rows) error {
			var id string
			var details []byte
			if err := row.Scan(&id, &details); err != nil {
				return err
			}
			var job trialRun
			if err := json.Unmarshal(details, &job); err != nil {
				return err
			}
			job.ID, state.LiveTrial = id, &job
			return nil
		}},
	}
	if withLedger {
		queries = append(queries, struct {
			query string
			scan  func(pgx.Rows) error
		}{`SELECT tenant_id, run_id, kind, amount, COALESCE(amount_minor,0), occurred_at, submicro_ns, details FROM core_ledger_entries WHERE namespace = $1 ORDER BY sequence`, func(row pgx.Rows) error {
			var tenant, runID, kind string
			var amount, minor int64
			var at time.Time
			var submicroNS int16
			var details []byte
			if err := row.Scan(&tenant, &runID, &kind, &amount, &minor, &at, &submicroNS, &details); err != nil {
				return err
			}
			var v Ledger
			if err := json.Unmarshal(details, &v); err != nil {
				return err
			}
			v.Tenant, v.RunID, v.Type, v.Amount, v.Minor, v.At = tenant, runID, kind, amount, minor, at.UTC().Add(time.Duration(submicroNS))
			state.Ledger = append(state.Ledger, v)
			return nil
		}})
	}
	for _, q := range queries {
		rows, err := tx.Query(ctx, q.query, s.namespace)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			if err := q.scan(rows); err != nil {
				rows.Close()
				return nil, err
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	if err := loadModelServices(ctx, tx, s.namespace, state); err != nil {
		return nil, err
	}
	return state, nil
}

func stateMapScan[V any](m map[string]V) func(pgx.Rows) error {
	return func(row pgx.Rows) error {
		var key string
		var raw []byte
		if e := row.Scan(&key, &raw); e != nil {
			return e
		}
		var v V
		if e := json.Unmarshal(raw, &v); e != nil {
			return e
		}
		m[key] = v
		return nil
	}
}

// persistMap changes only rows the callback touched, retaining stable relational keys.
func persistMap[V any](before, after map[string]V, remove func(string) error, put func(string, V) error) error {
	for key := range before {
		if _, exists := after[key]; !exists {
			if err := remove(key); err != nil {
				return err
			}
		}
	}
	for key, v := range after {
		if old, exists := before[key]; !exists || !reflect.DeepEqual(old, v) {
			if err := put(key, v); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *PGStore) persist(ctx context.Context, tx pgx.Tx, before, after *State) error {
	if err := persistModelServices(ctx, tx, s.namespace, before, after); err != nil {
		return err
	}
	if len(after.Ledger) < len(before.Ledger) {
		return errors.New("core ledger is append-only")
	}
	for index, entry := range before.Ledger {
		if !reflect.DeepEqual(entry, after.Ledger[index]) {
			return errors.New("core ledger is append-only")
		}
	}
	exec := func(query string, args ...any) error {
		_, err := tx.Exec(ctx, query, append([]any{s.namespace}, args...)...)
		return err
	}
	if before.GPUJob != nil && (after.GPUJob == nil || after.GPUJob.ID != before.GPUJob.ID || after.GPUJob.Tenant != before.GPUJob.Tenant || after.GPUJob.Operator != before.GPUJob.Operator || after.GPUJob.ReservationKey != before.GPUJob.ReservationKey) {
		return errors.New("GPU verification reservation identity is immutable")
	}
	if !reflect.DeepEqual(before.GPUJob, after.GPUJob) && after.GPUJob != nil {
		j := after.GPUJob
		details, err := json.Marshal(j)
		if err != nil {
			return err
		}
		if err := exec(`INSERT INTO core_gpu_reservation (namespace,id,tenant_id,operator_username,status,details)
		VALUES ($1,$2,$3,$4,$5,$6::jsonb - ARRAY['id','tenant','operator','status'])
		ON CONFLICT (namespace) DO UPDATE SET status=EXCLUDED.status,details=EXCLUDED.details`, j.ID, j.Tenant, j.Operator, j.Status, details); err != nil {
			return err
		}
	}
	if j := before.LiveTrial; j != nil && (after.LiveTrial == nil || after.LiveTrial.ID != j.ID || after.LiveTrial.Tenant != j.Tenant || after.LiveTrial.Operator != j.Operator || after.LiveTrial.Key != j.Key || after.LiveTrial.Instance != j.Instance || !after.LiveTrial.ArmUntil.Equal(j.ArmUntil)) {
		return errors.New("LiveTalking trial identity is immutable")
	}
	if j := before.LiveTrial; j != nil && ((j.LeaseTag != "" && j.LeaseTag != after.LiveTrial.LeaseTag) || (j.StreamOpened && !after.LiveTrial.StreamOpened) || after.LiveTrial.Utterance < j.Utterance) {
		return errors.New("LiveTalking trial lease or stream cannot rearm")
	}
	if !reflect.DeepEqual(before.LiveTrial, after.LiveTrial) && after.LiveTrial != nil {
		j := after.LiveTrial
		details, err := json.Marshal(j)
		if err != nil {
			return err
		}
		if err := exec(`INSERT INTO core_live_trial (namespace,id,details) VALUES ($1,$2,$3::jsonb - 'ID') ON CONFLICT (namespace) DO UPDATE SET details=EXCLUDED.details`, j.ID, details); err != nil {
			return err
		}
	}
	remove := func(query string) func(string) error {
		return func(key string) error { return exec(query, key) }
	}
	if err := persistMap(before.Sessions, after.Sessions,
		remove(`DELETE FROM core_sessions WHERE namespace = $1 AND token_hash = $2`), func(key string, v Session) error {
			details, err := json.Marshal(v)
			if err != nil {
				return err
			}
			return exec(`INSERT INTO core_sessions (namespace, token_hash, tenant_id, expires_at, details)
				VALUES ($1, $2, $3, $4, $5::jsonb - ARRAY['Tenant','Expires','tenant_id','expires'])
				ON CONFLICT (namespace, token_hash) DO UPDATE SET tenant_id = EXCLUDED.tenant_id, expires_at = EXCLUDED.expires_at, details = EXCLUDED.details`, key, v.Tenant, v.Expires, details)
		}); err != nil {
		return err
	}
	if e := persistMap(before.NodePairings, after.NodePairings, remove(`DELETE FROM core_node_pairings WHERE namespace=$1 AND device_tag=$2`), func(k string, v nodePairing) error {
		if old, ok := before.NodePairings[k]; ok && (old.CodeTag != v.CodeTag || !old.ExpiresAt.Equal(v.ExpiresAt) || (old.Owner != "" && (old.Owner != v.Owner || old.Tenant != v.Tenant)) || ((old.Status == "used" || old.Status == "denied") && old.Status != v.Status)) {
			return errors.New("node pairing cannot change owner, extend, or rearm")
		}
		b, e := json.Marshal(v)
		if e != nil {
			return e
		}
		return exec(`INSERT INTO core_node_pairings(namespace,device_tag,details) VALUES($1,$2,$3::jsonb) ON CONFLICT(namespace,device_tag) DO UPDATE SET details=EXCLUDED.details`, k, b)
	}); e != nil {
		return e
	}
	if e := persistMap(before.Nodes, after.Nodes, remove(`DELETE FROM core_nodes WHERE namespace=$1 AND id=$2`), func(k string, v nodeRecord) error {
		if k != v.ID {
			return errors.New("invalid node identity")
		}
		if old, ok := before.Nodes[k]; ok && (old.Owner != v.Owner || old.Tenant != v.Tenant || old.TokenTag != v.TokenTag || !old.ExpiresAt.Equal(v.ExpiresAt) || (!old.RevokedAt.IsZero() && !old.RevokedAt.Equal(v.RevokedAt))) {
			return errors.New("node owner, credential, and revocation are immutable")
		}
		b, e := json.Marshal(v)
		if e != nil {
			return e
		}
		return exec(`INSERT INTO core_nodes(namespace,id,details) VALUES($1,$2,$3::jsonb) ON CONFLICT(namespace,id) DO UPDATE SET details=EXCLUDED.details`, k, b)
	}); e != nil {
		return e
	}
	if e := persistMap(before.ChatPrimaryDevices, after.ChatPrimaryDevices,
		remove(`DELETE FROM core_chat_primary_devices WHERE namespace=$1 AND account_id=$2`), func(accountID, nodeID string) error {
			return exec(`INSERT INTO core_chat_primary_devices(namespace,account_id,node_id) VALUES($1,$2,$3)
				ON CONFLICT(namespace,account_id) DO UPDATE SET node_id=EXCLUDED.node_id`, accountID, nodeID)
		}); e != nil {
		return e
	}
	if e := persistMap(before.NodeTasks, after.NodeTasks, remove(`DELETE FROM core_node_tasks WHERE namespace=$1 AND id=$2`), func(k string, v nodeTask) error {
		if k != v.ID {
			return errors.New("invalid node task identity")
		}
		if old, ok := before.NodeTasks[k]; ok && (old.NodeID != v.NodeID || old.Owner != v.Owner || old.Tenant != v.Tenant || old.Kind != v.Kind || !old.ExpiresAt.Equal(v.ExpiresAt) || (old.LeaseTag != "" && old.LeaseTag != v.LeaseTag)) {
			return errors.New("node task cannot change identity or lease")
		}
		b, e := json.Marshal(v)
		if e != nil {
			return e
		}
		return exec(`INSERT INTO core_node_tasks(namespace,id,details) VALUES($1,$2,$3::jsonb) ON CONFLICT(namespace,id) DO UPDATE SET details=EXCLUDED.details`, k, b)
	}); e != nil {
		return e
	}
	for k := range before.Registered {
		if _, ok := after.Registered[k]; !ok {
			return errors.New("registered account record may not be dropped")
		}
	}
	if err := persistMap(before.Registered, after.Registered, remove(`DELETE FROM core_registered_accounts WHERE namespace=$1 AND username=$2`), func(k string, v registeredAccount) error {
		if k != v.Username {
			return errors.New("registered account key mismatch")
		}
		if old, ok := before.Registered[k]; ok && (old.Tenant != v.Tenant || old.PasswordHash != v.PasswordHash ||
			old.SelfRegistered != v.SelfRegistered || old.EmailInviteAccepted != v.EmailInviteAccepted ||
			!old.CreatedAt.Equal(v.CreatedAt) || (!old.RevokedAt.IsZero() && !old.RevokedAt.Equal(v.RevokedAt))) {
			return errors.New("registered account identity or revocation is immutable")
		}
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return exec(`INSERT INTO core_registered_accounts(namespace,username,details) VALUES($1,$2,$3::jsonb - 'username') ON CONFLICT(namespace,username) DO UPDATE SET details=EXCLUDED.details`, k, b)
	}); err != nil {
		return err
	}
	if err := persistMap(before.WalletCodes, after.WalletCodes, remove(`DELETE FROM core_wallet_codes WHERE namespace=$1 AND code_hash=$2`), func(k string, v walletCode) error {
		if old, ok := before.WalletCodes[k]; ok && !old.UsedAt.IsZero() {
			return errors.New("wallet code consumption is final")
		}
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return exec(`INSERT INTO core_wallet_codes(namespace,code_hash,details) VALUES($1,$2,$3::jsonb) ON CONFLICT(namespace,code_hash) DO UPDATE SET details=EXCLUDED.details`, k, b)
	}); err != nil {
		return err
	}
	if err := persistMap(before.Chats, after.Chats, remove(`DELETE FROM core_chat_conversations WHERE namespace=$1 AND id=$2`), func(id string, v chatConversation) error {
		if id != v.ID {
			return errors.New("chat key does not match ID")
		}
		if old, ok := before.Chats[id]; ok && (old.Tenant != v.Tenant || old.Owner != v.Owner || !old.CreatedAt.Equal(v.CreatedAt)) {
			return errors.New("chat owner is immutable")
		}
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return exec(`INSERT INTO core_chat_conversations(namespace,id,details) VALUES($1,$2,$3::jsonb - 'ID') ON CONFLICT(namespace,id) DO UPDATE SET details=EXCLUDED.details`, id, b)
	}); err != nil {
		return err
	}
	if err := persistMap(before.Instances, after.Instances,
		remove(`DELETE FROM core_instances WHERE namespace = $1 AND id = $2`), func(id string, v Instance) error {
			if id != v.ID {
				return errors.New("instance key does not match ID")
			}
			return exec(`INSERT INTO core_instances (namespace, id, tenant_id, app_id, version, name, product, script, created_at, updated_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
				ON CONFLICT (namespace, id) DO UPDATE SET tenant_id = EXCLUDED.tenant_id, app_id = EXCLUDED.app_id, version = EXCLUDED.version,
				name = EXCLUDED.name, product = EXCLUDED.product, script = EXCLUDED.script, created_at = EXCLUDED.created_at, updated_at = EXCLUDED.updated_at`, id, v.Tenant, v.AppID, v.Version, v.Name, v.Config.Product, v.Config.Script, v.CreatedAt, v.UpdatedAt)
		}); err != nil {
		return err
	}
	if err := persistMap(before.Runs, after.Runs,
		remove(`DELETE FROM core_runs WHERE namespace = $1 AND id = $2`), func(id string, v Run) error {
			if id != v.ID {
				return errors.New("run key does not match ID")
			}
			details, err := json.Marshal(v)
			if err != nil {
				return err
			}
			return exec(`INSERT INTO core_runs (namespace, id, tenant_id, instance_id, status, budget, spent, details)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb - ARRAY['id','tenant_id','instance_id','status','budget_cents','spent_cents'])
				ON CONFLICT (namespace, id) DO UPDATE SET tenant_id = EXCLUDED.tenant_id, instance_id = EXCLUDED.instance_id, status = EXCLUDED.status,
				budget = EXCLUDED.budget, spent = EXCLUDED.spent, details = EXCLUDED.details`, id, v.Tenant, v.InstanceID, v.Status, v.Budget, v.Spent, details)
		}); err != nil {
		return err
	}
	if err := persistMap(before.Idempotency, after.Idempotency,
		remove(`DELETE FROM core_idempotency WHERE namespace = $1 AND request_key = $2`), func(key string, v Idempotency) error {
			return exec(`INSERT INTO core_idempotency (namespace, request_key, run_id, fingerprint) VALUES ($1, $2, $3, $4)
				ON CONFLICT (namespace, request_key) DO UPDATE SET run_id = EXCLUDED.run_id, fingerprint = EXCLUDED.fingerprint`, key, v.RunID, v.Fingerprint)
		}); err != nil {
		return err
	}
	if err := persistMap(before.Jobs, after.Jobs,
		remove(`DELETE FROM core_jobs WHERE namespace = $1 AND job_key = $2`), func(key string, v Job) error {
			return exec(`INSERT INTO core_jobs (namespace, job_key, run_id, due_at, lease_until, lease, kind, attempts) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
				ON CONFLICT (namespace, job_key) DO UPDATE SET run_id = EXCLUDED.run_id, due_at = EXCLUDED.due_at, lease_until = EXCLUDED.lease_until,
				lease = EXCLUDED.lease, kind = EXCLUDED.kind, attempts = EXCLUDED.attempts`, key, v.RunID, v.Due, v.LeaseUntil, v.Lease, v.Kind, v.Attempts)
		}); err != nil {
		return err
	}
	removeLogs := remove(`DELETE FROM core_logs WHERE namespace = $1 AND run_id = $2`)
	if err := persistMap(before.Logs, after.Logs, removeLogs, func(id string, logs []Log) error {
		if err := removeLogs(id); err != nil {
			return err
		}
		if len(logs) == 0 {
			return nil
		}
		_, err := tx.CopyFrom(ctx, pgx.Identifier{"core_logs"}, []string{"namespace", "run_id", "position", "logged_at", "message"},
			pgx.CopyFromSlice(len(logs), func(i int) ([]any, error) {
				return []any{s.namespace, id, i, logs[i].At, logs[i].Message}, nil
			}))
		return err
	}); err != nil {
		return err
	}
	for _, v := range after.Ledger[len(before.Ledger):] {
		if err := s.appendLedger(ctx, tx, v); err != nil {
			return err
		}
	}
	return nil
}

func (s *PGStore) appendLedger(ctx context.Context, tx pgx.Tx, v Ledger) error {
	// PostgreSQL stores timestamps to microsecond precision. Keep the exact audit timestamp.
	_, err := tx.Exec(ctx, `INSERT INTO core_ledger_entries
		(namespace,tenant_id,run_id,kind,amount,amount_minor,occurred_at,submicro_ns,details)
		VALUES ($1,$2,$3,$4,$5,NULLIF($6::bigint,0),$7,$8,'{}'::jsonb)`,
		s.namespace, v.Tenant, v.RunID, v.Type, v.Amount, v.Minor, v.At.Truncate(time.Microsecond), int16(v.At.Nanosecond()%1000))
	return err
}

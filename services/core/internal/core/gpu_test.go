package core

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const gpuTestOrigin = "https://192.0.2.10:18443"
const gpuWorkerTestToken = "gpu-test-fixture-only-32-characters-000"

type gpuFixture struct {
	*fixture
	api                     *API
	operator, other, worker map[string]string
}

func setupGPU(t *testing.T, verify func(context.Context, gpuJob, gpuReceiptInput) bool) *gpuFixture {
	t.Helper()
	path, _ := testPrivateAccounts(t)
	accounts, err := readAccounts(path)
	if err != nil {
		t.Fatal(err)
	}
	f := setup(t, nil)
	if err := accounts.grantInitialPoints(context.Background(), f.store, f.at); err != nil {
		t.Fatal(err)
	}
	api := &API{Engine: f.engine, PrivateAccounts: accounts, PublicBearer: true, Origin: gpuTestOrigin, GPU: &gpuConfig{operator: "operator-a", credentialTag: digest("gpu-worker\x00" + gpuWorkerTestToken), dispatchApproved: true, verifyReceipt: verify}}
	f.h = api.Handler()
	login := func(user string) map[string]string {
		w := req(f.h, "POST", "/api/session", nil, `{"username":"`+user+`","password":"test-private-password"}`, map[string]string{"Origin": gpuTestOrigin})
		expect(t, w, 200)
		token := unpack[struct {
			Token string `json:"session_token"`
		}](t, w).Token
		return map[string]string{"Origin": gpuTestOrigin, "Authorization": "Bearer " + token}
	}
	return &gpuFixture{f, api, login("operator-a"), login("operator-b"), map[string]string{"Origin": gpuTestOrigin, "Authorization": "Bearer " + gpuWorkerTestToken}}
}
func (f *gpuFixture) reserve(t *testing.T, key string) gpuView {
	t.Helper()
	h := map[string]string{"Origin": gpuTestOrigin, "Authorization": f.operator["Authorization"], "Idempotency-Key": key}
	w := req(f.h, "POST", "/api/gpu/jobs", nil, `{"confirm":true}`, h)
	expect(t, w, 201)
	return unpack[gpuView](t, w)
}
func (f *gpuFixture) claim(t *testing.T) gpuView {
	t.Helper()
	w := req(f.h, "POST", "/api/gpu/worker/claim", nil, `{}`, f.worker)
	expect(t, w, 200)
	v := unpack[struct {
		Job   gpuView `json:"job"`
		Lease string  `json:"lease_token"`
	}](t, w)
	if v.Job.Status != gpuClaimed || v.Job.LeaseExpires == nil || v.Lease == "" {
		t.Fatal("bad claim")
	}
	f.worker["GPU-Lease"] = v.Lease
	return v.Job
}
func gpuTestJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
func (f *gpuFixture) begin(t *testing.T, id string) string {
	t.Helper()
	path := "/api/gpu/worker/jobs/" + id + "/begin"
	body := gpuTestJSON(t, gpuBeginInput{"modal", gpuWorkloadSHA, 150, 30})
	w := req(f.h, "POST", path, nil, body, f.worker)
	expect(t, w, 200)
	v := unpack[struct {
		Job      gpuView `json:"job"`
		Dispatch string  `json:"dispatch_id"`
	}](t, w)
	if v.Dispatch == "" || v.Job.Status != gpuDispatched || !v.Job.DispatchDeadline.Equal(f.at.Add(5*time.Second)) || !v.Job.StartupDeadline.Equal(f.at.Add(gpuStartupLimit)) || !v.Job.BillingDeadline.Equal(f.at.Add(gpuBillingLimit)) {
		t.Fatalf("invalid dispatch shape %+v", v)
	}
	expect(t, req(f.h, "POST", path, nil, body, f.worker), 409)
	return v.Dispatch
}
func (f *gpuFixture) receipt(t *testing.T, id string, v gpuReceiptInput) *httptest.ResponseRecorder {
	t.Helper()
	return req(f.h, "POST", "/api/gpu/worker/jobs/"+id+"/receipt", nil, gpuTestJSON(t, v), f.worker)
}

func TestGPUReservationIsOperatorOnlyIdempotentAndNoSpend(t *testing.T) {
	f := setupGPU(t, nil)
	w := req(f.h, "GET", "/api/runtime", nil, "", f.operator)
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"gpu_job_available":true`) {
		t.Fatal("operator capability missing")
	}
	expect(t, req(f.h, "GET", "/api/gpu/jobs", nil, "", nil), 401)
	expect(t, req(f.h, "GET", "/api/gpu/jobs", nil, "", f.other), 404)
	expect(t, req(f.h, "POST", "/api/gpu/jobs", nil, `{"confirm":true,"code":"not accepted"}`, f.operator), 400)
	headers := map[string]string{"Origin": gpuTestOrigin, "Authorization": f.operator["Authorization"], "Idempotency-Key": "same"}
	var wg sync.WaitGroup
	answers := make(chan *httptest.ResponseRecorder, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			answers <- req(f.h, "POST", "/api/gpu/jobs", nil, `{"confirm":true}`, headers)
		}()
	}
	wg.Wait()
	close(answers)
	created, id := 0, ""
	for v := range answers {
		if v.Code == 201 {
			created++
		} else {
			expect(t, v, 200)
		}
		j := unpack[gpuView](t, v)
		if id != "" && id != j.ID {
			t.Fatal("different reservations")
		}
		id = j.ID
	}
	if created != 1 {
		t.Fatalf("expected one reservation, got %d", created)
	}
	expect(t, req(f.h, "POST", "/api/gpu/worker/claim", nil, `{}`, f.operator), 401)
	expect(t, req(f.h, "POST", "/api/gpu/worker/claim", nil, `{}`, f.worker), 503)
	expect(t, req(f.h, "GET", "/api/gpu/jobs/"+id, nil, "", f.other), 404)
	expect(t, req(f.h, "POST", "/api/gpu/jobs/"+id+"/stop", nil, `{}`, f.other), 404)
	w = req(f.h, "POST", "/api/gpu/jobs/"+id+"/stop", nil, `{}`, f.operator)
	expect(t, w, 200)
	first := unpack[gpuView](t, w)
	f.at = f.at.Add(time.Second)
	w = req(f.h, "POST", "/api/gpu/jobs/"+id+"/stop", nil, `{}`, f.operator)
	if v := unpack[gpuView](t, w); v.Status != gpuCanceled || !v.StopAt.Equal(*first.StopAt) {
		t.Fatal("stop changed first accepted stop")
	}
	headers["Idempotency-Key"] = "new"
	expect(t, req(f.h, "POST", "/api/gpu/jobs", nil, `{"confirm":true}`, headers), 409)
	if err := f.store.Read(context.Background(), func(s *State) error {
		if total, available := s.balance("private-a"); total != 1234 || available != 1234 || len(s.Ledger) != 1 {
			t.Fatal("GPU reservation mutated the merchant ledger")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestGPUClaimDispatchReceiptAndRestart(t *testing.T) {
	verified := false
	f := setupGPU(t, func(context.Context, gpuJob, gpuReceiptInput) bool { return verified })
	j := f.reserve(t, "trial")
	w := req(f.h, "POST", "/api/gpu/worker/claim", nil, `{}`, map[string]string{"Authorization": f.worker["Authorization"]})
	expect(t, w, 401)
	f.claim(t)
	expect(t, req(f.h, "POST", "/api/gpu/worker/claim", nil, `{}`, f.worker), 204)
	jobPath := "/api/gpu/worker/jobs/" + j.ID
	expect(t, req(f.h, "GET", jobPath, nil, "", map[string]string{"Authorization": f.worker["Authorization"], "X-Aether-GPU-Lease": f.worker["GPU-Lease"]}), 401)
	expect(t, req(f.h, "POST", jobPath+"/begin", nil, gpuTestJSON(t, gpuBeginInput{"modal", gpuWorkloadSHA, 2001, 30}), f.worker), 400)
	dispatch := f.begin(t, j.ID)
	started := f.at.Add(time.Second)
	f.at = f.at.Add(52 * time.Second)
	released := f.at.Add(-time.Second)
	cost := int64(12)
	in := gpuReceiptInput{DispatchID: dispatch, Outcome: "completed", ResourceID: "fixture-resource", ReleaseReceiptID: "fixture-receipt", BillableStartedAt: started, ExecutionStartedAt: started.Add(20 * time.Second), ExecutionFinishedAt: started.Add(22 * time.Second), ReleasedAt: released, ActualFen: &cost, Device: "Synthetic test fixture only", Matrix: [][]int{{19, 22}, {43, 50}}}
	w = f.receipt(t, j.ID, in)
	expect(t, w, 200)
	if v := unpack[gpuView](t, w); v.Status != gpuReconciling || v.ReleaseVerified || v.Result != nil || v.ActualFen != nil {
		t.Fatal("worker assertions were not distinguished from supplier proof")
	}
	reopened, err := OpenFileStore(f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	f.engine.Store = reopened
	expect(t, req(f.h, "POST", "/api/gpu/worker/claim", nil, `{}`, f.worker), 204)
	verified = true // explicit deterministic fixture verifier, no provider contact
	w = f.receipt(t, j.ID, in)
	expect(t, w, 200)
	v := unpack[gpuView](t, w)
	if v.Status != gpuSucceeded || !v.ReleaseVerified || v.Result == nil || v.Result.Matrix != gpuExpectedMatrix || v.ActualFen == nil || *v.ActualFen != cost {
		t.Fatalf("bad fixture settlement %+v", v)
	}
	if strings.Contains(w.Body.String(), in.ResourceID) || strings.Contains(w.Body.String(), in.ReleaseReceiptID) || strings.Contains(w.Body.String(), dispatch) {
		t.Fatal("private references leaked")
	}
	expect(t, f.receipt(t, j.ID, in), 200)
	in.Device = "conflicting report"
	expect(t, f.receipt(t, j.ID, in), 409)
}

func TestGPUDeadlineCannotBeClearedByLateNoDispatch(t *testing.T) {
	f := setupGPU(t, func(context.Context, gpuJob, gpuReceiptInput) bool { return false })
	j := f.reserve(t, "deadline")
	f.claim(t)
	start := f.at
	f.at = f.at.Add(gpuClaimTTL - gpuBillingLimit + time.Second)
	path := "/api/gpu/worker/jobs/" + j.ID + "/begin"
	expect(t, req(f.h, "POST", path, nil, gpuTestJSON(t, gpuBeginInput{"modal", gpuWorkloadSHA, 150, 30}), f.worker), 409)
	f.at = start.Add(gpuClaimTTL - gpuBillingLimit)
	dispatch := f.begin(t, j.ID)
	f.at = f.at.Add(gpuBillingLimit)
	expect(t, f.receipt(t, j.ID, gpuReceiptInput{DispatchID: dispatch, Outcome: "not_dispatched"}), 409)
	if err := f.store.Read(context.Background(), func(s *State) error {
		if s.GPUJob.Status != gpuReconciling {
			t.Fatal("deadline state was not persisted")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w := req(f.h, "POST", "/api/gpu/jobs/"+j.ID+"/stop", nil, `{}`, f.operator)
	expect(t, w, 200)
	v := unpack[gpuView](t, w)
	if v.Status != gpuReconciling || v.StopAt == nil || v.ReleaseVerified {
		t.Fatal("late cancellation implied release")
	}
	expect(t, req(f.h, "POST", "/api/gpu/worker/claim", nil, `{}`, f.worker), 204)
}

func TestGPUVerifiedTeardownDoesNotPassOverrunOrMissingCost(t *testing.T) {
	base := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		code time.Duration
		cost *int64
	}{
		{"long execution", 31 * time.Second, new(int64)},
		{"missing cost", 4 * time.Second, nil},
		{"over quote", 4 * time.Second, func() *int64 { n := int64(2001); return &n }()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := gpuJob{Status: gpuDispatched, DispatchAt: base, StartupDeadline: base.Add(gpuStartupLimit), BillingDeadline: base.Add(gpuBillingLimit), QuoteFen: 2000}
			in := gpuReceiptInput{Outcome: "completed", ResourceID: "synthetic-a", ReleaseReceiptID: "synthetic-release", BillableStartedAt: base.Add(time.Second), ExecutionStartedAt: base.Add(5 * time.Second), ExecutionFinishedAt: base.Add(5*time.Second + tc.code), ReleasedAt: base.Add(60 * time.Second), ActualFen: tc.cost, Device: "Synthetic only", Matrix: [][]int{{19, 22}, {43, 50}}}
			if err := applyGPUReceipt(&j, in, "only-fixture", base.Add(70*time.Second), true); err != nil {
				t.Fatal(err)
			}
			if v := j.public(); v.Status != gpuReconciling || !v.ReleaseVerified || v.Result != nil {
				t.Fatalf("GPU case falsely passed or hid verified release %+v", v)
			}
		})
	}
}

func TestGPUProductionApprovalFailsClosed(t *testing.T) {
	t.Setenv("CORE_GPU_OPERATOR_USERNAME", "")
	t.Setenv("CORE_GPU_WORKER_TOKEN_FILE", "")
	t.Setenv("CORE_GPU_DISPATCH_APPROVED", "1")
	if g, err := loadGPUConfig(nil); g != nil || err == nil || !strings.Contains(err.Error(), "independently verified") {
		t.Fatal("production dispatch enabled without verified supplier")
	}
}

func TestPostgresGPUReservationPersistsAndCannotReset(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dsn := pgTestDSN(t, ctx)
	store, err := OpenPGStoreMode(ctx, dsn, modePrivate)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	if err := store.Update(ctx, func(s *State) error {
		s.GPUJob = &gpuJob{ID: "gpu_fixture", Tenant: "tenant", Operator: "operator", Status: gpuReconciling, ReservationKey: "key", CreatedAt: at, UpdatedAt: at, DispatchID: "gpu_fixture_dispatch"}
		return nil
	}); err != nil {
		store.Close()
		t.Fatal(err)
	}
	store.Close()
	store, err = OpenPGStoreMode(ctx, dsn, modePrivate)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Read(ctx, func(s *State) error {
		if s.GPUJob == nil || s.GPUJob.ID != "gpu_fixture" || s.GPUJob.Status != gpuReconciling || s.GPUJob.DispatchID != "gpu_fixture_dispatch" || !s.GPUJob.CreatedAt.Equal(at) {
			t.Fatal("GPU durable state was lost")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Update(ctx, func(s *State) error { s.GPUJob = nil; return nil }); err == nil {
		t.Fatal("GPU reservation was reset")
	}
}

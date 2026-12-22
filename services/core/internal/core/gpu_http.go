package core

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"
)

func (a *API) gpuOperator(c *gin.Context) bool {
	return a.GPU != nil && a.PrivateAccounts != nil && a.GPU.operator == c.GetString(usernameKey)
}
func (a *API) ownedGPU(c *gin.Context, j *gpuJob) bool {
	return j != nil && j.Tenant == tenantOf(c) && j.Operator == c.GetString(usernameKey)
}
func (a *API) requireGPUOperator(c *gin.Context) {
	if !a.gpuOperator(c) {
		respondError(c, missing())
		return
	}
	c.Next()
}

func (a *API) gpuList(c *gin.Context) {
	out := []gpuView{}
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		if a.ownedGPU(c, s.GPUJob) {
			copy := *s.GPUJob
			copy.expire(a.Engine.now())
			out = append(out, copy.public())
		}
		return nil
	})
	jsonOutput(c, 200, gin.H{"items": out}, err)
}
func (a *API) gpuGet(c *gin.Context) {
	var out gpuView
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		j := s.GPUJob
		if !a.ownedGPU(c, j) || j.ID != c.Param("id") {
			return missing()
		}
		copy := *j
		copy.expire(a.Engine.now())
		out = copy.public()
		return nil
	})
	jsonOutput(c, 200, out, err)
}
func (a *API) gpuReserve(c *gin.Context) {
	var in struct {
		Confirm bool `json:"confirm"`
	}
	if !readJSON(c, &in, 512) {
		return
	}
	key := c.GetHeader("Idempotency-Key")
	if !in.Confirm || len(key) < 1 || len(key) > 128 || strings.TrimSpace(key) != key || !validText(key, 128) || strings.ContainsFunc(key, unicode.IsControl) || len(c.Request.Header.Values("Idempotency-Key")) != 1 {
		respondError(c, problem(400, "gpu_confirmation_required", "Explicit confirmation and one Idempotency-Key are required"))
		return
	}
	key = digest("gpu-reservation\x00" + key)
	id, err := newID("gpu_")
	if err != nil {
		respondError(c, err)
		return
	}
	status := 201
	var out gpuView
	err = a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		at := a.Engine.now()
		if s.GPUJob != nil {
			j := s.GPUJob
			if !a.ownedGPU(c, j) || j.ReservationKey != key {
				return problem(409, "gpu_slot_used", "The single verification reservation is already used")
			}
			j.expire(at)
			status, out = 200, j.public()
			return nil
		}
		j := &gpuJob{ID: id, Tenant: tenantOf(c), Operator: c.GetString(usernameKey), Status: gpuReserved, ReservationKey: key, CreatedAt: at, UpdatedAt: at, ReservationExpires: at.Add(gpuReservationTTL)}
		s.GPUJob, out = j, j.public()
		return nil
	})
	jsonOutput(c, status, out, err)
}
func (a *API) gpuStop(c *gin.Context) {
	var out gpuView
	err := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		j := s.GPUJob
		if !a.ownedGPU(c, j) || j.ID != c.Param("id") {
			return missing()
		}
		at := a.Engine.now()
		j.expire(at)
		switch j.Status {
		case gpuReserved, gpuClaimed:
			j.StopAt, j.UpdatedAt, j.Status = at, at, gpuCanceled
		case gpuDispatched:
			j.StopAt, j.UpdatedAt, j.Status = at, at, gpuStopping
		case gpuReconciling:
			if j.StopAt.IsZero() && j.ReleasedAt.IsZero() {
				j.StopAt, j.UpdatedAt = at, at
			}
		}
		out = j.public()
		return nil
	})
	jsonOutput(c, 200, out, err)
}

// This group is for a separately provisioned, trusted operator worker, not a
// browser. Routes overlap no browser session or provider credential namespace.
func (a *API) mountGPUWorker(r *gin.Engine) {
	g := r.Group("/api/gpu/worker")
	g.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Header("X-Content-Type-Options", "nosniff")
		if a.GPU == nil {
			respondError(c, missing())
			return
		}
		auth := c.Request.Header.Values("Authorization")
		if len(auth) != 1 || !a.gpuWorkerOrigin(c.Request) || c.Request.Header.Get("Sec-Fetch-Site") != "" {
			respondError(c, problem(401, "worker_unauthenticated", "Worker credential required"))
			return
		}
		scheme, token, ok := strings.Cut(auth[0], " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || !gpuCredentialPattern.MatchString(token) || subtle.ConstantTimeCompare([]byte(a.GPU.credentialTag), []byte(digest("gpu-worker\x00"+token))) != 1 {
			respondError(c, problem(401, "worker_unauthenticated", "Worker credential required"))
			return
		}
		c.Next()
	})
	g.POST("/claim", a.gpuClaim)
	g.GET("/jobs/:id", a.gpuWorkerGet)
	g.POST("/jobs/:id/begin", a.gpuBegin)
	g.POST("/jobs/:id/receipt", a.gpuReceipt)
}

func (a *API) gpuWorkerOrigin(r *http.Request) bool {
	values := r.Header.Values("Origin")
	return (len(values) == 0 && !(a.PublicBearer && r.Method != http.MethodGet)) || (len(values) == 1 && values[0] == a.Origin)
}

func (a *API) gpuClaim(c *gin.Context) {
	var in struct{}
	if !readJSON(c, &in, 512) {
		return
	}
	if !a.GPU.dispatchAllowed() {
		respondError(c, problem(503, "gpu_dispatch_disabled", "GPU dispatch is not approved"))
		return
	}
	lease, err := newID("gpul_")
	if err != nil {
		respondError(c, err)
		return
	}
	var out *gpuView
	err = a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		j := s.GPUJob
		if j == nil || j.Operator != a.GPU.operator {
			return nil
		}
		at := a.Engine.now()
		j.expire(at)
		if j.Status != gpuReserved {
			return nil
		}
		j.Status, j.UpdatedAt = gpuClaimed, at
		j.LeaseTag = digest("gpu-lease\x00" + lease)
		j.LeaseExpires = minTime(at.Add(gpuClaimTTL), j.ReservationExpires)
		view := j.public()
		out = &view
		return nil
	})
	if err != nil {
		respondError(c, err)
		return
	}
	if out == nil {
		c.Status(http.StatusNoContent)
		return
	}
	c.JSON(200, gin.H{"job": out, "lease_token": lease})
}

func (a *API) gpuWorkerJob(c *gin.Context, s *State) (*gpuJob, error) {
	j := s.GPUJob
	if j == nil || j.ID != c.Param("id") {
		return nil, missing()
	}
	header := c.Request.Header.Values("GPU-Lease")
	if len(header) != 1 || !j.ownsLease(header[0]) {
		return nil, problem(401, "gpu_lease_required", "Matching GPU lease required")
	}
	return j, nil
}
func (a *API) gpuWorkerGet(c *gin.Context) {
	var out gpuView
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		j, err := a.gpuWorkerJob(c, s)
		if err != nil {
			return err
		}
		copy := *j
		copy.expire(a.Engine.now())
		out = copy.public()
		return nil
	})
	jsonOutput(c, 200, out, err)
}

type gpuBeginInput struct {
	Provider                string `json:"provider"`
	WorkloadSHA             string `json:"workload_sha256"`
	QuoteFen                int64  `json:"quoted_total_fen"`
	ExecutionTimeoutSeconds int64  `json:"execution_timeout_seconds"`
}

func (a *API) gpuBegin(c *gin.Context) {
	var in gpuBeginInput
	if !readJSON(c, &in, 2048) {
		return
	}
	if !a.GPU.dispatchAllowed() {
		respondError(c, problem(503, "gpu_dispatch_disabled", "GPU dispatch is not approved"))
		return
	}
	if in.Provider != "modal" || in.WorkloadSHA != gpuWorkloadSHA || in.QuoteFen < 1 || in.QuoteFen > gpuBudgetFen || in.ExecutionTimeoutSeconds != int64(gpuExecutionLimit/time.Second) {
		respondError(c, problem(400, "gpu_preflight_invalid", "The fixed workload and approved all-in budget and duration are required"))
		return
	}
	dispatch, err := newID("gpud_")
	if err != nil {
		respondError(c, err)
		return
	}
	var out gpuView
	err = a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		j, err := a.gpuWorkerJob(c, s)
		if err != nil {
			return err
		}
		at := a.Engine.now()
		if j.Status != gpuClaimed || j.Operator != a.GPU.operator || j.DispatchID != "" || j.LeaseExpires.Before(at.Add(gpuBillingLimit)) {
			return problem(409, "gpu_dispatch_denied", "A current unused claim is required; do not allocate")
		}
		j.Status, j.DispatchID, j.DispatchAt, j.UpdatedAt, j.QuoteFen = gpuDispatched, dispatch, at, at, in.QuoteFen
		j.DispatchDeadline, j.StartupDeadline, j.BillingDeadline = at.Add(gpuDispatchTTL), at.Add(gpuStartupLimit), at.Add(gpuBillingLimit)
		out = j.public()
		return nil
	})
	jsonOutput(c, 200, gin.H{"job": out, "dispatch_id": dispatch}, err)
}

type gpuReceiptInput struct {
	DispatchID          string    `json:"dispatch_id"`
	Outcome             string    `json:"outcome"`
	ResourceID          string    `json:"resource_id,omitempty"`
	ReleaseReceiptID    string    `json:"release_receipt_id,omitempty"`
	BillableStartedAt   time.Time `json:"billable_started_at,omitempty"`
	ExecutionStartedAt  time.Time `json:"execution_started_at,omitempty"`
	ExecutionFinishedAt time.Time `json:"execution_finished_at,omitempty"`
	ReleasedAt          time.Time `json:"released_at,omitempty"`
	ActualFen           *int64    `json:"actual_total_fen,omitempty"`
	Device              string    `json:"device,omitempty"`
	Matrix              [][]int   `json:"matrix,omitempty"`
}

func (a *API) gpuReceipt(c *gin.Context) {
	var in gpuReceiptInput
	if !readJSON(c, &in, 6000) {
		return
	}
	if in.Outcome != "completed" && in.Outcome != "stopped" && in.Outcome != "uncertain" && in.Outcome != "not_dispatched" {
		respondError(c, problem(400, "gpu_receipt_invalid", "Unknown GPU outcome"))
		return
	}
	if (in.ResourceID != "" && !gpuReferencePattern.MatchString(in.ResourceID)) || (in.ReleaseReceiptID != "" && !gpuReferencePattern.MatchString(in.ReleaseReceiptID)) {
		respondError(c, problem(400, "gpu_receipt_invalid", "Invalid resource receipt reference"))
		return
	}
	canonical, _ := json.Marshal(in)
	fp := digest(string(canonical))
	var independentlyVerified bool
	if (in.Outcome == "completed" || in.Outcome == "stopped") && a.GPU.verifyReceipt != nil {
		var candidate *gpuJob
		if err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
			j, err := a.gpuWorkerJob(c, s)
			if err != nil {
				return err
			}
			if j.DispatchID == in.DispatchID && j.DispatchID != "" && j.ReceiptTag == "" && (j.Status == gpuDispatched || j.Status == gpuStopping || j.Status == gpuReconciling) {
				copy := *j
				candidate = &copy
			}
			return nil
		}); err != nil {
			respondError(c, err)
			return
		}
		// Verify with the independent supplier adapter, never within a database transaction.
		if candidate != nil {
			verifyCtx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
			independentlyVerified = a.GPU.verifyReceipt(verifyCtx, *candidate, in)
			cancel()
		}
	}
	var out gpuView
	var rejected error
	err := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		j, err := a.gpuWorkerJob(c, s)
		if err != nil {
			return err
		}
		if j.DispatchID == "" || j.DispatchID != in.DispatchID {
			return problem(409, "gpu_dispatch_mismatch", "Receipt does not match the single GPU dispatch")
		}
		if j.ReceiptTag != "" {
			if j.ReceiptTag != fp {
				return problem(409, "gpu_receipt_conflict", "A different result was already recorded")
			}
			out = j.public()
			return nil
		}
		if j.Status != gpuDispatched && j.Status != gpuStopping && j.Status != gpuReconciling {
			return problem(409, "gpu_receipt_conflict", "No open dispatched GPU job")
		}
		if j.ResourceID != "" && in.ResourceID != "" && j.ResourceID != in.ResourceID {
			return problem(409, "gpu_receipt_conflict", "Resource evidence conflicts with the known allocation")
		}
		at := a.Engine.now()
		j.expire(at)
		next := *j
		if err := applyGPUReceipt(&next, in, fp, at, independentlyVerified); err != nil {
			rejected = err
			return nil // keep the deadline transition; invalid receipt changes do not commit
		}
		*j = next
		out = j.public()
		return nil
	})
	if err == nil {
		err = rejected
	}
	jsonOutput(c, 200, out, err)
}

func applyGPUReceipt(j *gpuJob, in gpuReceiptInput, fp string, at time.Time, verified bool) error {
	bad := func(message string) error { return problem(400, "gpu_receipt_invalid", message) }
	j.UpdatedAt = at
	switch in.Outcome {
	case "not_dispatched":
		if j.Status == gpuReconciling {
			return problem(409, "gpu_receipt_conflict", "An uncertain dispatch cannot be cleared as never submitted")
		}
		if j.ResourceID != "" || in.ResourceID != "" || in.ReleaseReceiptID != "" || !in.BillableStartedAt.IsZero() || !in.ExecutionStartedAt.IsZero() || !in.ExecutionFinishedAt.IsZero() || !in.ReleasedAt.IsZero() || in.ActualFen != nil || in.Device != "" || len(in.Matrix) != 0 {
			return bad("No-allocation outcome cannot include allocation evidence")
		}
		j.Status, j.ReceiptTag, j.Error = gpuCanceled, fp, "Trusted worker did not allocate any GPU"
		return nil
	case "uncertain":
		if in.ReleaseReceiptID != "" || !in.BillableStartedAt.IsZero() || !in.ExecutionStartedAt.IsZero() || !in.ExecutionFinishedAt.IsZero() || !in.ReleasedAt.IsZero() || in.ActualFen != nil || in.Device != "" || len(in.Matrix) != 0 {
			return bad("Uncertain outcome cannot assert verified evidence")
		}
		if in.ResourceID != "" {
			j.ResourceID = in.ResourceID
		}
		if !j.ReleasedAt.IsZero() {
			return nil
		}
		j.Status, j.Error = gpuReconciling, "Provider outcome is uncertain; do not resubmit or allocate again"
		return nil
	}
	if in.ResourceID == "" || !gpuReferencePattern.MatchString(in.ReleaseReceiptID) || in.BillableStartedAt.IsZero() || in.ReleasedAt.IsZero() || in.BillableStartedAt.After(in.ReleasedAt) || in.ReleasedAt.After(at) || (in.ActualFen != nil && *in.ActualFen < 0) {
		return bad("Authoritative resource, billable start and release evidence are required")
	}
	if !j.ReleasedAt.IsZero() && (j.ReleaseReceiptID != in.ReleaseReceiptID || !j.ReleasedAt.Equal(in.ReleasedAt) || !j.BillableStartedAt.Equal(in.BillableStartedAt)) {
		return problem(409, "gpu_receipt_conflict", "Release evidence changed")
	}
	hasExecution := !in.ExecutionStartedAt.IsZero() || !in.ExecutionFinishedAt.IsZero()
	if (in.Outcome == "completed" || hasExecution) && (in.ExecutionStartedAt.IsZero() || in.ExecutionFinishedAt.IsZero() || !in.ExecutionStartedAt.Before(in.ExecutionFinishedAt) || in.ExecutionStartedAt.Before(in.BillableStartedAt) || in.ExecutionFinishedAt.After(in.ReleasedAt)) {
		return bad("Verified code execution timestamps are required within the supplier billing window")
	}
	if in.Outcome == "completed" {
		if !validText(in.Device, 128) || strings.ContainsFunc(in.Device, unicode.IsControl) || strings.TrimSpace(in.Device) == "" || len(in.Matrix) != 2 || len(in.Matrix[0]) != 2 || len(in.Matrix[1]) != 2 || in.Matrix[0][0] != 19 || in.Matrix[0][1] != 22 || in.Matrix[1][0] != 43 || in.Matrix[1][1] != 50 {
			return bad("GPU device and exact fixed matrix output are required")
		}
	} else if in.Device != "" || len(in.Matrix) != 0 {
		return bad("Stopped outcome cannot assert compute output")
	}
	if !verified {
		if j.WorkerReportTag != "" && j.WorkerReportTag != fp {
			return problem(409, "gpu_receipt_conflict", "Worker report changed without independent verification")
		}
		j.WorkerReport, j.WorkerReportTag = &in, fp
		j.ResourceID = in.ResourceID
		j.Status, j.Error = gpuReconciling, "Worker report retained; independent supplier verification is pending"
		return nil
	}
	j.SupplierAttested = true
	j.ExecutionStartedAt, j.ExecutionFinishedAt = in.ExecutionStartedAt, in.ExecutionFinishedAt
	j.ResourceID, j.ReleaseReceiptID, j.BillableStartedAt, j.ReleasedAt, j.ActualFen = in.ResourceID, in.ReleaseReceiptID, in.BillableStartedAt, in.ReleasedAt, in.ActualFen
	if in.ActualFen == nil {
		j.Status, j.Error = gpuReconciling, "Release is confirmed, but authoritative billed total is not known"
		return nil
	}
	j.ReceiptTag = fp
	if in.BillableStartedAt.Before(j.DispatchAt) || in.ReleasedAt.After(j.BillingDeadline) || (hasExecution && (in.ExecutionFinishedAt.Sub(in.ExecutionStartedAt) > gpuExecutionLimit || in.ExecutionStartedAt.After(j.StartupDeadline))) || *in.ActualFen > j.QuoteFen || *in.ActualFen > gpuBudgetFen {
		j.Status, j.Error = gpuReconciling, "Verified provider evidence exceeded the approved time or cost; do not rerun"
		return nil
	}
	j.Error = ""
	if in.Outcome == "completed" && j.StopAt.IsZero() {
		j.Status, j.Result = gpuSucceeded, &gpuResult{Source: "modal-gpu", Device: in.Device, Matrix: gpuExpectedMatrix}
	} else {
		j.Status = gpuStopped
	}
	return nil
}

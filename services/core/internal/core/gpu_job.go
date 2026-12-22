package core

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	gpuReserved             = "RESERVED"
	gpuClaimed              = "CLAIMED"
	gpuDispatched           = "DISPATCHED"
	gpuStopping             = "STOPPING"
	gpuCanceled             = "CANCELED"
	gpuExpired              = "EXPIRED"
	gpuSucceeded            = "SUCCEEDED"
	gpuStopped              = "STOPPED"
	gpuReconciling          = "RECONCILING"
	gpuReservationTTL       = 15 * time.Minute
	gpuClaimTTL             = 3 * time.Minute
	gpuDispatchTTL          = 5 * time.Second
	gpuStartupLimit         = 45 * time.Second
	gpuExecutionLimit       = 30 * time.Second
	gpuBillingLimit         = 90 * time.Second // protective lease, not the CUDA execution limit
	gpuBudgetFen      int64 = 2000
	gpuWorkloadSHA          = "6305ded33c7133661994db9b1d22d808a02eaab1b340420e69df5efb0dc65074"
)

var gpuCredentialPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{32,128}$`)
var gpuReferencePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
var gpuExpectedMatrix = [2][2]int{{19, 22}, {43, 50}}

type gpuConfig struct {
	operator, credentialTag string
	dispatchApproved        bool
	// Only an independently authenticated supplier verifier may promote a
	// worker report. Production currently does not have such an adapter.
	verifyReceipt func(context.Context, gpuJob, gpuReceiptInput) bool
}

func (g *gpuConfig) dispatchAllowed() bool {
	return g != nil && g.dispatchApproved && g.verifyReceipt != nil
}

func loadGPUConfig(accounts *accountSet) (*gpuConfig, error) {
	operator, path, approval := os.Getenv("CORE_GPU_OPERATOR_USERNAME"), os.Getenv("CORE_GPU_WORKER_TOKEN_FILE"), os.Getenv("CORE_GPU_DISPATCH_APPROVED")
	if operator == "" && path == "" && (approval == "" || approval == "0") {
		return nil, nil
	}
	if approval != "" && approval != "0" && approval != "1" {
		return nil, errors.New("CORE_GPU_DISPATCH_APPROVED must be 0 or 1")
	}
	if approval == "1" {
		return nil, errors.New("GPU dispatch requires an independently verified supplier evidence adapter and hard billing limit; no production adapter is enabled")
	}
	if accounts == nil || !filepath.IsAbs(path) {
		return nil, errors.New("GPU verification requires a configured private operator and absolute worker credential path")
	}
	if _, ok := accounts.users[operator]; !ok {
		return nil, errors.New("CORE_GPU_OPERATOR_USERNAME must be a verified private account")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 160 {
		return nil, errors.New("GPU worker credential is unavailable")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("GPU worker credential is unavailable")
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, 161))
	key := strings.TrimSpace(string(raw))
	if err != nil || len(raw) > 160 || !gpuCredentialPattern.MatchString(key) || strings.HasPrefix(key, "ab_") {
		return nil, errors.New("GPU worker credential is invalid or conflicts with the browser bearer namespace")
	}
	return &gpuConfig{operator: operator, credentialTag: digest("gpu-worker\x00" + key), dispatchApproved: false}, nil
}

type gpuJob struct {
	ID                  string           `json:"id"`
	Tenant              string           `json:"tenant"`
	Operator            string           `json:"operator"`
	Status              string           `json:"status"`
	ReservationKey      string           `json:"reservation_key"`
	CreatedAt           time.Time        `json:"created_at"`
	UpdatedAt           time.Time        `json:"updated_at"`
	ReservationExpires  time.Time        `json:"reservation_expires"`
	LeaseTag            string           `json:"lease_tag,omitempty"`
	LeaseExpires        time.Time        `json:"lease_expires"`
	DispatchID          string           `json:"dispatch_id,omitempty"`
	DispatchAt          time.Time        `json:"dispatch_at"`
	DispatchDeadline    time.Time        `json:"dispatch_deadline"`
	StartupDeadline     time.Time        `json:"startup_deadline"`
	BillingDeadline     time.Time        `json:"billing_deadline"`
	QuoteFen            int64            `json:"quote_fen,omitempty"`
	StopAt              time.Time        `json:"stop_at"`
	ResourceID          string           `json:"resource_id,omitempty"`
	ReleaseReceiptID    string           `json:"release_receipt_id,omitempty"`
	BillableStartedAt   time.Time        `json:"billable_started_at"`
	ExecutionStartedAt  time.Time        `json:"execution_started_at"`
	ExecutionFinishedAt time.Time        `json:"execution_finished_at"`
	ReleasedAt          time.Time        `json:"released_at"`
	ActualFen           *int64           `json:"actual_fen,omitempty"`
	ReceiptTag          string           `json:"receipt_tag,omitempty"`
	WorkerReport        *gpuReceiptInput `json:"worker_report,omitempty"`
	WorkerReportTag     string           `json:"worker_report_tag,omitempty"`
	SupplierAttested    bool             `json:"supplier_attested,omitempty"`
	Error               string           `json:"error,omitempty"`
	Result              *gpuResult       `json:"result,omitempty"`
}

type gpuResult struct {
	Source string    `json:"source"`
	Device string    `json:"device"`
	Matrix [2][2]int `json:"matrix"`
}

type gpuView struct {
	ID                  string     `json:"id"`
	Status              string     `json:"status"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
	ReservationExpires  time.Time  `json:"reservation_expires_at"`
	LeaseExpires        *time.Time `json:"lease_expires_at,omitempty"`
	DispatchDeadline    *time.Time `json:"dispatch_deadline,omitempty"`
	StartupDeadline     *time.Time `json:"startup_deadline,omitempty"`
	BillingDeadline     *time.Time `json:"billing_deadline,omitempty"`
	StopAt              *time.Time `json:"stop_requested_at,omitempty"`
	ReleasedAt          *time.Time `json:"released_at,omitempty"`
	BillableStartedAt   *time.Time `json:"billable_started_at,omitempty"`
	ExecutionStartedAt  *time.Time `json:"execution_started_at,omitempty"`
	ExecutionFinishedAt *time.Time `json:"execution_finished_at,omitempty"`
	ActualFen           *int64     `json:"actual_total_fen,omitempty"`
	ReleaseVerified     bool       `json:"release_verified"`
	Result              *gpuResult `json:"result,omitempty"`
	Error               string     `json:"error,omitempty"`
}

func (j *gpuJob) public() gpuView {
	v := gpuView{ID: j.ID, Status: j.Status, CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt, ReservationExpires: j.ReservationExpires, LeaseExpires: timePointer(j.LeaseExpires), DispatchDeadline: timePointer(j.DispatchDeadline), StartupDeadline: timePointer(j.StartupDeadline), BillingDeadline: timePointer(j.BillingDeadline), StopAt: timePointer(j.StopAt), Error: j.Error}
	if j.SupplierAttested && !j.ReleasedAt.IsZero() {
		v.ReleasedAt, v.BillableStartedAt, v.ActualFen, v.ReleaseVerified, v.Result = timePointer(j.ReleasedAt), timePointer(j.BillableStartedAt), j.ActualFen, true, j.Result
		v.ExecutionStartedAt, v.ExecutionFinishedAt = timePointer(j.ExecutionStartedAt), timePointer(j.ExecutionFinishedAt)
	}
	return v
}

func (j *gpuJob) ownsLease(raw string) bool {
	return j.LeaseTag != "" && len(raw) == 53 && strings.HasPrefix(raw, "gpul_") && subtle.ConstantTimeCompare([]byte(j.LeaseTag), []byte(digest("gpu-lease\x00"+raw))) == 1
}

func (j *gpuJob) deadlineDue(at time.Time) bool {
	if j == nil {
		return false
	}
	switch j.Status {
	case gpuReserved:
		return !at.Before(j.ReservationExpires)
	case gpuClaimed:
		return !at.Before(j.LeaseExpires)
	case gpuDispatched, gpuStopping:
		return !at.Before(j.BillingDeadline)
	default:
		return false
	}
}

func (j *gpuJob) expire(at time.Time) {
	if !j.deadlineDue(at) {
		return
	}
	j.UpdatedAt = at
	switch j.Status {
	case gpuReserved, gpuClaimed:
		j.Status, j.Error = gpuExpired, "Reservation expired before dispatch; no GPU allocation was authorized"
	case gpuDispatched, gpuStopping:
		j.Status, j.Error = gpuReconciling, "Authoritative release or billing evidence is missing; do not allocate again"
	}
}

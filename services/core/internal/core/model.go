package core

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"time"
)

const initialBalance int64 = 10000
const maxBudget int64 = 10000

const (
	pending     = "PENDING"
	preparing   = "PREPARING"
	running     = "RUNNING"
	stopping    = "STOPPING"
	stopped     = "STOPPED"
	succeeded   = "SUCCEEDED"
	failed      = "FAILED"
	reconciling = "RECONCILING"
)

type App struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Version     string   `json:"version"`
	Permissions []string `json:"permissions"`
	Kind        string   `json:"kind"`
	Rate        int64    `json:"price_cents_per_minute"`
	Fee         int64    `json:"platform_fee_cents"`
	Source      string   `json:"-"`
	Category    string   `json:"category"`
}

const pointUnit = "points"

// Each catalog entry represents one built-in, immutable version. Retain the
// old entries in versionHistory when changing a current version.
var catalog = []App{
	{"digital-human", "LiveTalking 数字人直播", "数字人直播工作台，可本地预演、配置商品和话术；真实连线需启用媒体运行时。", "1.0.0", []string{"media"}, "live", 30, platformFee, "https://github.com/lipku/LiveTalking", "media"},
	{"copywriter", "商品文案助手", "用商品卖点生成可编辑的话术与营销文案。默认本地模板；配置后可显式选择指定模型服务。", "1.0.0", []string{"model"}, "copy", 0, platformFee, "", "content"},
	{"csv-insights", "CSV 数据洞察", "分析粘贴的 CSV，输出数据质量统计、缺失值和分组指标。", "1.0.0", []string{}, "offline", 0, platformFee, "", "analytics"},
	{"knowledge-digest", "知识检索摘要", "在粘贴的资料中提取与问题相关的片段，附原文行号。", "1.0.0", []string{}, "offline", 0, platformFee, "", "knowledge"},
}

var versionHistory = []App{}

func versionsOf(id string) []App {
	out := []App{}
	if a, ok := appByID(id); ok {
		out = append(out, a)
	}
	for _, a := range versionHistory {
		if a.ID == id {
			out = append(out, a)
		}
	}
	return out
}

func versionOf(id, version string) (App, bool) {
	for _, a := range versionsOf(id) {
		if a.Version == version {
			return a, true
		}
	}
	return App{}, false
}

func freeCPUApp(id string) bool {
	switch id {
	case "copywriter", "csv-insights", "knowledge-digest":
		return true
	}
	return false
}

func (a App) minimumBudget(mode string) int64 {
	if mode == "live" {
		return a.Fee + recoveryReserve(a.Rate) + 1
	}
	if isExternalModelMode(mode) {
		return modelBudgetMinimum
	}
	if mode == "copy" && freeCPUApp(a.ID) {
		return 0
	}
	return a.Fee + 1
}

type appView struct {
	App
	FeePoints     int64  `json:"platform_fee_points"`
	RatePoints    int64  `json:"price_points_per_minute"`
	MinimumBudget int64  `json:"minimum_budget_points"`
	Unit          string `json:"unit"`
	CopyFeePoints *int64 `json:"copy_fee_points,omitempty"`
	Execution     string `json:"execution,omitempty"`
	Capability    string `json:"capability,omitempty"`
}

func (a App) public() appView {
	if a.ID == ownedLiveTalkingApp {
		return appView{App: a, Unit: pointUnit, Execution: "user_node", Capability: ownedLiveTalkingCapability}
	}
	v := appView{App: a, FeePoints: a.Fee, RatePoints: a.Rate, MinimumBudget: a.minimumBudget(a.Kind), Unit: pointUnit}
	if a.Kind != "live" {
		copyFee := a.minimumBudget("copy")
		v.CopyFeePoints = &copyFee
		v.MinimumBudget = copyFee
		if freeCPUApp(a.ID) {
			v.Fee, v.FeePoints = 0, 0
		}
	}
	return v
}

var ownedLiveTalkingCatalog = App{ID: ownedLiveTalkingApp, Name: "LiveTalking 数字人", Description: "在你自己的 NVIDIA 设备上启动实时数字人，使用原创 CUDA 形象和离线中文语音，不扣积分。", Version: "1.0.0", Permissions: []string{"media"}, Kind: "live", Category: "media"}

func storeAppByID(id string) (App, bool) {
	if id == ownedLiveTalkingApp {
		return ownedLiveTalkingCatalog, true
	}
	return appByID(id) // historical details for existing instances and deep links
}

func publicCatalog() []appView {
	out := []appView{ownedLiveTalkingCatalog.public()}
	for _, app := range catalog {
		if app.ID != "digital-human" {
			out = append(out, app.public())
		}
	}
	return out
}

func appByID(id string) (App, bool) {
	for _, a := range catalog {
		if a.ID == id {
			return a, true
		}
	}
	return App{}, false
}

type Config struct {
	Product string `json:"product"`
	Script  string `json:"script"`
}
type Instance struct {
	ID        string    `json:"id"`
	Tenant    string    `json:"tenant_id,omitempty"` // redacted on the public projection
	AppID     string    `json:"app_id"`
	Version   string    `json:"version"`
	Name      string    `json:"name"`
	Config    Config    `json:"config"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (i Instance) public() Instance { i.Tenant = ""; return i }

type Run struct {
	ID                       string                  `json:"id"`
	Tenant                   string                  `json:"tenant_id,omitempty"`
	InstanceID               string                  `json:"instance_id"`
	AppID                    string                  `json:"app_id"`
	Version                  string                  `json:"version"`
	Mode                     string                  `json:"mode"`
	Status                   string                  `json:"status"`
	Budget                   int64                   `json:"budget_cents"`
	Spent                    int64                   `json:"spent_cents"`
	Permissions              []string                `json:"permissions"`
	CreatedAt                time.Time               `json:"created_at"`
	UpdatedAt                time.Time               `json:"updated_at"`
	Error                    string                  `json:"error,omitempty"`
	Rate                     int64                   `json:"internal_rate,omitempty"`
	KeyHash                  string                  `json:"internal_key_hash,omitempty"`
	KeyExpires               time.Time               `json:"internal_key_expires"`
	GatewayExpires           time.Time               `json:"internal_gateway_expires"`
	MeteredAt                time.Time               `json:"internal_metered_at"`
	StopTarget               string                  `json:"internal_stop_target,omitempty"`
	Config                   Config                  `json:"internal_config"`
	Holds                    map[string]int64        `json:"internal_holds,omitempty"`
	Settled                  map[string]bool         `json:"internal_settled,omitempty"`
	Receipts                 map[string]UsageReceipt `json:"internal_usage_receipts,omitempty"`
	Fee                      int64                   `json:"internal_fee,omitempty"`
	StartedAt                time.Time               `json:"internal_started_at,omitempty"`
	StopAt                   time.Time               `json:"internal_stop_at,omitempty"`
	ReleaseAt                time.Time               `json:"internal_release_at,omitempty"`
	TimedSpent               int64                   `json:"internal_timed_spent,omitempty"`
	ReleaseVerified          bool                    `json:"internal_release_verified,omitempty"`
	StopDeadlineMissed       bool                    `json:"internal_stop_deadline_missed,omitempty"`
	Result                   *RunResult              `json:"result,omitempty"`
	ProviderModel            string                  `json:"internal_provider_model,omitempty"`
	ChatID                   string                  `json:"internal_chat_id,omitempty"`
	ProviderActor            string                  `json:"internal_provider_actor,omitempty"`
	PublicProviderRun        bool                    `json:"internal_public_provider,omitempty"`
	ProviderRequestID        string                  `json:"internal_provider_request_id,omitempty"`
	ProviderDispatchedAt     time.Time               `json:"internal_provider_dispatched_at,omitempty"`
	ProviderPromptTokens     int                     `json:"internal_provider_prompt_tokens,omitempty"`
	ProviderCompletionTokens int                     `json:"internal_provider_completion_tokens,omitempty"`
}

type RunResult struct {
	Text   string `json:"text"`
	Source string `json:"source"`
}

type UsageReceipt struct {
	Amount     int64
	OccurredAt time.Time
	ProviderID string
}

// Use a separate wire projection: zero-valued struct and time fields otherwise still serialize.
type runView struct {
	ID            string     `json:"id"`
	InstanceID    string     `json:"instance_id"`
	AppID         string     `json:"app_id"`
	Version       string     `json:"version"`
	Mode          string     `json:"mode"`
	Status        string     `json:"status"`
	Budget        int64      `json:"budget_cents"`
	Spent         int64      `json:"spent_cents"`
	Permissions   []string   `json:"permissions"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	Error         string     `json:"error,omitempty"`
	BudgetPoints  int64      `json:"budget_points"`
	SpentPoints   int64      `json:"spent_points"`
	Unit          string     `json:"unit"`
	StopAt        *time.Time `json:"stop_requested_at,omitempty"`
	ReleasedAt    *time.Time `json:"released_at,omitempty"`
	Result        *RunResult `json:"result,omitempty"`
	ProviderModel string     `json:"provider_model,omitempty"`
}

func timePointer(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func (r Run) public() runView {
	return runView{ID: r.ID, InstanceID: r.InstanceID, AppID: r.AppID, Version: r.Version, Mode: r.Mode, Status: r.Status, Budget: r.Budget, Spent: r.Spent, Permissions: r.Permissions, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Error: r.Error, BudgetPoints: r.Budget, SpentPoints: r.Spent, Unit: pointUnit, StopAt: timePointer(r.StopAt), ReleasedAt: timePointer(r.ReleaseAt), Result: r.Result, ProviderModel: r.ProviderModel}
}
func (r Run) active() bool { return r.Status == running }
func (r Run) terminal() bool {
	return r.Status == stopped || r.Status == failed || r.Status == succeeded
}
func (r Run) held() (total int64) {
	for _, n := range r.Holds {
		total += n
	}
	return
}

type Ledger struct {
	Tenant string    `json:"tenant_id,omitempty"`
	RunID  string    `json:"run_id"`
	Type   string    `json:"type"`
	Amount int64     `json:"amount_cents"`
	Minor  int64     `json:"amount_minor,omitempty"`
	At     time.Time `json:"at"`
}

type ledgerView struct {
	Ledger
	AmountPoints int64  `json:"amount_points"`
	Unit         string `json:"unit"`
}

func (v Ledger) public() ledgerView {
	v.Tenant = ""
	v.Minor = 0
	return ledgerView{v, v.Amount, pointUnit}
}

type Log struct {
	At      time.Time `json:"at"`
	Message string    `json:"message"`
}
type Job struct {
	RunID      string
	Due        time.Time
	LeaseUntil time.Time
	Lease      string
	Kind       string
	Attempts   int
}
type Idempotency struct{ RunID, Fingerprint string }
type Session struct {
	Tenant            string
	Expires           time.Time
	Username          string     `json:",omitempty"`
	CredentialTag     string     `json:",omitempty"`
	Transport         string     `json:",omitempty"`
	AbsoluteExpires   *time.Time `json:",omitempty"`
	CredentialVersion int64      `json:",omitempty"`
}

type State struct {
	ModelServices        map[string]ModelServiceRecord        `json:"model_services,omitempty"`
	ModelServiceDefaults map[string]ModelServiceDefaultRecord `json:"model_service_defaults,omitempty"`
	NodePairings         map[string]nodePairing               `json:"node_pairings,omitempty"`
	Nodes                map[string]nodeRecord                `json:"nodes,omitempty"`
	ChatPrimaryDevices   map[string]string                    `json:"chat_primary_devices,omitempty"`
	NodeTasks            map[string]nodeTask                  `json:"node_tasks,omitempty"`
	Registered           map[string]registeredAccount         `json:"registered_accounts,omitempty"`
	WalletCodes          map[string]walletCode                `json:"wallet_codes,omitempty"`
	Chats                map[string]chatConversation          `json:"chats,omitempty"`
	Sessions             map[string]Session                   `json:"sessions"`
	Instances            map[string]Instance                  `json:"instances"`
	Runs                 map[string]Run                       `json:"runs"`
	Idempotency          map[string]Idempotency               `json:"idempotency"`
	Ledger               []Ledger                             `json:"ledger"`
	Logs                 map[string][]Log                     `json:"logs"`
	Jobs                 map[string]Job                       `json:"jobs"`
	LiveTrial            *trialRun                            `json:"live_trial,omitempty"`
	GPUJob               *gpuJob                              `json:"gpu_job,omitempty"`
}

func NewState() *State {
	return &State{ModelServices: map[string]ModelServiceRecord{}, ModelServiceDefaults: map[string]ModelServiceDefaultRecord{}, NodePairings: map[string]nodePairing{}, Nodes: map[string]nodeRecord{}, ChatPrimaryDevices: map[string]string{}, NodeTasks: map[string]nodeTask{}, Registered: map[string]registeredAccount{}, WalletCodes: map[string]walletCode{}, Chats: map[string]chatConversation{}, Sessions: map[string]Session{}, Instances: map[string]Instance{}, Runs: map[string]Run{}, Idempotency: map[string]Idempotency{}, Ledger: []Ledger{}, Logs: map[string][]Log{}, Jobs: map[string]Job{}}
}

func (s *State) balance(tenant string) (total, available int64) {
	total, available = s.balanceMinor(tenant)
	return wholePoints(total), wholePoints(available)
}

const pointScale int64 = 100

func wholePoints(minor int64) int64 {
	points := minor / pointScale
	if minor%pointScale < 0 {
		points--
	}
	return points
}

func (l Ledger) amountMinor() int64 {
	if l.Minor != 0 {
		return l.Minor
	}
	return l.Amount * pointScale
}

func (s *State) balanceMinor(tenant string) (total, available int64) {
	// Keep fixture/file-mode compatibility for explicitly local demo identities.
	// Private identities use an auditable credit entry instead of synthetic funds.
	if tenant == "merchant-a" || tenant == "merchant-b" {
		total, available = initialBalance*pointScale, initialBalance*pointScale
	}
	for _, l := range s.Ledger {
		if l.Tenant != tenant {
			continue
		}
		amount := l.amountMinor()
		switch l.Type {
		case "credit":
			total += amount
			available += amount
		case "freeze":
			available -= amount
		case "charge":
			total -= amount
		case "release":
			available += amount
		}
	}
	return
}
func (s *State) log(id, message string, at time.Time) {
	logs := s.Logs[id]
	if len(logs) >= 200 {
		logs = logs[len(logs)-199:]
	}
	s.Logs[id] = append(logs, Log{at, message})
}
func (s *State) ledger(r Run, kind string, amount int64, at time.Time) {
	if amount != 0 {
		s.Ledger = append(s.Ledger, Ledger{Tenant: r.Tenant, RunID: r.ID, Type: kind, Amount: amount, At: at})
	}
}
func newID(prefix string) (string, error) {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b[:]), nil
}
func digest(s string) string { d := sha256.Sum256([]byte(s)); return hex.EncodeToString(d[:]) }

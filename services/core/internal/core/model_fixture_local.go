//go:build aetherhub_local_model_fixture

package core

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"aetherhub/core/internal/providernet"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

const (
	fixtureAddr     = "127.0.0.1:57680"
	fixtureOrigin   = "https://127.0.0.3:57643"
	fixtureSMTP     = "127.0.0.1:57625"
	fixtureAccount  = "local-model-fixture"
	fixtureMailbox  = "operator@example.test"
	fixturePassword = "aetherhub-offline-fixture-operator"
	fixtureKey      = "aetherhub-synthetic-model-fixture-v1"
	fixtureHeader   = "X-Aether-Local-Model-Fixture"
	fixtureLongLine = "Synthetic long reply. "
)

var fixtureDSN = regexp.MustCompile(`^postgres://aether_model_fixture:fixture_[0-9a-f]{32}@127\.0\.0\.1:57632/aetherhub_v2\?sslmode=disable$`)

func MainLocalModelFixture() {
	if err := runLocalModelFixture(); err != nil {
		log.Fatal(err)
	}
}

func runLocalModelFixture() error {
	instance := os.Getenv("AETHER_LOCAL_MODEL_FIXTURE_INSTANCE")
	if !nodeTaskLowerHex(instance, 32) {
		return errors.New("local model fixture requires an explicit 32-digit lowercase hex instance ID")
	}
	if err := checkLocalModelFixtureEnv(); err != nil {
		return err
	}
	cfg, err := loadCoreConfig("api")
	if err != nil {
		return err
	}
	operator := cfg.accounts.users[fixtureAccount]
	if len(cfg.accounts.users) != 1 || operator.Tenant != fixtureAccount || operator.InitialPoints != 0 ||
		bcrypt.CompareHashAndPassword([]byte(operator.PasswordHash), []byte(fixturePassword)) != nil {
		return errors.New("local model fixture requires the single synthetic operator")
	}
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	err = checkLocalModelFixtureDB(ctx, cfg.dsn, instance)
	stop()
	if err != nil {
		return err
	}

	// The standard loader runs with both real transports disabled. Only the
	// tagged entry point can mount these in-process methods.
	cfg.assistant, cfg.studio = nil, nil
	cfg.emailAuth.acceptMailbox = func(email string) bool { return strings.HasSuffix(email, "@example.test") }
	cfg.modelServices.acceptKey = func(key string) bool { return key == fixtureKey }
	cfg.modelServices.network = localModelFixture{}
	cfg.modelServices.inference = localModelFixture{}
	cfg.modelServices.platformBilling = true
	cfg.modelServices.fixtureGeminiModel = "gemini-fixture"
	cfg.modelServices.reviewTTL = time.Minute
	log.Printf("LOCAL MODEL SIMULATION instance=%s", instance)
	return serveCore("api", cfg, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set(fixtureHeader, instance)
			next.ServeHTTP(w, r)
		})
	})
}

func checkLocalModelFixtureEnv() error {
	required := map[string]string{
		"CORE_MODE": modePrivate, "CORE_AUTH_MODE": authModeEmailCookie,
		"CORE_ADDR": fixtureAddr, "PLATFORM_ORIGIN": fixtureOrigin,
		"CORE_EMAIL_DELIVERY": "local-smtp", "CORE_EMAIL_LOCAL_SMTP": fixtureSMTP,
		"CORE_EMAIL_OPERATOR_USERNAME": fixtureAccount, "CORE_EMAIL_OPERATOR_ADDRESS": fixtureMailbox,
		"CORE_WALLET_OWNER_USERNAME": fixtureAccount, "CORE_PUBLIC_REGISTRATION": "1",
		"CORE_NODE_ENABLED": "1", "CORE_NODE_GPU_ENABLED": "0", "CORE_INLINE_WORKER": "false",
		"CORE_NODE_OPERATOR_USERNAME": fixtureAccount,
		"CORE_MODEL_SERVICES_ENABLED": "1", "CORE_MODEL_SERVICES_TRANSPORT_ENABLED": "0", "CORE_MODEL_SERVICES_INFERENCE_ENABLED": "0",
		"CORE_MODEL_SERVICES_PLATFORM_OWNER_USERNAME": fixtureAccount,
		"CORE_MODEL_SERVICES_EGRESS_POLICY":           providernet.ApprovedPresetPolicyVersion,
		"CORE_MODEL_SERVICES_APPROVED_PRESETS":        "hops,openai,gemini",
		"CORE_MODEL_SERVICES_DENIED_CIDRS":            modelPublicIngressIP + "/32",
		"GIN_MODE":                                    "release",
	}
	for name, want := range required {
		if os.Getenv(name) != want {
			return fmt.Errorf("local model fixture requires a separate value for %s", name)
		}
	}
	for _, entry := range os.Environ() {
		name, value, _ := strings.Cut(entry, "=")
		name = strings.ToUpper(name)
		if value == "" {
			continue
		}
		switch name {
		case "CORE_ACCOUNTS_FILE", "CORE_MODEL_SERVICE_MASTER_KEY_FILE", "CORE_EMAIL_GATEWAY_TRUST_FILE", "CORE_EMAIL_CODE_KEY_FILE":
			continue
		case "ASSIST_URL", "STUDIO_URL", "RUNTIME_SECRET":
			return fmt.Errorf("local model fixture rejects %s", name)
		}
		if _, ok := required[name]; !ok && (strings.HasPrefix(name, "CORE_") || strings.HasPrefix(name, "PG") ||
			strings.HasPrefix(name, "HOPSAPI_") || strings.HasPrefix(name, "K1KN_")) {
			return fmt.Errorf("local model fixture rejects %s", name)
		}
	}
	if !fixtureDSN.MatchString(os.Getenv("DATABASE_URL")) {
		return errors.New("local model fixture requires the separate loopback database configuration")
	}
	return nil
}

func checkLocalModelFixtureDB(ctx context.Context, dsn, instance string) error {
	rejected := errors.New("local model fixture could not verify the isolated PostgreSQL instance")
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return rejected
	}
	defer conn.Close(ctx)
	var allowed bool
	err = conn.QueryRow(ctx, `SELECT COALESCE(current_setting('aetherhub.local_model_fixture', true), '') = $1
		AND current_database() = 'aetherhub_v2' AND current_user = 'aether_model_fixture'`, instance).Scan(&allowed)
	if err != nil || !allowed {
		return rejected
	}
	return nil
}

type localModelFixture struct{}

var fixtureModels = [...]string{"gpt-fixture", "gemini-fixture", "claude-fixture", "general-fixture"}

func fixtureEndpointModels(ep providernet.Endpoint) []string {
	base, err := providernet.ValidateEndpoint(ep.Preset, "")
	if err != nil || ep.BaseURL != base || ep.APIKey != fixtureKey {
		return nil
	}
	switch ep.Preset {
	case "openai":
		return []string{"gpt-fixture"}
	case "gemini":
		return []string{"gemini-fixture"}
	case "hops":
		return append([]string(nil), fixtureModels[:]...)
	default:
		return nil
	}
}

func (localModelFixture) Check(ctx context.Context, ep providernet.Endpoint) (providernet.Connection, error) {
	models := fixtureEndpointModels(ep)
	if ctx.Err() != nil || len(models) == 0 {
		return providernet.Connection{}, &providernet.Error{Code: "fixture_endpoint_rejected"}
	}
	return providernet.Connection{Models: models, Status: "reachable"}, nil
}

func (localModelFixture) Chat(ctx context.Context, ep providernet.Endpoint, in providernet.ChatRequest) (providernet.ChatResponse, error) {
	approved := false
	for _, model := range fixtureEndpointModels(ep) {
		approved = approved || model == in.Model
	}
	if ctx.Err() != nil || !approved || len(in.Messages) < 2 {
		return providernet.ChatResponse{}, &providernet.Error{Code: "fixture_request_rejected"}
	}
	turns := len(in.Messages) / 2 // Core prepends a system message, then alternates user/assistant.
	result := providernet.ChatResponse{
		Text:         fmt.Sprintf("[AetherHub 本机模拟] %s · 第 %d 轮", in.Model, turns),
		FinishReason: "stop",
		Usage:        &providernet.Usage{InputTokens: 10 * turns, OutputTokens: 8, TotalTokens: 10*turns + 8},
	}
	switch in.Messages[len(in.Messages)-1].Content {
	case "/fixture-outcome-unknown":
		return providernet.ChatResponse{}, &providernet.Error{Code: "fixture_outcome_unknown"}
	case "/fixture-rejected":
		return providernet.ChatResponse{}, &providernet.Error{Code: "provider_rejected"}
	case "/fixture-billing-5":
		result.Usage = &providernet.Usage{InputTokens: 2000, OutputTokens: 1000, TotalTokens: 3000}
	case "/fixture-billing-035":
		result.Usage = &providernet.Usage{InputTokens: 200, OutputTokens: 50, TotalTokens: 250}
	case "/fixture-long":
		result.Text += "\n" + strings.Repeat(fixtureLongLine, 420)
	case "/fixture-long-zh":
		result.Text += "\n"
		remaining := modelChatReplyBytes - len(result.Text)
		result.Text += strings.Repeat("界", remaining/3) + strings.Repeat("x", remaining%3)
	case "/fixture-follow-up-long":
		if turns != 3 || !strings.HasSuffix(in.Messages[len(in.Messages)-2].Content, "\n"+strings.Repeat(fixtureLongLine, 420)) {
			return providernet.ChatResponse{}, &providernet.Error{Code: "fixture_long_history_missing"}
		}
	case "/fixture-follow-up-long-zh":
		if turns != 3 || len(in.Messages[len(in.Messages)-2].Content) != modelChatReplyBytes {
			return providernet.ChatResponse{}, &providernet.Error{Code: "fixture_long_history_missing"}
		}
	}
	return result, nil
}

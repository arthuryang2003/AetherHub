package core

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestEmailSignupDefaultsClosed(t *testing.T) {
	root := t.TempDir()
	for variable, character := range map[string]string{
		"CORE_EMAIL_GATEWAY_TRUST_FILE": "a",
		"CORE_EMAIL_CODE_KEY_FILE":      "b",
	} {
		path := filepath.Join(root, variable)
		if err := os.WriteFile(path, []byte(strings.Repeat(character, 64)), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(variable, path)
	}
	t.Setenv("CORE_EMAIL_DELIVERY", "local-smtp")
	t.Setenv("CORE_EMAIL_LOCAL_SMTP", "127.0.0.1:56025")
	t.Setenv("CORE_EMAIL_HOURLY_LIMIT", "5")
	t.Setenv("CORE_EMAIL_OPERATOR_USERNAME", "")
	t.Setenv("CORE_EMAIL_OPERATOR_ADDRESS", "")
	origin, err := url.Parse("https://127.0.0.2:56443")
	if err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []string{"", "0", "1"} {
		t.Setenv("CORE_PUBLIC_REGISTRATION", enabled)
		cfg, err := loadEmailAuthConfig(origin, nil)
		if err != nil || cfg.signup != (enabled == "1") {
			t.Fatalf("unexpected signup state for %q: %v", enabled, err)
		}
	}
}

func TestSESMailerSendEmail(t *testing.T) {
	for _, test := range []struct {
		name        string
		status      int
		reply, want string
	}{
		{"accepted", 200, `{"Response":{"MessageId":"mock","RequestId":"mock-request"}}`, "accepted"},
		{"provider refusal", 200, `{"Response":{"Error":{"Code":"FailedOperation.InvalidTemplateID"}}}`, "failed"},
		{"provider internal error", 200, `{"Response":{"Error":{"Code":"InternalError"}}}`, "unknown"},
		{"server transport error", 503, "", "unknown"},
		{"unconfirmed response", 200, `{"Response":{"RequestId":"mock-request"}}`, "unknown"},
	} {
		t.Run(test.name, func(t *testing.T) {
			mock := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/" || r.Header.Get("X-TC-Action") != "SendEmail" ||
					r.Header.Get("X-TC-Version") != "2020-10-02" || r.Header.Get("X-TC-Region") != "ap-guangzhou" ||
					r.Header.Get("X-TC-Timestamp") != "1798848000" ||
					!strings.HasPrefix(r.Header.Get("Authorization"), "TC3-HMAC-SHA256 Credential=mock-id/2027-01-02/ses/tc3_request, SignedHeaders=content-type;host, Signature=") {
					t.Error("invalid signed Tencent SES request metadata")
				}
				var body sesSendRequest
				err := json.NewDecoder(r.Body).Decode(&body)
				if err != nil || len(body.To) != 1 || body.To[0] != "recipient@example.test" ||
					body.From != "AetherHub <login@notify.deepaichain.net>" || body.TriggerType != 1 ||
					body.Template.ID != 101 || body.Template.Data != `{"code":"012345"}` {
					t.Error("invalid SendEmail template or single-recipient payload")
				}
				w.WriteHeader(test.status)
				_, _ = w.Write([]byte(test.reply))
			}))
			defer mock.Close()
			mailer := newSESMailer("mock-id", "mock-key", "ap-guangzhou", 101)
			mailer.endpoint, mailer.client = mock.URL+"/", mock.Client()
			mailer.now = func() time.Time { return time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC) }
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if got := mailer.send(ctx, "recipient@example.test", "012345"); got != test.want {
				t.Errorf("delivery=%s, want %s", got, test.want)
			}
		})
	}
}

func TestSESMailerCanceledDispatch(t *testing.T) {
	mock := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("expired request reached local mock")
	}))
	defer mock.Close()
	mailer := newSESMailer("mock-id", "mock-key", "ap-guangzhou", 101)
	mailer.endpoint, mailer.client = mock.URL+"/", mock.Client()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := mailer.send(ctx, "recipient@example.test", "012345"); got != "unknown" {
		t.Errorf("delivery=%s, want unknown", got)
	}
}

func TestEmailLocalSMTPFences(t *testing.T) {
	for _, test := range []struct {
		origin, address string
		allowed         bool
	}{
		{"https://127.0.0.2:56443", "127.0.0.1:51025", true},
		{"https://127.0.0.1:58443", "[::1]:51025", true},
		{"http://127.0.0.2:56443", "127.0.0.1:51025", false},
		{"https://127.0.0.2:56443", "localhost:51025", false},
		{"https://deepaichain.net", "127.0.0.1:51025", false},
		{"https://127.0.0.1:58443", "smtp.example.test:25", false},
		{"https://127.0.0.1:58443", "192.0.2.4:25", false},
	} {
		origin, _ := url.Parse(test.origin)
		if got := localSMTPAllowed(origin, test.address); got != test.allowed {
			t.Errorf("local SMTP fence disagreed for %s %s", test.origin, test.address)
		}
	}
	for _, email := range []string{"name@real.example", "name@sub.example.test", "name@example.test.invalid", "x\r\n@example.test"} {
		mailer := smtpEmailMailer{address: "127.0.0.1:0"}
		if localSMTPRecipient(email) || mailer.send(context.Background(), email, "123456") != "failed" {
			t.Fatalf("Mailpit recipient fence allowed %q", email)
		}
	}
	if !localSMTPRecipient("name@example.test") {
		t.Fatal("Mailpit rejected an isolated address")
	}
}

func TestEmailSESIntegrationFences(t *testing.T) {
	root := t.TempDir()
	for variable, content := range map[string]string{
		"CORE_EMAIL_GATEWAY_TRUST_FILE":  strings.Repeat("a", 64),
		"CORE_EMAIL_CODE_KEY_FILE":       strings.Repeat("b", 64),
		"CORE_EMAIL_SES_SECRET_ID_FILE":  "MockIntegrationId1",
		"CORE_EMAIL_SES_SECRET_KEY_FILE": "MockIntegrationKey2",
	} {
		path := filepath.Join(root, variable)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(variable, path)
	}
	t.Setenv("CORE_EMAIL_OPERATOR_USERNAME", "")
	t.Setenv("CORE_EMAIL_OPERATOR_ADDRESS", "")
	t.Setenv("CORE_EMAIL_HOURLY_LIMIT", "5")
	t.Setenv("CORE_PUBLIC_REGISTRATION", "0")
	t.Setenv("CORE_EMAIL_SES_REGION", "ap-guangzhou")
	t.Setenv("CORE_EMAIL_SES_TEMPLATE_ID", "101")

	for _, tc := range []struct {
		delivery, origin, recipient string
		valid                       bool
	}{
		{"tencent-ses", "https://deepaichain.net", "", true},
		{"tencent-ses", ipTestOrigin, "", false},
		{"tencent-ses-ip-test", ipTestOrigin, "", false},
		{"tencent-ses-ip-invite", ipTestOrigin, "", false},
		{"tencent-ses-integration", ipTestOrigin, "one@example.test", false},
		{"tencent-ses", emailTestOrigin, "one@example.test", false},
		{"tencent-ses-integration", "https://deepaichain.net", "one@example.test", false},
		{"tencent-ses-integration", "https://localhost", "one@example.test", false},
		{"tencent-ses-integration", "http://127.0.0.1", "one@example.test", false},
		{"tencent-ses-integration", emailTestOrigin, "", false},
		{"tencent-ses-integration", emailTestOrigin, "one@example.test,two@example.test", false},
		{"tencent-ses-integration", emailTestOrigin, "one@example.test", true},
	} {
		t.Setenv("CORE_EMAIL_DELIVERY", tc.delivery)
		t.Setenv("CORE_EMAIL_SES_INTEGRATION_RECIPIENT", tc.recipient)
		origin, _ := url.Parse(tc.origin)
		cfg, err := loadEmailAuthConfig(origin, nil)
		if (err == nil) != tc.valid {
			t.Fatalf("unexpected SES config result for %s at %s: %v", tc.delivery, tc.origin, err)
		}
		if cfg == nil || tc.delivery != "tencent-ses-integration" {
			continue
		}
		if !cfg.mailboxAllowed(tc.recipient) || cfg.mailboxAllowed("two@example.test") {
			t.Fatal("SES integration mailbox gate did not match the explicit recipient")
		}
		var calls atomic.Int32
		mock := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			_, _ = w.Write([]byte(`{"Response":{"MessageId":"mock"}}`))
		}))
		defer mock.Close()
		mailer := cfg.mailer.(*sesEmailMailer)
		mailer.endpoint, mailer.client = mock.URL+"/", mock.Client()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if got := mailer.send(ctx, "two@example.test", "012345"); got != "failed" {
			t.Fatalf("non-allowlisted SES address yielded %q", got)
		}
		if got := mailer.send(ctx, tc.recipient, "012345"); got != "accepted" || calls.Load() != 1 {
			t.Fatalf("allowlisted SES address yielded %q, mock called %d times", got, calls.Load())
		}
	}
	t.Setenv("CORE_EMAIL_DELIVERY", "tencent-ses-ip-test")
	t.Setenv("CORE_EMAIL_OPERATOR_USERNAME", "owner")
	t.Setenv("CORE_EMAIL_OPERATOR_ADDRESS", "owner@example.test")
	accounts := &accountSet{users: map[string]account{"owner": {}}}
	for _, tc := range []struct{ origin, member string }{
		{ipTestOrigin, ""}, {ipTestOrigin, "OWNER@example.test"},
		{ipTestOrigin, "bad"}, {ipTestOrigin + ":18443", "one@example.test"},
		{"https://deepaichain.net", "one@example.test"}, {emailTestOrigin, "one@example.test"},
	} {
		t.Setenv("CORE_EMAIL_IP_TEST_MEMBER", tc.member)
		u, _ := url.Parse(tc.origin)
		if _, err := loadEmailAuthConfig(u, accounts); err == nil {
			t.Fatal("accepted invalid IP test settings")
		}
	}
	t.Setenv("CORE_EMAIL_IP_TEST_MEMBER", "One@example.test")
	u, _ := url.Parse(ipTestOrigin)
	cfg, err := loadEmailAuthConfig(u, accounts)
	if err != nil {
		t.Fatal(err)
	}
	mailer := cfg.mailer.(*sesEmailMailer)
	for _, addr := range []string{"owner@example.test", "one@example.test"} {
		if !cfg.mailboxAllowed(addr) || !mailer.acceptRecipient(addr) {
			t.Fatal("approved address rejected")
		}
	}
	mailer.client = nil // the dispatch fence must reject before any HTTP operation
	if cfg.mailboxAllowed("third@example.test") || mailer.send(context.Background(), "third@example.test", "123456") != "failed" {
		t.Fatal("IP test accepted a third recipient")
	}
	t.Setenv("CORE_EMAIL_DELIVERY", "tencent-ses-ip-invite")
	cfg, err = loadEmailAuthConfig(u, accounts)
	if err != nil || !cfg.inviteBeforeSend || !cfg.mailboxAllowed("third@example.test") {
		t.Fatal("IP invitation mode requires preflight for new recipients")
	}
	for _, address := range []string{ipTestOrigin + ":18443", "https://deepaichain.net", emailTestOrigin} {
		other, _ := url.Parse(address)
		if _, err := loadEmailAuthConfig(other, accounts); err == nil {
			t.Fatal("IP invitation mailer accepted an unapproved origin")
		}
	}
}

func TestPostgresEmailMailpitDeliveryFence(t *testing.T) {
	smtpAddress, inboxURL := os.Getenv("CORE_TEST_MAILPIT_SMTP"), os.Getenv("CORE_TEST_MAILPIT_INBOX")
	if smtpAddress == "" || inboxURL == "" {
		t.Skip("requires the disposable loopback Mailpit instance")
	}
	origin, _ := url.Parse(emailTestOrigin)
	inbox, err := url.Parse(inboxURL)
	if err != nil || inbox.Scheme != "http" || !net.ParseIP(inbox.Hostname()).IsLoopback() || !localSMTPAllowed(origin, smtpAddress) {
		t.Fatal("test SMTP and inbox must use literal loopback addresses")
	}
	f := setupEmailAuth(t)
	f.api.EmailAuth.mailer = smtpEmailMailer{address: smtpAddress}
	f.api.EmailAuth.acceptMailbox = localSMTPRecipient
	requireEmailError(t, req(f.h, "POST", "/api/auth/email/start", nil,
		`{"email":"blocked@unroutable.invalid"}`, f.headers), 400, "invalid_email")
	mailbox := "smoke@example.test"
	ch := f.start(t, mailbox)
	if ch.Delivery != "accepted" {
		t.Fatalf("Mailpit did not accept the synthetic message: %s", ch.Delivery)
	}

	client := http.Client{Transport: &http.Transport{}, Timeout: 3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	get := func(path string, target any) {
		t.Helper()
		response, err := client.Get(inbox.ResolveReference(&url.URL{Path: path}).String())
		if err != nil {
			t.Fatal("could not read the isolated inbox:", err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(target) != nil {
			t.Fatalf("unexpected isolated inbox response for %s", path)
		}
	}
	var list struct {
		Messages []struct {
			ID string
			To []struct{ Address string }
		}
	}
	get("/api/v1/messages", &list)
	if len(list.Messages) != 1 || len(list.Messages[0].To) != 1 || list.Messages[0].To[0].Address != mailbox {
		t.Fatal("isolated inbox did not contain exactly the allowed message")
	}
	var message struct{ Text string }
	get("/api/v1/message/"+list.Messages[0].ID, &message)
	match := regexp.MustCompile(`sign-in code is ([0-9]{6})\.`).FindStringSubmatch(message.Text)
	if len(match) != 2 {
		t.Fatal("isolated message did not contain a verification code")
	}
	verify := emailVerifyBody(t, ch, mailbox, match[1])
	requireEmailError(t, req(f.h, "POST", "/api/auth/email/verify", nil, verify, f.headers), 400, "invite_required")
	invite := f.seedWalletCode(t, walletCodeInvite, f.api.Wallet.owner, f.now.Add(walletCodeTTL))
	verify = emailVerifyBody(t, ch, mailbox, match[1], invite)
	w := req(f.h, "POST", "/api/auth/email/verify", nil, verify, f.headers)
	expect(t, w, 200)
	cookie := emailTestCookie(t, w)
	expect(t, req(f.h, "GET", "/api/session", cookie, "", nil), 200)
}

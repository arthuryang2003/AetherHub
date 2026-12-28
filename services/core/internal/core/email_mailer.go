package core

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/smtp"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type emailMailer interface {
	send(context.Context, string, string) string
}

type smtpEmailMailer struct{ address string }

func localSMTPRecipient(email string) bool {
	return normalizeMailbox(email) == email && strings.HasSuffix(email, "@example.test")
}

func (m smtpEmailMailer) send(ctx context.Context, to, code string) string {
	const from = "login@example.test"
	if !localSMTPRecipient(to) {
		return "failed"
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", m.address)
	if err != nil {
		return smtpDelivery(err, false)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return "failed"
		}
	}
	host, _, _ := net.SplitHostPort(m.address)
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		return smtpDelivery(err, false)
	}
	defer client.Close()
	if err = client.Mail(from); err != nil {
		return smtpDelivery(err, false)
	}
	if err = client.Rcpt(to); err != nil {
		return smtpDelivery(err, false)
	}
	message, err := client.Data()
	if err != nil {
		return smtpDelivery(err, false)
	}
	_, err = fmt.Fprintf(message, "From: AetherHub <%s>\r\nTo: <%s>\r\nSubject: AetherHub sign-in code\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\nYour AetherHub sign-in code is %s.\r\nIt expires in 10 minutes.\r\n", from, to, code)
	if err != nil {
		return smtpDelivery(err, false)
	}
	if err = message.Close(); err != nil {
		return smtpDelivery(err, true)
	}
	return "accepted"
}

func smtpDelivery(err error, mayHaveSent bool) string {
	var reply *textproto.Error
	var network net.Error
	if errors.As(err, &reply) {
		return "failed"
	}
	if mayHaveSent || errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &network) && network.Timeout()) {
		return "unknown"
	}
	return "failed"
}

const sesEndpoint = "https://ses.tencentcloudapi.com/"

type sesEmailMailer struct {
	endpoint, secretID, secretKey, region string
	acceptRecipient                       func(string) bool
	templateID                            uint64
	client                                *http.Client
	now                                   func() time.Time
}

type sesTemplate struct {
	ID   uint64 `json:"TemplateID"`
	Data string `json:"TemplateData"`
}

type sesSendRequest struct {
	From        string   `json:"FromEmailAddress"`
	To          []string `json:"Destination"`
	Subject     string
	Template    sesTemplate
	TriggerType int
}

func newSESMailer(secretID, secretKey, region string, templateID uint64) *sesEmailMailer {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &sesEmailMailer{endpoint: sesEndpoint, secretID: secretID, secretKey: secretKey, region: region,
		templateID: templateID, now: time.Now, client: &http.Client{Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (m *sesEmailMailer) send(ctx context.Context, to, code string) string {
	if m.acceptRecipient != nil && !m.acceptRecipient(to) {
		return "failed"
	}
	template, err := json.Marshal(map[string]string{"code": code})
	if err != nil {
		return "failed"
	}
	body, err := json.Marshal(sesSendRequest{From: "AetherHub <login@notify.deepaichain.net>", To: []string{to},
		Subject: "AetherHub sign-in code", Template: sesTemplate{ID: m.templateID, Data: string(template)}, TriggerType: 1})
	if err != nil {
		return "failed"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.endpoint, bytes.NewReader(body))
	if err != nil {
		return "failed"
	}
	m.sign(req, body)
	response, err := m.client.Do(req)
	if err != nil {
		return "unknown"
	}
	defer response.Body.Close()
	if response.StatusCode >= 500 {
		return "unknown"
	}
	var out struct {
		Response struct {
			MessageID string `json:"MessageId"`
			Error     *struct{ Code string }
		}
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 16<<10)).Decode(&out); err != nil {
		if response.StatusCode >= 400 && response.StatusCode < 500 {
			return "failed"
		}
		return "unknown"
	}
	if out.Response.Error != nil && out.Response.Error.Code != "" {
		if strings.HasPrefix(out.Response.Error.Code, "InternalError") {
			return "unknown"
		}
		return "failed"
	}
	if response.StatusCode == http.StatusOK && out.Response.MessageID != "" {
		return "accepted"
	}
	return "unknown"
}

// Tencent Cloud API 3.0 TC3 signing for the fixed SendEmail POST endpoint.
func (m *sesEmailMailer) sign(req *http.Request, body []byte) {
	at := m.now().UTC()
	stamp := strconv.FormatInt(at.Unix(), 10)
	date := at.Format("2006-01-02")
	contentType := "application/json; charset=utf-8"
	const signed = "content-type;host"
	canonical := "POST\n/\n\ncontent-type:" + contentType + "\nhost:" + req.URL.Host + "\n\n" + signed + "\n" + sesSHA(body)
	scope := date + "/ses/tc3_request"
	toSign := "TC3-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + sesSHA([]byte(canonical))
	keyDate := sesHMAC([]byte("TC3"+m.secretKey), date)
	keyService := sesHMAC(keyDate, "ses")
	keySigning := sesHMAC(keyService, "tc3_request")
	signature := hex.EncodeToString(sesHMAC(keySigning, toSign))
	req.Header.Set("Authorization", "TC3-HMAC-SHA256 Credential="+m.secretID+"/"+scope+", SignedHeaders="+signed+", Signature="+signature)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-TC-Action", "SendEmail")
	req.Header.Set("X-TC-Version", "2020-10-02")
	req.Header.Set("X-TC-Timestamp", stamp)
	req.Header.Set("X-TC-Region", m.region)
}

func sesSHA(v []byte) string {
	sum := sha256.Sum256(v)
	return hex.EncodeToString(sum[:])
}

func sesHMAC(key []byte, value string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = io.WriteString(mac, value)
	return mac.Sum(nil)
}

func localSMTPAllowed(origin *url.URL, address string) bool {
	host, port, err := net.SplitHostPort(address)
	n, numberErr := strconv.Atoi(port)
	return origin.Scheme == "https" && isLoopback(origin.Hostname()) && err == nil && numberErr == nil && n > 0 && n <= 65535 && net.ParseIP(host).IsLoopback()
}

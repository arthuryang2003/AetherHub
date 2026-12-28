package core

import (
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Both IP delivery modes are restricted to the existing IP-SAN gateway.
const ipTestOrigin = "https://43.142.18.248"

var sesRegion = regexp.MustCompile(`^[a-z]{2}-[a-z0-9-]{1,30}$`)
var sesCredential = regexp.MustCompile(`^[A-Za-z0-9]{16,128}$`)

func loadEmailAuthConfig(origin *url.URL, accounts *accountSet) (*emailAuthConfig, error) {
	gatewaySecret, err := emailSecretFile("CORE_EMAIL_GATEWAY_TRUST_FILE")
	if err != nil || !nodeTaskLowerHex(gatewaySecret, 64) {
		return nil, errors.New("CORE_EMAIL_GATEWAY_TRUST_FILE must contain a 64-character lowercase hex secret")
	}
	secret, err := emailSecretFile("CORE_EMAIL_CODE_KEY_FILE")
	if err != nil || !nodeTaskLowerHex(secret, 64) || secret == gatewaySecret {
		return nil, errors.New("CORE_EMAIL_CODE_KEY_FILE requires a separate 64-character lowercase hex secret")
	}
	key, _ := hex.DecodeString(secret)
	hourly, err := strconv.Atoi(env("CORE_EMAIL_HOURLY_LIMIT", "5"))
	if err != nil || hourly < 1 || hourly > 20 {
		return nil, errors.New("CORE_EMAIL_HOURLY_LIMIT must be from 1 to 20")
	}
	cfg := &emailAuthConfig{gateway: publicRegistrationConfig{gatewayTag: digest(gatewaySecret)}, codeKey: key, hourly: hourly}
	switch os.Getenv("CORE_PUBLIC_REGISTRATION") {
	case "", "0":
	case "1":
		cfg.signup = true
	default:
		return nil, errors.New("CORE_PUBLIC_REGISTRATION must be 0 or 1")
	}
	operator := os.Getenv("CORE_EMAIL_OPERATOR_USERNAME")
	email := os.Getenv("CORE_EMAIL_OPERATOR_ADDRESS")
	if operator != "" || email != "" {
		if _, ok := accounts.users[operator]; !ok || normalizeMailbox(email) == "" {
			return nil, errors.New("Email operator requires an existing file account and an explicit valid email address")
		}
		cfg.operatorEmail, cfg.operatorUsername = normalizeMailbox(email), operator
	}
	delivery := os.Getenv("CORE_EMAIL_DELIVERY")
	switch delivery {
	case "local-smtp":
		address := os.Getenv("CORE_EMAIL_LOCAL_SMTP")
		if !localSMTPAllowed(origin, address) {
			return nil, errors.New("local SMTP requires a loopback origin and literal loopback SMTP address")
		}
		if cfg.operatorEmail != "" && !localSMTPRecipient(cfg.operatorEmail) {
			return nil, errors.New("local SMTP requires an @example.test operator address")
		}
		cfg.mailer = smtpEmailMailer{address}
		cfg.acceptMailbox = localSMTPRecipient
	case "tencent-ses", "tencent-ses-integration", "tencent-ses-ip-test", "tencent-ses-ip-invite":
		if delivery == "tencent-ses-ip-invite" {
			if origin.String() != ipTestOrigin || cfg.operatorEmail == "" {
				return nil, errors.New("IP invitations require the fixed HTTPS origin and a configured operator")
			}
			cfg.inviteBeforeSend = true
		} else if delivery == "tencent-ses-ip-test" {
			member := normalizeMailbox(os.Getenv("CORE_EMAIL_IP_TEST_MEMBER"))
			operator := cfg.operatorEmail
			if origin.String() != ipTestOrigin || operator == "" || member == "" || member == operator {
				return nil, errors.New("IP test requires the fixed HTTPS origin and two distinct approved recipients")
			}
			cfg.acceptMailbox = func(email string) bool { return email == operator || email == member }
		} else if delivery == "tencent-ses-integration" {
			if origin.Scheme != "https" || !net.ParseIP(origin.Hostname()).IsLoopback() {
				return nil, errors.New("Tencent SES integration requires a literal loopback HTTPS origin")
			}
			recipient := normalizeMailbox(os.Getenv("CORE_EMAIL_SES_INTEGRATION_RECIPIENT"))
			if recipient == "" || (cfg.operatorEmail != "" && cfg.operatorEmail != recipient) {
				return nil, errors.New("Tencent SES integration requires one explicit test recipient matching any configured operator address")
			}
			cfg.acceptMailbox = func(email string) bool { return email == recipient }
		} else if origin.String() != "https://deepaichain.net" {
			return nil, errors.New("Tencent SES is restricted to the approved independent origin")
		}
		id, idErr := emailSecretFile("CORE_EMAIL_SES_SECRET_ID_FILE")
		key, keyErr := emailSecretFile("CORE_EMAIL_SES_SECRET_KEY_FILE")
		region := os.Getenv("CORE_EMAIL_SES_REGION")
		template, tplErr := strconv.ParseUint(os.Getenv("CORE_EMAIL_SES_TEMPLATE_ID"), 10, 64)
		if idErr != nil || keyErr != nil || id == key || !sesCredential.MatchString(id) || !sesCredential.MatchString(key) ||
			!sesRegion.MatchString(region) || tplErr != nil || template == 0 {
			return nil, errors.New("Tencent SES requires separate credential files, region and an approved template ID")
		}
		mailer := newSESMailer(id, key, region, template)
		mailer.acceptRecipient = cfg.acceptMailbox
		cfg.mailer = mailer
	default:
		return nil, errors.New("unsupported CORE_EMAIL_DELIVERY")
	}
	return cfg, nil
}

func emailSecretFile(variable string) (string, error) {
	path := os.Getenv(variable)
	invalid := errors.New(variable + " requires an absolute path to a protected regular secret file")
	if !filepath.IsAbs(path) {
		return "", invalid
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 256 || (os.PathSeparator == '/' && info.Mode().Perm()&0077 != 0) {
		return "", invalid
	}
	f, err := os.Open(path)
	if err != nil {
		return "", invalid
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return "", invalid
	}
	data, err := io.ReadAll(io.LimitReader(f, 257))
	if err != nil || len(data) > 256 {
		return "", invalid
	}
	return strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r"), nil
}

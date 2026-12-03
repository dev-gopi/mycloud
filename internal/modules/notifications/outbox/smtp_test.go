package outbox

import (
	"strings"
	"testing"
	"time"
)

func TestNewSMTPMailerRejectsInsecureTransportOutsideDevelopment(t *testing.T) {
	_, err := NewSMTPMailer(SMTPConfig{
		Address: "smtp.example.com:587", From: "no-reply@example.com",
		RequireSTARTTLS: false, AllowInsecure: false,
	})
	if err == nil {
		t.Fatal("expected insecure SMTP configuration to be rejected")
	}
}

func TestNewSMTPMailerRequiresCredentialsAsPair(t *testing.T) {
	_, err := NewSMTPMailer(SMTPConfig{
		Address: "127.0.0.1:1025", From: "no-reply@mycloud.local",
		Username: "smtp-user", AllowInsecure: true,
	})
	if err == nil {
		t.Fatal("expected incomplete SMTP credentials to be rejected")
	}
}

func TestNewSMTPMailerRejectsCredentialsWithoutSTARTTLS(t *testing.T) {
	_, err := NewSMTPMailer(SMTPConfig{
		Address: "127.0.0.1:1025", From: "no-reply@mycloud.local",
		Username: "smtp-user", Password: "secret", AllowInsecure: true,
	})
	if err == nil {
		t.Fatal("expected SMTP authentication without STARTTLS to be rejected")
	}
}

func TestSafeMessageIDAndHeaders(t *testing.T) {
	if safeMessageID("event-123") != true {
		t.Fatal("expected UUID-like message ID to be accepted")
	}
	if safeMessageID("event\r\nBcc: victim@example.test") {
		t.Fatal("expected header injection in message ID to be rejected")
	}
	if !hasUnsafeHeaderValue("hello\r\nBcc: victim@example.test") {
		t.Fatal("expected newline in header value to be rejected")
	}
}

func TestBuildMessageProducesPlainTextRFC822Message(t *testing.T) {
	message := buildMessage("no-reply@mycloud.local", "member@example.test", Email{
		Subject:   "Invitation to MyCloud",
		Body:      "Accept the invitation\nhttps://example.test/invitations/accept#token=abc",
		MessageID: "event-123",
	}, "mycloud.local")
	for _, expected := range []string{
		"From: no-reply@mycloud.local\r\n",
		"To: member@example.test\r\n",
		"Subject: Invitation to MyCloud\r\n",
		"Message-ID: <event-123@mycloud.local>\r\n",
		"Content-Type: text/plain; charset=UTF-8\r\n",
		"\r\nAccept the invitation\r\n",
	} {
		if !strings.Contains(message, expected) {
			t.Fatalf("message missing %q: %q", expected, message)
		}
	}
	if !strings.HasSuffix(message, "\r\n") {
		t.Fatal("message must end with CRLF")
	}
}

func TestLoadRuntimeConfigDevelopmentDefaults(t *testing.T) {
	t.Setenv("SMTP_ADDR", "")
	t.Setenv("SMTP_FROM", "")
	t.Setenv("SMTP_REQUIRE_STARTTLS", "")
	t.Setenv("SMTP_ALLOW_INSECURE", "")
	t.Setenv("SMTP_USERNAME", "")
	t.Setenv("SMTP_PASSWORD", "")
	t.Setenv("OUTBOX_WORKER_ID", "")
	t.Setenv("PUBLIC_APP_URL", "")
	t.Setenv("SMTP_TIMEOUT", "")
	t.Setenv("OUTBOX_BATCH_SIZE", "")
	t.Setenv("OUTBOX_LEASE_DURATION", "")
	t.Setenv("OUTBOX_POLL_INTERVAL", "")
	t.Setenv("OUTBOX_BASE_RETRY_DELAY", "")
	t.Setenv("OUTBOX_MAX_RETRY_DELAY", "")
	cfg, err := LoadRuntimeConfig("development")
	if err != nil {
		t.Fatalf("LoadRuntimeConfig() error = %v", err)
	}
	if cfg.SMTP.Address != "127.0.0.1:1025" || !cfg.SMTP.AllowInsecure || cfg.SMTP.RequireSTARTTLS {
		t.Fatalf("unexpected development SMTP defaults: %+v", cfg.SMTP)
	}
	if cfg.Worker.PollInterval != 2*time.Second {
		t.Fatalf("poll interval = %s, want 2s", cfg.Worker.PollInterval)
	}
}

func TestLoadRuntimeConfigRejectsLeaseShorterThanBatchWorstCase(t *testing.T) {
	t.Setenv("SMTP_TIMEOUT", "30s")
	t.Setenv("OUTBOX_BATCH_SIZE", "10")
	t.Setenv("OUTBOX_LEASE_DURATION", "2m")
	if _, err := LoadRuntimeConfig("development"); err == nil {
		t.Fatal("expected lease/batch mismatch to be rejected")
	}
}

func TestLoadRuntimeConfigRejectsInsecureProductionSMTP(t *testing.T) {
	t.Setenv("SMTP_REQUIRE_STARTTLS", "false")
	t.Setenv("SMTP_ALLOW_INSECURE", "true")
	if _, err := LoadRuntimeConfig("production"); err == nil {
		t.Fatal("expected insecure production SMTP settings to be rejected")
	}
}

func TestSanitizeEmailTextRemovesHeaderLikeControlCharacters(t *testing.T) {
	got := sanitizeEmailText("Acme\r\nBcc: victim@example.test")
	if strings.ContainsAny(got, "\r\n") {
		t.Fatalf("email text still contains line breaks: %q", got)
	}
	if !strings.Contains(got, "Acme") {
		t.Fatalf("email text unexpectedly lost safe content: %q", got)
	}
}

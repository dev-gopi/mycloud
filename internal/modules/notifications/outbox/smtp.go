package outbox

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"
	"unicode"
)

type SMTPConfig struct {
	Address         string
	From            string
	Username        string
	Password        string
	RequireSTARTTLS bool
	AllowInsecure   bool
	Timeout         time.Duration
}

type SMTPMailer struct {
	cfg      SMTPConfig
	host     string
	fromAddr string
}

func NewSMTPMailer(cfg SMTPConfig) (*SMTPMailer, error) {
	cfg.Address = strings.TrimSpace(cfg.Address)
	cfg.From = strings.TrimSpace(cfg.From)
	cfg.Username = strings.TrimSpace(cfg.Username)
	if cfg.Address == "" || cfg.From == "" {
		return nil, fmt.Errorf("SMTP address and sender address are required")
	}
	host, _, err := net.SplitHostPort(cfg.Address)
	if err != nil || host == "" {
		return nil, fmt.Errorf("SMTP address must contain host and port")
	}
	from, err := mail.ParseAddress(cfg.From)
	if err != nil || from.Address != cfg.From {
		return nil, fmt.Errorf("SMTP_FROM must be a single valid email address")
	}
	if (cfg.Username == "") != (cfg.Password == "") {
		return nil, fmt.Errorf("SMTP username and password must be configured together")
	}
	if cfg.Username != "" && !cfg.RequireSTARTTLS {
		return nil, fmt.Errorf("SMTP authentication requires STARTTLS")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	if !cfg.RequireSTARTTLS && !cfg.AllowInsecure {
		return nil, fmt.Errorf("SMTP must require STARTTLS unless insecure transport is explicitly allowed for local development")
	}
	return &SMTPMailer{cfg: cfg, host: host, fromAddr: from.Address}, nil
}

func (m *SMTPMailer) Send(ctx context.Context, message Email) error {
	if m == nil {
		return fmt.Errorf("SMTP mailer is not configured")
	}
	to, err := mail.ParseAddress(message.To)
	if err != nil || to.Address != message.To {
		return fmt.Errorf("invalid recipient email address")
	}
	if message.MessageID == "" || hasUnsafeHeaderValue(message.Subject) || !safeMessageID(message.MessageID) {
		return fmt.Errorf("invalid email header value")
	}

	dialer := net.Dialer{Timeout: m.cfg.Timeout}
	conn, err := dialer.DialContext(ctx, "tcp", m.cfg.Address)
	if err != nil {
		return fmt.Errorf("connect to SMTP server: %w", err)
	}
	defer conn.Close()
	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClose()
	deadline := time.Now().Add(m.cfg.Timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.SetDeadline(deadline)

	client, err := smtp.NewClient(conn, m.host)
	if err != nil {
		return fmt.Errorf("initialize SMTP client: %w", err)
	}
	defer client.Close()
	if err := client.Hello("mycloud.local"); err != nil {
		return fmt.Errorf("SMTP greeting: %w", err)
	}

	tlsActive := false
	if ok, _ := client.Extension("STARTTLS"); ok {
		if err := client.StartTLS(&tls.Config{ServerName: m.host, MinVersion: tls.VersionTLS12}); err != nil {
			return fmt.Errorf("establish SMTP STARTTLS: %w", err)
		}
		tlsActive = true
	}
	if m.cfg.RequireSTARTTLS && !tlsActive {
		return fmt.Errorf("SMTP server does not advertise STARTTLS")
	}
	if !tlsActive && !m.cfg.AllowInsecure {
		return fmt.Errorf("refusing SMTP delivery without TLS")
	}
	if m.cfg.Username != "" {
		if !tlsActive && !m.cfg.AllowInsecure {
			return fmt.Errorf("refusing SMTP authentication without TLS")
		}
		if err := client.Auth(smtp.PlainAuth("", m.cfg.Username, m.cfg.Password, m.host)); err != nil {
			return fmt.Errorf("SMTP authentication: %w", err)
		}
	}
	if err := client.Mail(m.fromAddr); err != nil {
		return fmt.Errorf("SMTP MAIL FROM: %w", err)
	}
	if err := client.Rcpt(to.Address); err != nil {
		return fmt.Errorf("SMTP RCPT TO: %w", err)
	}
	writer, err := client.Data()
	if err != nil {
		return fmt.Errorf("open SMTP DATA: %w", err)
	}
	if _, err := io.WriteString(writer, buildMessage(m.fromAddr, to.Address, message, emailDomain(m.fromAddr))); err != nil {
		_ = writer.Close()
		return fmt.Errorf("write SMTP message: %w", err)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("finish SMTP message: %w", err)
	}
	if err := client.Quit(); err != nil {
		return fmt.Errorf("finish SMTP session: %w", err)
	}
	return nil
}

func hasUnsafeHeaderValue(value string) bool {
	for _, r := range value {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return true
		}
	}
	return false
}

func safeMessageID(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || strings.ContainsRune("-_.@", r)) {
			return false
		}
	}
	return true
}

func emailDomain(address string) string {
	_, domain, ok := strings.Cut(address, "@")
	if !ok || domain == "" {
		return "mycloud.local"
	}
	return domain
}

func buildMessage(from, to string, message Email, messageIDDomain string) string {
	subject := mime.QEncoding.Encode("UTF-8", message.Subject)
	messageID := message.MessageID
	if !strings.HasPrefix(messageID, "<") {
		if messageIDDomain == "" {
			messageIDDomain = "mycloud.local"
		}
		messageID = "<" + messageID + "@" + messageIDDomain + ">"
	}
	body := strings.ReplaceAll(message.Body, "\r\n", "\n")
	body = strings.ReplaceAll(body, "\r", "\n")
	body = strings.ReplaceAll(body, "\n", "\r\n")
	if !strings.HasSuffix(body, "\r\n") {
		body += "\r\n"
	}
	var builder strings.Builder
	builder.WriteString("From: " + from + "\r\n")
	builder.WriteString("To: " + to + "\r\n")
	builder.WriteString("Subject: " + subject + "\r\n")
	builder.WriteString("Date: " + time.Now().UTC().Format(time.RFC1123Z) + "\r\n")
	builder.WriteString("Message-ID: " + messageID + "\r\n")
	builder.WriteString("MIME-Version: 1.0\r\n")
	builder.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	builder.WriteString("Content-Transfer-Encoding: 8bit\r\n")
	builder.WriteString("\r\n")
	builder.WriteString(body)
	return builder.String()
}

var _ Mailer = (*SMTPMailer)(nil)

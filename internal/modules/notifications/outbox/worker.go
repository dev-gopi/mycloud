package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
)

var ErrLeaseLost = errors.New("outbox event lease was lost")

type Cipher interface {
	KeyID() string
	Decrypt(ciphertext, associatedData []byte) ([]byte, error)
}

type WorkerConfig struct {
	WorkerID          string
	PublicAppURL      string
	BatchSize         int
	PollInterval      time.Duration
	LeaseDuration     time.Duration
	BaseRetryDelay    time.Duration
	MaximumRetryDelay time.Duration
}

type Worker struct {
	store  Store
	cipher Cipher
	mailer Mailer
	logger *slog.Logger
	cfg    WorkerConfig
}

func NewWorker(store Store, cipher Cipher, mailer Mailer, logger *slog.Logger, cfg WorkerConfig) (*Worker, error) {
	if store == nil || cipher == nil || mailer == nil {
		return nil, errors.New("outbox worker requires a store, cipher and mailer")
	}
	cfg.WorkerID = strings.TrimSpace(cfg.WorkerID)
	if cfg.WorkerID == "" || len(cfg.WorkerID) > 128 {
		return nil, errors.New("outbox worker ID is required and must be at most 128 characters")
	}
	parsedURL, err := url.Parse(strings.TrimSpace(cfg.PublicAppURL))
	if err != nil || !parsedURL.IsAbs() || parsedURL.Host == "" || parsedURL.User != nil || parsedURL.RawQuery != "" || parsedURL.Fragment != "" {
		return nil, errors.New("public application URL must be an absolute base URL without query or fragment")
	}
	if parsedURL.Scheme != "https" && !(parsedURL.Scheme == "http" && isLoopbackHost(parsedURL.Hostname())) {
		return nil, errors.New("public application URL must use HTTPS, except for loopback development")
	}
	if cfg.BatchSize < 1 || cfg.BatchSize > 100 {
		return nil, errors.New("outbox batch size must be between 1 and 100")
	}
	if cfg.PollInterval < 100*time.Millisecond || cfg.PollInterval > time.Minute {
		return nil, errors.New("outbox poll interval must be between 100ms and 1m")
	}
	if cfg.LeaseDuration < 10*time.Second {
		return nil, errors.New("outbox lease duration must be at least 10s")
	}
	if cfg.BaseRetryDelay < time.Second {
		return nil, errors.New("outbox base retry delay must be at least 1s")
	}
	if cfg.MaximumRetryDelay < cfg.BaseRetryDelay {
		return nil, errors.New("maximum retry delay must not be less than base retry delay")
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Worker{store: store, cipher: cipher, mailer: mailer, logger: logger, cfg: cfg}, nil
}

func (w *Worker) Run(ctx context.Context) error {
	if w == nil {
		return errors.New("outbox worker is not configured")
	}
	ticker := time.NewTicker(w.cfg.PollInterval)
	defer ticker.Stop()
	for {
		if _, err := w.ProcessBatch(ctx); err != nil && !errors.Is(err, context.Canceled) {
			w.logger.ErrorContext(ctx, "outbox_batch_failed", slog.Any("error", err))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (w *Worker) ProcessBatch(ctx context.Context) (int, error) {
	if w == nil || w.store == nil {
		return 0, errors.New("outbox worker is not configured")
	}
	events, err := w.store.Claim(ctx, w.cfg.WorkerID, w.cfg.BatchSize, w.cfg.LeaseDuration)
	if err != nil {
		return 0, err
	}
	processed := 0
	for _, event := range events {
		if err := ctx.Err(); err != nil {
			return processed, err
		}
		if err := w.process(ctx, event); err != nil {
			permanent := isPermanent(err)
			retryAfter := w.retryDelay(event.AttemptCount)
			if markErr := w.store.MarkFailed(ctx, event.ID, w.cfg.WorkerID, err.Error(), retryAfter, permanent); markErr != nil {
				return processed, fmt.Errorf("record outbox delivery failure for %s: %w", event.ID, markErr)
			}
			w.logger.WarnContext(ctx, "outbox_event_delivery_failed",
				slog.String("event_id", event.ID),
				slog.Int("attempt", event.AttemptCount),
				slog.Bool("permanent", permanent),
				slog.Any("error", err),
			)
		} else {
			w.logger.InfoContext(ctx, "outbox_event_processed", slog.String("event_id", event.ID), slog.String("event_type", event.EventType))
		}
		processed++
	}
	return processed, nil
}

func (w *Worker) process(ctx context.Context, event Event) error {
	if event.AggregateType != "organization_invitation" || (event.EventType != InvitationCreated && event.EventType != InvitationResent) {
		return permanentError{err: errors.New("unsupported_outbox_event")}
	}
	if event.SecretKeyID == "" || event.SecretKeyID != w.cipher.KeyID() {
		// Key configuration drift is operational and may be corrected before
		// the retry limit. Keep the encrypted secret instead of dead-lettering
		// and clearing it on the first attempt.
		return errors.New("outbox_encryption_key_unavailable")
	}
	if len(event.SecretCiphertext) < 28 {
		return permanentError{err: errors.New("outbox_secret_missing_or_invalid")}
	}
	var payload InvitationPayload
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		return permanentError{err: errors.New("outbox_payload_invalid")}
	}
	if !tenancy.IsUUID(payload.InvitationID) || !tenancy.IsUUID(payload.OrganizationID) || payload.InvitationID != event.AggregateID {
		return permanentError{err: errors.New("outbox_payload_identity_invalid")}
	}
	email, err := tenancy.NormalizeInvitationEmail(payload.RecipientEmail)
	if err != nil || email != payload.RecipientEmail || strings.TrimSpace(payload.RoleKey) == "" {
		return permanentError{err: errors.New("outbox_payload_fields_invalid")}
	}

	aad := []byte("mycloud:organization-invitation:v1:" + payload.OrganizationID + ":" + email + ":" + payload.RoleKey)
	plaintext, err := w.cipher.Decrypt(event.SecretCiphertext, aad)
	if err != nil {
		return permanentError{err: fmt.Errorf("decrypt invitation delivery secret: %w", err)}
	}
	defer zeroBytes(plaintext)
	token := string(plaintext)
	tokenHash, err := tenancy.HashInvitationToken(token)
	if err != nil {
		return permanentError{err: errors.New("decrypted invitation token is invalid")}
	}

	current, err := w.store.IsCurrentInvitation(ctx, payload.InvitationID, payload.OrganizationID, email, tokenHash)
	if err != nil {
		return fmt.Errorf("check invitation before delivery: %w", err)
	}
	if !current {
		if err := w.store.MarkSkipped(ctx, event.ID, w.cfg.WorkerID, "invitation_no_longer_current"); err != nil {
			return fmt.Errorf("skip obsolete invitation event: %w", err)
		}
		return nil
	}

	// Put the bearer-like one-time token in the URL fragment. Browsers do not
	// send fragments in HTTP requests or Referer headers; the frontend reads
	// the fragment and POSTs the token to the authenticated acceptance API.
	acceptURL := strings.TrimRight(w.cfg.PublicAppURL, "/") + "/invitations/accept#token=" + url.QueryEscape(token)
	organizationName := sanitizeEmailText(payload.OrganizationName)
	if organizationName == "" {
		organizationName = "a MyCloud organization"
	}
	subject := "Invitation to join " + organizationName + " on MyCloud"
	body := fmt.Sprintf(
		"Hello,\r\n\r\nYou have been invited to join %s on MyCloud.\r\n\r\nRole: %s\r\n\r\nAccept your invitation using this link:\r\n%s\r\n\r\nThis invitation expires at %s (UTC). You must sign in with the verified email address that received this message.\r\n\r\nIf you were not expecting this invitation, you can ignore this message.\r\n",
		organizationName,
		payload.RoleKey,
		acceptURL,
		payload.ExpiresAt.UTC().Format(time.RFC3339),
	)
	if err := w.mailer.Send(ctx, Email{To: email, Subject: subject, Body: body, MessageID: event.ID}); err != nil {
		return fmt.Errorf("send invitation email: %w", err)
	}
	if err := w.store.MarkDelivered(ctx, event.ID, w.cfg.WorkerID); err != nil {
		return fmt.Errorf("mark invitation email delivered: %w", err)
	}
	return nil
}

func (w *Worker) retryDelay(attempt int) time.Duration {
	delay := w.cfg.BaseRetryDelay
	for i := 1; i < attempt && delay < w.cfg.MaximumRetryDelay; i++ {
		delay *= 2
		if delay > w.cfg.MaximumRetryDelay {
			delay = w.cfg.MaximumRetryDelay
		}
	}
	return delay
}

type permanentError struct{ err error }

func (e permanentError) Error() string { return e.err.Error() }
func (e permanentError) Unwrap() error { return e.err }

func isPermanent(err error) bool {
	var target permanentError
	return errors.As(err, &target)
}

func sanitizeEmailText(value string) string {
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\u2028' || r == '\u2029' || (r < 0x20 && r != '\t') || r == 0x7f {
			return ' '
		}
		return r
	}, strings.TrimSpace(value))
}

func zeroBytes(value []byte) {
	for i := range value {
		value[i] = 0
	}
}

func isLoopbackHost(host string) bool {
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

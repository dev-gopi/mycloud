package outbox

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/your-org/mycloud/internal/modules/tenancy"
	"github.com/your-org/mycloud/internal/platform/secretbox"
)

type fakeStore struct {
	events       []Event
	current      bool
	claimed      bool
	delivered    string
	skipped      string
	failed       string
	permanent    bool
	retryAfter   time.Duration
	isCurrentErr error
}

func (s *fakeStore) Claim(context.Context, string, int, time.Duration) ([]Event, error) {
	if s.claimed {
		return nil, nil
	}
	s.claimed = true
	return s.events, nil
}
func (s *fakeStore) IsCurrentInvitation(context.Context, string, string, string, []byte) (bool, error) {
	return s.current, s.isCurrentErr
}
func (s *fakeStore) MarkDelivered(_ context.Context, eventID, _ string) error {
	s.delivered = eventID
	return nil
}
func (s *fakeStore) MarkSkipped(_ context.Context, eventID, _, _ string) error {
	s.skipped = eventID
	return nil
}
func (s *fakeStore) MarkFailed(_ context.Context, eventID, _ string, _ string, retry time.Duration, permanent bool) error {
	s.failed = eventID
	s.retryAfter = retry
	s.permanent = permanent
	return nil
}

type fakeMailer struct {
	messages []Email
	err      error
}

func (m *fakeMailer) Send(_ context.Context, email Email) error {
	m.messages = append(m.messages, email)
	return m.err
}

func newWorkerFixture(t *testing.T, current bool) (*Worker, *fakeStore, *fakeMailer, string) {
	t.Helper()
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 7)
	}
	cipher, err := secretbox.NewAESGCM(key, "test-v1")
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := tenancy.GenerateInvitationToken()
	if err != nil {
		t.Fatal(err)
	}
	invitationID := "ff1ea150-8887-4532-9147-608cfbde7e2c"
	organizationID := "383b9c69-8a03-4221-aaec-775b163a2335"
	email := "invitee@example.test"
	role := "member"
	aad := []byte("mycloud:organization-invitation:v1:" + organizationID + ":" + email + ":" + role)
	ciphertext, err := cipher.Encrypt([]byte(token), aad)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(InvitationPayload{
		InvitationID: invitationID, OrganizationID: organizationID,
		OrganizationName: "Example Organization", RecipientEmail: email,
		RoleKey: role, ExpiresAt: time.Now().UTC().Add(24 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	store := &fakeStore{events: []Event{{
		ID: invitationID, EventType: InvitationCreated, AggregateType: "organization_invitation",
		AggregateID: invitationID, Payload: payload, SecretCiphertext: ciphertext,
		SecretKeyID: cipher.KeyID(), AttemptCount: 1, MaxAttempts: 12,
	}}, current: current}
	mailer := &fakeMailer{}
	worker, err := NewWorker(store, cipher, mailer, slog.New(slog.NewTextHandler(io.Discard, nil)), WorkerConfig{
		WorkerID: "worker-test", PublicAppURL: "http://127.0.0.1:5173",
		BatchSize: 10, PollInterval: time.Second, LeaseDuration: time.Minute,
		BaseRetryDelay: 5 * time.Second, MaximumRetryDelay: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	return worker, store, mailer, token
}

func TestWorkerDeliversCurrentInvitation(t *testing.T) {
	worker, store, mailer, token := newWorkerFixture(t, true)
	count, err := worker.ProcessBatch(context.Background())
	if err != nil {
		t.Fatalf("ProcessBatch() error = %v", err)
	}
	if count != 1 || store.delivered == "" || len(mailer.messages) != 1 {
		t.Fatalf("unexpected delivery result: count=%d delivered=%q messages=%d", count, store.delivered, len(mailer.messages))
	}
	if mailer.messages[0].To != "invitee@example.test" || !strings.Contains(mailer.messages[0].Body, token) {
		t.Fatalf("email does not contain expected recipient and acceptance URL: %+v", mailer.messages[0])
	}
	if !strings.Contains(mailer.messages[0].Body, "/invitations/accept#token=") {
		t.Fatalf("email missing fragment-based acceptance URL: %+v", mailer.messages[0])
	}
	if strings.Contains(mailer.messages[0].Body, "/invitations/accept?token=") {
		t.Fatal("invitation token must not be placed in the URL query string")
	}
}

func TestWorkerSkipsSupersededInvitation(t *testing.T) {
	worker, store, mailer, _ := newWorkerFixture(t, false)
	count, err := worker.ProcessBatch(context.Background())
	if err != nil {
		t.Fatalf("ProcessBatch() error = %v", err)
	}
	if count != 1 || store.skipped == "" || len(mailer.messages) != 0 {
		t.Fatalf("obsolete invitation should be skipped: count=%d skipped=%q messages=%d", count, store.skipped, len(mailer.messages))
	}
}

func TestWorkerRetriesTransientSMTPFailure(t *testing.T) {
	worker, store, mailer, _ := newWorkerFixture(t, true)
	mailer.err = context.DeadlineExceeded
	count, err := worker.ProcessBatch(context.Background())
	if err != nil {
		t.Fatalf("ProcessBatch() error = %v", err)
	}
	if count != 1 || store.failed == "" || store.permanent || store.retryAfter != 5*time.Second {
		t.Fatalf("unexpected retry state: count=%d failed=%q permanent=%v retry=%s", count, store.failed, store.permanent, store.retryAfter)
	}
}

func TestWorkerRetriesUnknownKeyWithoutImmediatelyDiscardingSecret(t *testing.T) {
	worker, store, _, _ := newWorkerFixture(t, true)
	store.events[0].SecretKeyID = "retired-key"
	count, err := worker.ProcessBatch(context.Background())
	if err != nil {
		t.Fatalf("ProcessBatch() error = %v", err)
	}
	if count != 1 || store.failed == "" || store.permanent {
		t.Fatalf("unknown key should be retried while preserving ciphertext: count=%d failed=%q permanent=%v", count, store.failed, store.permanent)
	}
}

func TestRetryDelayCapsAtMaximum(t *testing.T) {
	worker, _, _, _ := newWorkerFixture(t, true)
	if got := worker.retryDelay(20); got != time.Hour {
		t.Fatalf("retry delay = %s, want 1h", got)
	}
}

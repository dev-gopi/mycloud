package tenancy

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dev-gopi/mycloud/internal/platform/secretbox"
)

type fakeInvitationRepository struct {
	createdParams CreateInvitationParams
	createdSecret InvitationOutboxSecret
	created       Invitation
	listPage      Page[Invitation]
	resendTarget  Invitation
	resendSecret  InvitationOutboxSecret
	resendHash    []byte
	revoked       Invitation
	accepted      InvitationAcceptance
	acceptUserID  string
	acceptEmail   string
	acceptHash    []byte
	acceptErr     error
}

func (f *fakeInvitationRepository) CreateInvitationWithOutbox(_ context.Context, params CreateInvitationParams, secret InvitationOutboxSecret) (Invitation, error) {
	f.createdParams = params
	f.createdSecret = secret
	return f.created, nil
}
func (f *fakeInvitationRepository) ListInvitations(context.Context, string, string, int, string) (Page[Invitation], error) {
	return f.listPage, nil
}
func (f *fakeInvitationRepository) GetInvitationForResend(context.Context, string, string, string) (Invitation, error) {
	return f.resendTarget, nil
}
func (f *fakeInvitationRepository) RevokeInvitation(context.Context, string, string, string) (Invitation, error) {
	return f.revoked, nil
}
func (f *fakeInvitationRepository) ResendInvitationWithOutbox(_ context.Context, _, _, _ string, tokenHash []byte, _ time.Time, secret InvitationOutboxSecret) (Invitation, error) {
	f.resendHash = append([]byte(nil), tokenHash...)
	f.resendSecret = secret
	return f.resendTarget, nil
}
func (f *fakeInvitationRepository) AcceptInvitation(_ context.Context, userID, email string, tokenHash []byte) (InvitationAcceptance, error) {
	f.acceptUserID = userID
	f.acceptEmail = email
	f.acceptHash = append([]byte(nil), tokenHash...)
	return f.accepted, f.acceptErr
}

type allowInvitationLimiter struct {
	allowed bool
	retry   time.Duration
	err     error
}

func (l allowInvitationLimiter) Allow(context.Context, string, int, time.Duration) (bool, time.Duration, error) {
	return l.allowed, l.retry, l.err
}

func TestInvitationServiceCreateEncryptsTokenAndPersistsOnlyOutboxSecret(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	cipher, err := secretbox.NewAESGCM(key, "test-v1")
	if err != nil {
		t.Fatal(err)
	}
	orgID := "292906f7-d3f4-4a29-88a2-702663486162"
	actorID := "f1a9c44a-bd09-4c31-b58d-809ac6c55c5b"
	repo := &fakeInvitationRepository{created: Invitation{
		ID: "a5306326-8ea0-4463-be50-df663301e025", OrganizationID: orgID,
		Email: "member@example.com", RoleKey: "member", Status: "pending",
	}}
	service := NewInvitationService(repo, allowInvitationLimiter{allowed: true}, cipher)

	result, err := service.Create(context.Background(), actorID, orgID, " Member@Example.COM ", " MEMBER ")
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if result.DeliveryStatus != "queued" {
		t.Fatalf("delivery status = %q, want queued", result.DeliveryStatus)
	}
	if repo.createdParams.Email != "member@example.com" || repo.createdParams.RoleKey != "member" {
		t.Fatalf("repository received unnormalized invitation values: %+v", repo.createdParams)
	}
	if len(repo.createdParams.TokenHash) != InvitationTokenHashBytes {
		t.Fatalf("token hash length = %d", len(repo.createdParams.TokenHash))
	}
	if repo.createdSecret.KeyID != "test-v1" || len(repo.createdSecret.Ciphertext) < 28 {
		t.Fatalf("invalid outbox secret metadata: %+v", repo.createdSecret)
	}
	if result.Invitation.ID == "" {
		t.Fatal("expected invitation metadata in result")
	}

	aad := []byte("mycloud:organization-invitation:v1:" + orgID + ":member@example.com:member")
	plaintext, err := cipher.Decrypt(repo.createdSecret.Ciphertext, aad)
	if err != nil {
		t.Fatalf("decrypt captured outbox token: %v", err)
	}
	storedHash, err := HashInvitationToken(string(plaintext))
	if err != nil {
		t.Fatalf("validate decrypted token: %v", err)
	}
	if string(storedHash) != string(repo.createdParams.TokenHash) {
		t.Fatal("decrypted outbox token does not match persisted token hash")
	}
}

func TestInvitationServiceAcceptsSecurityAuditorRole(t *testing.T) {
	key := make([]byte, 32)
	cipher, err := secretbox.NewAESGCM(key, "test-v1")
	if err != nil {
		t.Fatal(err)
	}
	orgID := "292906f7-d3f4-4a29-88a2-702663486162"
	actorID := "f1a9c44a-bd09-4c31-b58d-809ac6c55c5b"
	repo := &fakeInvitationRepository{created: Invitation{
		ID: "a5306326-8ea0-4463-be50-df663301e025", OrganizationID: orgID,
		Email: "auditor@example.com", RoleKey: "security_auditor", Status: "pending",
	}}
	service := NewInvitationService(repo, allowInvitationLimiter{allowed: true}, cipher)

	_, err = service.Create(context.Background(), actorID, orgID, "auditor@example.com", "security_auditor")
	if err != nil {
		t.Fatalf("Create(security_auditor) error = %v", err)
	}
	if repo.createdParams.RoleKey != "security_auditor" {
		t.Fatalf("repository role = %q, want security_auditor", repo.createdParams.RoleKey)
	}
}

func TestInvitationServiceRejectsInvalidTargetRole(t *testing.T) {
	key := make([]byte, 32)
	cipher, err := secretbox.NewAESGCM(key, "test-v1")
	if err != nil {
		t.Fatal(err)
	}
	service := NewInvitationService(&fakeInvitationRepository{}, allowInvitationLimiter{allowed: true}, cipher)
	_, err = service.Create(context.Background(), "f1a9c44a-bd09-4c31-b58d-809ac6c55c5b", "292906f7-d3f4-4a29-88a2-702663486162", "member@example.com", "owner")
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("error = %v, want ErrInvalidInput", err)
	}
}

func TestInvitationServiceReturnsRetryAfterWhenRateLimited(t *testing.T) {
	key := make([]byte, 32)
	cipher, err := secretbox.NewAESGCM(key, "test-v1")
	if err != nil {
		t.Fatal(err)
	}
	retry := 30 * time.Second
	service := NewInvitationService(&fakeInvitationRepository{}, allowInvitationLimiter{allowed: false, retry: retry}, cipher)
	_, err = service.List(context.Background(), "f1a9c44a-bd09-4c31-b58d-809ac6c55c5b", "292906f7-d3f4-4a29-88a2-702663486162", 20, "")
	var rateErr *RateLimitError
	if !errors.As(err, &rateErr) || rateErr.RetryAfter != retry {
		t.Fatalf("error = %#v, want RateLimitError with retry %s", err, retry)
	}
}

func TestInvitationServiceResendUsesCurrentInvitationMetadata(t *testing.T) {
	key := make([]byte, 32)
	cipher, err := secretbox.NewAESGCM(key, "test-v1")
	if err != nil {
		t.Fatal(err)
	}
	orgID := "292906f7-d3f4-4a29-88a2-702663486162"
	invitationID := "a5306326-8ea0-4463-be50-df663301e025"
	repo := &fakeInvitationRepository{resendTarget: Invitation{
		ID: invitationID, OrganizationID: orgID, Email: "member@example.com",
		RoleKey: "member", Status: "pending",
	}}
	service := NewInvitationService(repo, allowInvitationLimiter{allowed: true}, cipher)
	result, err := service.Resend(context.Background(), "f1a9c44a-bd09-4c31-b58d-809ac6c55c5b", orgID, invitationID)
	if err != nil {
		t.Fatalf("Resend() error = %v", err)
	}
	if result.DeliveryStatus != "queued" || len(repo.resendHash) != InvitationTokenHashBytes {
		t.Fatalf("unexpected resend result: %+v", result)
	}
	aad := []byte("mycloud:organization-invitation:v1:" + orgID + ":member@example.com:member")
	plaintext, err := cipher.Decrypt(repo.resendSecret.Ciphertext, aad)
	if err != nil {
		t.Fatalf("decrypt resend token: %v", err)
	}
	gotHash, err := HashInvitationToken(string(plaintext))
	if err != nil {
		t.Fatal(err)
	}
	if string(gotHash) != string(repo.resendHash) {
		t.Fatal("resend ciphertext does not match rotated token hash")
	}
}

func TestInvitationServiceAcceptRequiresVerifiedEmail(t *testing.T) {
	key := make([]byte, 32)
	cipher, err := secretbox.NewAESGCM(key, "test-v1")
	if err != nil {
		t.Fatal(err)
	}
	repo := &fakeInvitationRepository{}
	service := NewInvitationService(repo, allowInvitationLimiter{allowed: true}, cipher)
	_, err = service.Accept(context.Background(), "f1a9c44a-bd09-4c31-b58d-809ac6c55c5b", "member@example.com", false, "not-a-token")
	if !errors.Is(err, ErrEmailNotVerified) {
		t.Fatalf("error = %v, want ErrEmailNotVerified", err)
	}
	if repo.acceptUserID != "" {
		t.Fatal("repository must not be called for an unverified email")
	}
}

func TestInvitationServiceAcceptHashesTokenAndNormalizesEmail(t *testing.T) {
	key := make([]byte, 32)
	cipher, err := secretbox.NewAESGCM(key, "test-v1")
	if err != nil {
		t.Fatal(err)
	}
	token, expectedHash, err := GenerateInvitationToken()
	if err != nil {
		t.Fatal(err)
	}
	repo := &fakeInvitationRepository{accepted: InvitationAcceptance{InvitationID: "a5306326-8ea0-4463-be50-df663301e025", Membership: "active"}}
	service := NewInvitationService(repo, allowInvitationLimiter{allowed: true}, cipher)
	result, err := service.Accept(context.Background(), "f1a9c44a-bd09-4c31-b58d-809ac6c55c5b", " Member@Example.COM ", true, token)
	if err != nil {
		t.Fatalf("Accept() error = %v", err)
	}
	if result.Membership != "active" {
		t.Fatalf("membership status = %q, want active", result.Membership)
	}
	if repo.acceptEmail != "member@example.com" {
		t.Fatalf("repository email = %q, want normalized email", repo.acceptEmail)
	}
	if string(repo.acceptHash) != string(expectedHash) {
		t.Fatal("repository did not receive the expected SHA-256 token hash")
	}
}

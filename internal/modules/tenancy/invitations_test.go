package tenancy

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestGenerateAndHashInvitationToken(t *testing.T) {
	token, storedHash, err := GenerateInvitationToken()
	if err != nil {
		t.Fatalf("GenerateInvitationToken() error = %v", err)
	}
	if len(storedHash) != InvitationTokenHashBytes {
		t.Fatalf("hash length = %d, want %d", len(storedHash), InvitationTokenHashBytes)
	}

	decodedHash, err := HashInvitationToken(token)
	if err != nil {
		t.Fatalf("HashInvitationToken() error = %v", err)
	}
	if !bytes.Equal(storedHash, decodedHash) {
		t.Fatal("generated token hash does not match recomputed hash")
	}
	if strings.ContainsAny(token, "+/=\r\n") {
		t.Fatalf("token is not canonical URL-safe base64: %q", token)
	}
}

func TestGeneratedInvitationTokensAreUnique(t *testing.T) {
	first, _, err := GenerateInvitationToken()
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := GenerateInvitationToken()
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("two generated invitation tokens unexpectedly matched")
	}
}

func TestHashInvitationTokenRejectsInvalidTokens(t *testing.T) {
	cases := []string{
		"",
		"short",
		strings.Repeat("a", 42),
		strings.Repeat("a", 44),
		"not/a/token",
		"a token with spaces",
	}
	for _, token := range cases {
		t.Run(token, func(t *testing.T) {
			if _, err := HashInvitationToken(token); err == nil {
				t.Fatalf("HashInvitationToken(%q) unexpectedly succeeded", token)
			}
		})
	}
}

func TestNormalizeInvitationEmail(t *testing.T) {
	got, err := NormalizeInvitationEmail("  Dev.User@Example.COM  ")
	if err != nil {
		t.Fatalf("NormalizeInvitationEmail() error = %v", err)
	}
	if got != "dev.user@example.com" {
		t.Fatalf("normalized email = %q", got)
	}
}

func TestNormalizeInvitationEmailRejectsInvalidAddresses(t *testing.T) {
	cases := []string{
		"",
		"not-an-email",
		"a@example.com\r\nBcc: victim@example.com",
		"Display Name <user@example.com>",
		"user @example.com",
		strings.Repeat("a", 250) + "@example.com",
	}
	for _, email := range cases {
		t.Run(email, func(t *testing.T) {
			if _, err := NormalizeInvitationEmail(email); err == nil {
				t.Fatalf("NormalizeInvitationEmail(%q) unexpectedly succeeded", email)
			}
		})
	}
}

func TestCanGrantInvitationRole(t *testing.T) {
	cases := []struct {
		name       string
		actorRoles map[string]struct{}
		target     string
		want       bool
	}{
		{"owner can grant admin", map[string]struct{}{"owner": {}}, "admin", true},
		{"owner can grant member", map[string]struct{}{"owner": {}}, "member", true},
		{"owner can grant billing admin", map[string]struct{}{"owner": {}}, "billing_admin", true},
		{"owner can grant security auditor", map[string]struct{}{"owner": {}}, "security_auditor", true},
		{"owner cannot invite another owner", map[string]struct{}{"owner": {}}, "owner", false},
		{"admin can grant member", map[string]struct{}{"admin": {}}, "member", true},
		{"admin can grant billing admin", map[string]struct{}{"admin": {}}, "billing_admin", true},
		{"admin cannot grant security auditor", map[string]struct{}{"admin": {}}, "security_auditor", false},
		{"admin cannot grant admin", map[string]struct{}{"admin": {}}, "admin", false},
		{"member cannot invite", map[string]struct{}{"member": {}}, "member", false},
		{"viewer cannot invite", map[string]struct{}{"viewer": {}}, "member", false},
		{"owner role takes precedence", map[string]struct{}{"owner": {}, "admin": {}}, "admin", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := canGrantInvitationRole(tc.actorRoles, tc.target); got != tc.want {
				t.Fatalf("canGrantInvitationRole() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestValidateCreateInvitationParams(t *testing.T) {
	now := time.Date(2026, time.December, 3, 12, 0, 0, 0, time.UTC)
	tokenHash := bytes.Repeat([]byte{0x42}, InvitationTokenHashBytes)
	params := CreateInvitationParams{
		OrganizationID:  "292906f7-d3f4-4a29-88a2-702663486162",
		InvitedByUserID: "f1a9c44a-bd09-4c31-b58d-809ac6c55c5b",
		Email:           "New.Member@Example.com",
		RoleKey:         "member",
		TokenHash:       tokenHash,
		ExpiresAt:       now.Add(DefaultInvitationTTL),
	}

	got, err := validateCreateInvitationParams(params, now)
	if err != nil {
		t.Fatalf("validateCreateInvitationParams() error = %v", err)
	}
	if got.Email != "new.member@example.com" {
		t.Fatalf("email = %q", got.Email)
	}
	if got.RoleKey != "member" {
		t.Fatalf("role key = %q", got.RoleKey)
	}
	if len(got.TokenHash) != InvitationTokenHashBytes {
		t.Fatalf("token hash length = %d", len(got.TokenHash))
	}

	params.RoleKey = "security_auditor"
	if _, err := validateCreateInvitationParams(params, now); err != nil {
		t.Fatalf("security_auditor invitation role should validate: %v", err)
	}
}

func TestValidateCreateInvitationParamsRejectsUnsafeValues(t *testing.T) {
	now := time.Now().UTC()
	base := CreateInvitationParams{
		OrganizationID:  "292906f7-d3f4-4a29-88a2-702663486162",
		InvitedByUserID: "f1a9c44a-bd09-4c31-b58d-809ac6c55c5b",
		Email:           "new.member@example.com",
		RoleKey:         "member",
		TokenHash:       bytes.Repeat([]byte{0x42}, InvitationTokenHashBytes),
		ExpiresAt:       now.Add(DefaultInvitationTTL),
	}

	cases := []struct {
		name   string
		mutate func(*CreateInvitationParams)
	}{
		{"invalid organization UUID", func(p *CreateInvitationParams) { p.OrganizationID = "bad" }},
		{"invalid inviter UUID", func(p *CreateInvitationParams) { p.InvitedByUserID = "bad" }},
		{"owner role is not invitational", func(p *CreateInvitationParams) { p.RoleKey = "owner" }},
		{"unsupported role", func(p *CreateInvitationParams) { p.RoleKey = "root" }},
		{"short token hash", func(p *CreateInvitationParams) { p.TokenHash = []byte("short") }},
		{"expired invitation", func(p *CreateInvitationParams) { p.ExpiresAt = now.Add(-time.Minute) }},
		{"excessive invitation lifetime", func(p *CreateInvitationParams) {
			p.ExpiresAt = now.Add(MaxInvitationTTL + invitationExpiryClockSkew + time.Second)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			params := base
			params.TokenHash = append([]byte(nil), base.TokenHash...)
			tc.mutate(&params)
			if _, err := validateCreateInvitationParams(params, now); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

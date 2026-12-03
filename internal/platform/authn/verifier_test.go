package authn

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"testing"
	"time"

	"github.com/MicahParks/keyfunc/v3"
	"github.com/golang-jwt/jwt/v5"
)

const (
	testIssuer   = "https://identity.example.test/realms/mycloud"
	testAudience = "mycloud-api"
	testClient   = "mycloud-web"
)

func newTestVerifier(t *testing.T) (*Verifier, *rsa.PrivateKey) {
	t.Helper()
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}

	publicKey := privateKey.PublicKey
	jwk := map[string]string{
		"kty": "RSA",
		"kid": "test-signing-key",
		"use": "sig",
		"alg": "RS256",
		"n":   base64.RawURLEncoding.EncodeToString(publicKey.N.Bytes()),
		"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(publicKey.E)).Bytes()),
	}
	jwkSet, err := json.Marshal(map[string]any{"keys": []any{jwk}})
	if err != nil {
		t.Fatalf("marshal JWK set: %v", err)
	}
	keys, err := keyfunc.NewJWKSetJSON(jwkSet)
	if err != nil {
		t.Fatalf("create keyfunc: %v", err)
	}

	return &Verifier{
		issuer:        testIssuer,
		audience:      testAudience,
		allowedClient: map[string]struct{}{testClient: {}},
		keys:          keys,
	}, privateKey
}

func signAccessToken(t *testing.T, key *rsa.PrivateKey, issuer, audience, client, tokenType string, expiresAt time.Time) string {
	t.Helper()
	claims := accessTokenClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    issuer,
			Subject:   "user-123",
			Audience:  jwt.ClaimStrings{audience},
			ExpiresAt: jwt.NewNumericDate(expiresAt),
			IssuedAt:  jwt.NewNumericDate(time.Now().Add(-time.Minute)),
		},
		TokenType:         tokenType,
		AuthorizedParty:   client,
		Email:             "user@example.test",
		EmailVerified:     true,
		PreferredUsername: "developer",
	}
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = "test-signing-key"
	signed, err := token.SignedString(key)
	if err != nil {
		t.Fatalf("sign test access token: %v", err)
	}
	return signed
}

func TestVerifierAcceptsValidAccessToken(t *testing.T) {
	verifier, key := newTestVerifier(t)
	signed := signAccessToken(t, key, testIssuer, testAudience, testClient, "Bearer", time.Now().Add(time.Minute))

	principal, err := verifier.Verify(context.Background(), signed)
	if err != nil {
		t.Fatalf("Verify() error = %v", err)
	}
	if principal.Subject != "user-123" {
		t.Fatalf("subject = %q, want user-123", principal.Subject)
	}
	if principal.Email != "user@example.test" {
		t.Fatalf("email = %q", principal.Email)
	}
}

func TestVerifierRejectsInvalidClaims(t *testing.T) {
	tests := []struct {
		name     string
		issuer   string
		audience string
		client   string
		typ      string
		expires  time.Time
	}{
		{name: "wrong issuer", issuer: "https://evil.example.test", audience: testAudience, client: testClient, typ: "Bearer", expires: time.Now().Add(time.Minute)},
		{name: "wrong audience", issuer: testIssuer, audience: "another-api", client: testClient, typ: "Bearer", expires: time.Now().Add(time.Minute)},
		{name: "untrusted client", issuer: testIssuer, audience: testAudience, client: "unknown-client", typ: "Bearer", expires: time.Now().Add(time.Minute)},
		{name: "ID token", issuer: testIssuer, audience: testAudience, client: testClient, typ: "ID", expires: time.Now().Add(time.Minute)},
		{name: "expired", issuer: testIssuer, audience: testAudience, client: testClient, typ: "Bearer", expires: time.Now().Add(-time.Minute)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			verifier, key := newTestVerifier(t)
			signed := signAccessToken(t, key, tt.issuer, tt.audience, tt.client, tt.typ, tt.expires)
			if _, err := verifier.Verify(context.Background(), signed); err == nil {
				t.Fatal("Verify() expected an error")
			}
		})
	}
}

func TestVerifierRejectsWrongAlgorithm(t *testing.T) {
	verifier, _ := newTestVerifier(t)
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss": testIssuer,
		"sub": "user-123",
		"aud": testAudience,
		"exp": time.Now().Add(time.Minute).Unix(),
		"typ": "Bearer",
		"azp": testClient,
	})
	signed, err := token.SignedString([]byte("not-a-real-key"))
	if err != nil {
		t.Fatalf("sign HMAC token: %v", err)
	}
	if _, err := verifier.Verify(context.Background(), signed); err == nil {
		t.Fatal("Verify() accepted an unexpected signing algorithm")
	}
}

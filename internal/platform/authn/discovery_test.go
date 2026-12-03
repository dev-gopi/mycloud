package authn

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNewVerifierRejectsDiscoveryIssuerMismatch(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/realms/mycloud/.well-known/openid-configuration" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"issuer":"http://wrong-issuer/realms/mycloud","jwks_uri":%q}`, server.URL+"/keys")
	}))
	defer server.Close()

	_, err := NewVerifier(context.Background(), Config{
		IssuerURL:        server.URL + "/realms/mycloud",
		Audience:         testAudience,
		AllowedClientIDs: []string{testClient},
		AllowHTTP:        true,
	})
	if err == nil {
		t.Fatal("expected discovery issuer mismatch")
	}
}

func TestValidateEndpointURLRequiresHTTPSOutsideDevelopment(t *testing.T) {
	if _, err := validateEndpointURL("http://identity.example.test/realms/mycloud", false); err == nil {
		t.Fatal("expected HTTP URL to be rejected")
	}
	if _, err := validateEndpointURL("https://identity.example.test/realms/mycloud", false); err != nil {
		t.Fatalf("HTTPS URL rejected: %v", err)
	}
}

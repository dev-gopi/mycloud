package console

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConfigHandlerExposesOnlyPublicConsoleSettings(t *testing.T) {
	t.Setenv("OIDC_ISSUER_URL", "http://127.0.0.1:18081/realms/mycloud")
	t.Setenv("OIDC_CLIENT_ID", "mycloud-web")
	t.Setenv("PROVISIONING_ENABLE_MOCK", "true")
	t.Setenv("INVITATION_ENCRYPTION_KEY", "must-not-leak")
	t.Setenv("DATABASE_URL", "must-not-leak-either")

	recorder := httptest.NewRecorder()
	ConfigHandler()(recorder, httptest.NewRequest("GET", "/console-config.json", nil))
	if recorder.Code != 200 {
		t.Fatalf("unexpected status: %d", recorder.Code)
	}
	var cfg map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["issuer"] != "http://127.0.0.1:18081/realms/mycloud" || cfg["client_id"] != "mycloud-web" || cfg["api_base"] != "/api/v1" || cfg["provisioning_mode"] != "mock" {
		t.Fatalf("unexpected public config: %#v", cfg)
	}
	if strings.Contains(recorder.Body.String(), "must-not-leak") || cfg["DATABASE_URL"] != nil {
		t.Fatal("console config leaked a server-side secret")
	}
	if recorder.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("console config must not be cached")
	}
}

func TestIndexAndAssetsAreEmbedded(t *testing.T) {
	index := httptest.NewRecorder()
	IndexHandler()(index, httptest.NewRequest("GET", "/", nil))
	if index.Code != 200 || !strings.Contains(index.Body.String(), "/assets/console.js") {
		t.Fatalf("console index not served: status=%d", index.Code)
	}
	if index.Header().Get("Content-Security-Policy") == "" || index.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("expected console security headers")
	}

	assets := httptest.NewRecorder()
	AssetsHandler().ServeHTTP(assets, httptest.NewRequest("GET", "/assets/console.js", nil))
	if assets.Code != 200 || !strings.Contains(assets.Body.String(), "authorization_endpoint") {
		t.Fatalf("console JavaScript asset not served: status=%d", assets.Code)
	}
	for _, expected := range []string{"IAM policies", "Effective access simulator", "/iam/evaluate", "/iam/policies/catalog", "iam-policy-attach", "iam-policy-project", "Operations", "/operations", "Retry cleanup", "Attempt history"} {
		if !strings.Contains(assets.Body.String(), expected) {
			t.Errorf("console JavaScript does not contain %q", expected)
		}
	}
}

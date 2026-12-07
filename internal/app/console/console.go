package console

import (
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strings"
)

//go:embed assets/*
var embedded embed.FS

type publicConfig struct {
	Issuer           string `json:"issuer"`
	ClientID         string `json:"client_id"`
	APIBase          string `json:"api_base"`
	AppName          string `json:"app_name"`
	ProvisioningMode string `json:"provisioning_mode"`
}

// IndexHandler serves the single-page control-plane console. API authorization
// remains enforced by the API middleware; the console itself contains no
// privileged credentials or server-side session state.
func IndexHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		setSecurityHeaders(w)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		issuer := strings.TrimRight(strings.TrimSpace(os.Getenv("OIDC_ISSUER_URL")), "/")
		connectOrigin := "'self'"
		if parsed, err := url.Parse(issuer); err == nil && parsed.IsAbs() && parsed.Host != "" && (parsed.Scheme == "https" || parsed.Scheme == "http") {
			connectOrigin += " " + parsed.Scheme + "://" + parsed.Host
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src "+connectOrigin+"; form-action 'self' "+connectOrigin+"; base-uri 'self'; object-src 'none'; frame-ancestors 'none'")
		file, err := embedded.ReadFile("assets/index.html")
		if err != nil {
			http.Error(w, "console assets are unavailable", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(file)
	}
}

// AssetsHandler serves CSS, JavaScript and local SVG assets embedded in the API
// binary, so Docker and local Go execution have identical asset behavior.
func AssetsHandler() http.Handler {
	sub, err := fs.Sub(embedded, "assets")
	if err != nil {
		return http.NotFoundHandler()
	}
	return http.StripPrefix("/assets/", http.FileServer(http.FS(sub)))
}

// ConfigHandler exposes only public OIDC/browser settings. Never add client
// secrets, API credentials or private key material to this response.
func ConfigHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		setSecurityHeaders(w)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		clientID := strings.TrimSpace(os.Getenv("OIDC_CLIENT_ID"))
		if clientID == "" {
			clientID = "mycloud-web"
		}
		mode := "unconfigured"
		if strings.EqualFold(strings.TrimSpace(os.Getenv("PROVISIONING_ENABLE_MOCK")), "true") {
			mode = "mock"
		} else if strings.EqualFold(strings.TrimSpace(os.Getenv("LIBVIRT_AGENT_ENABLED")), "true") {
			mode = "libvirt"
		}
		cfg := publicConfig{
			Issuer:           strings.TrimRight(strings.TrimSpace(os.Getenv("OIDC_ISSUER_URL")), "/"),
			ClientID:         clientID,
			APIBase:          "/api/v1",
			AppName:          "MyCloud",
			ProvisioningMode: mode,
		}
		_ = json.NewEncoder(w).Encode(cfg)
	}
}

func setSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
}

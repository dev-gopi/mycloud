package authn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/MicahParks/keyfunc/v3"
	"github.com/golang-jwt/jwt/v5"
)

const (
	allowedSigningAlgorithm = "RS256"
	discoveryTimeout        = 5 * time.Second
	jwksRefreshInterval     = 15 * time.Minute
	jwtClockLeeway          = 30 * time.Second
)

type Config struct {
	IssuerURL        string
	Audience         string
	AllowedClientIDs []string
	AllowHTTP        bool
}

type TokenVerifier interface {
	Verify(ctx context.Context, rawToken string) (Principal, error)
}

type Principal struct {
	Issuer            string
	Subject           string
	Audience          []string
	AuthorizedParty   string
	Email             string
	EmailVerified     bool
	DisplayName       string
	PreferredUsername string
	ExpiresAt         time.Time
}

type contextKey struct{}

func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	principal, ok := ctx.Value(contextKey{}).(Principal)
	return principal, ok
}

type Verifier struct {
	issuer        string
	audience      string
	allowedClient map[string]struct{}
	keys          keyfunc.Keyfunc
}

type discoveryDocument struct {
	Issuer  string `json:"issuer"`
	JWKSURI string `json:"jwks_uri"`
}

type accessTokenClaims struct {
	jwt.RegisteredClaims
	TokenType         string `json:"typ"`
	AuthorizedParty   string `json:"azp"`
	Email             string `json:"email"`
	EmailVerified     bool   `json:"email_verified"`
	Name              string `json:"name"`
	PreferredUsername string `json:"preferred_username"`
}

func NewVerifier(ctx context.Context, cfg Config) (*Verifier, error) {
	issuerURL, err := validateEndpointURL(cfg.IssuerURL, cfg.AllowHTTP)
	if err != nil {
		return nil, fmt.Errorf("validate OIDC issuer URL: %w", err)
	}
	if strings.TrimSpace(cfg.Audience) == "" {
		return nil, errors.New("OIDC audience is required")
	}
	if len(cfg.AllowedClientIDs) == 0 {
		return nil, errors.New("at least one allowed OIDC client ID is required")
	}

	discoveryURL := strings.TrimRight(issuerURL.String(), "/") + "/.well-known/openid-configuration"
	discoveryCtx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()

	discoveryReq, err := http.NewRequestWithContext(discoveryCtx, http.MethodGet, discoveryURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create OIDC discovery request: %w", err)
	}
	discoveryClient := &http.Client{
		Timeout: discoveryTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("OIDC discovery exceeded redirect limit")
			}
			if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
				return errors.New("cross-host OIDC discovery redirect is not allowed")
			}
			return nil
		},
	}
	discoveryResp, err := discoveryClient.Do(discoveryReq)
	if err != nil {
		return nil, fmt.Errorf("fetch OIDC discovery document: %w", err)
	}
	defer discoveryResp.Body.Close()
	if discoveryResp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("OIDC discovery returned HTTP %d", discoveryResp.StatusCode)
	}

	var metadata discoveryDocument
	decoder := json.NewDecoder(io.LimitReader(discoveryResp.Body, 1<<20))
	if err := decoder.Decode(&metadata); err != nil {
		return nil, fmt.Errorf("decode OIDC discovery document: %w", err)
	}
	if metadata.Issuer != issuerURL.String() {
		return nil, fmt.Errorf("OIDC issuer mismatch: configured %q, discovered %q", issuerURL.String(), metadata.Issuer)
	}
	if _, err := validateEndpointURL(metadata.JWKSURI, cfg.AllowHTTP); err != nil {
		return nil, fmt.Errorf("validate OIDC JWKS URL: %w", err)
	}

	jwksClient := &http.Client{
		Timeout: discoveryTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("JWKS request exceeded redirect limit")
			}
			if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
				return errors.New("cross-host JWKS redirect is not allowed")
			}
			return nil
		},
	}
	keys, err := keyfunc.NewDefaultOverrideCtx(ctx, []string{metadata.JWKSURI}, keyfunc.Override{
		Client:          jwksClient,
		HTTPTimeout:     discoveryTimeout,
		RefreshInterval: jwksRefreshInterval,
	})
	if err != nil {
		return nil, fmt.Errorf("initialize OIDC signing keys: %w", err)
	}

	allowed := make(map[string]struct{}, len(cfg.AllowedClientIDs))
	for _, clientID := range cfg.AllowedClientIDs {
		clientID = strings.TrimSpace(clientID)
		if clientID != "" {
			allowed[clientID] = struct{}{}
		}
	}
	if len(allowed) == 0 {
		return nil, errors.New("allowed OIDC client ID list is empty")
	}

	return &Verifier{
		issuer:        issuerURL.String(),
		audience:      cfg.Audience,
		allowedClient: allowed,
		keys:          keys,
	}, nil
}

func (v *Verifier) Verify(ctx context.Context, rawToken string) (Principal, error) {
	if v == nil || v.keys == nil {
		return Principal{}, errors.New("OIDC verifier is not initialized")
	}
	if strings.TrimSpace(rawToken) == "" {
		return Principal{}, errors.New("empty bearer token")
	}

	claims := new(accessTokenClaims)
	parsed, err := jwt.ParseWithClaims(
		rawToken,
		claims,
		v.keys.KeyfuncCtx(ctx),
		jwt.WithValidMethods([]string{allowedSigningAlgorithm}),
		jwt.WithIssuer(v.issuer),
		jwt.WithAudience(v.audience),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(jwtClockLeeway),
	)
	if err != nil {
		return Principal{}, fmt.Errorf("verify access token: %w", err)
	}
	if parsed == nil || !parsed.Valid {
		return Principal{}, errors.New("access token is invalid")
	}
	if claims.Subject == "" {
		return Principal{}, errors.New("access token subject is missing")
	}
	// Keycloak access tokens use typ=Bearer in the JWT payload. This prevents
	// accidentally accepting an ID token as an API bearer credential.
	if claims.TokenType != "Bearer" {
		return Principal{}, errors.New("token is not a Keycloak bearer access token")
	}
	if _, ok := v.allowedClient[claims.AuthorizedParty]; !ok {
		return Principal{}, errors.New("access token was issued to an untrusted client")
	}
	if claims.ExpiresAt == nil {
		return Principal{}, errors.New("access token expiration is missing")
	}

	audiences := make([]string, 0, len(claims.Audience))
	for _, audience := range claims.Audience {
		audiences = append(audiences, audience)
	}

	return Principal{
		Issuer:            claims.Issuer,
		Subject:           claims.Subject,
		Audience:          audiences,
		AuthorizedParty:   claims.AuthorizedParty,
		Email:             claims.Email,
		EmailVerified:     claims.EmailVerified,
		DisplayName:       claims.Name,
		PreferredUsername: claims.PreferredUsername,
		ExpiresAt:         claims.ExpiresAt.Time,
	}, nil
}

func validateEndpointURL(raw string, allowHTTP bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !u.IsAbs() || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("URL must be absolute and must not contain userinfo, query, or fragment")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && allowHTTP) {
		return nil, errors.New("URL must use HTTPS (HTTP is allowed only in local development)")
	}
	return u, nil
}

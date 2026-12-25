package handler

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/betta-labs/cobweb/internal/auth/sso"
	"github.com/betta-labs/cobweb/internal/config"
	"github.com/betta-labs/cobweb/internal/gateway/normalize"
	"github.com/betta-labs/cobweb/internal/repository/postgres"
	"github.com/go-chi/chi/v5"
)

type SSOHandler struct {
	userRepo     *postgres.UserRepository
	masterSecret string
	providers    map[string]sso.OAuthProvider
	defaultRole  string
	adminToken   string
	allowMock    *bool
}

// SetAdminToken configures a static admin access token that can be exchanged for a session cookie.
func (h *SSOHandler) SetAdminToken(token string) {
	h.adminToken = strings.TrimSpace(token)
}

// SetAllowMock explicitly enables or disables the development mock SSO login.
func (h *SSOHandler) SetAllowMock(allow bool) {
	h.allowMock = &allow
}

func (h *SSOHandler) isMockAllowed() bool {
	if h.allowMock != nil {
		return *h.allowMock
	}
	if config.GetEnv("COBWEB_ALLOW_MOCK_SSO", "BG_ALLOW_MOCK_SSO") == "true" {
		return true
	}
	if config.GetEnv("COBWEB_ALLOW_MOCK_SSO", "BG_ALLOW_MOCK_SSO") == "false" {
		return false
	}
	env := strings.ToLower(strings.TrimSpace(config.GetEnv("COBWEB_ENV", "BG_ENV")))
	return env == "" || env == "development" || env == "dev"
}

func NewSSOHandler(userRepo *postgres.UserRepository, masterSecret string) *SSOHandler {
	providers := make(map[string]sso.OAuthProvider)
	defaultRole := strings.TrimSpace(config.GetEnv("COBWEB_SSO_DEFAULT_ROLE", "BG_SSO_DEFAULT_ROLE"))
	if defaultRole == "" {
		defaultRole = "admin"
	}

	// Register GitHub OAuth if configured
	ghClientID := config.GetEnv("COBWEB_SSO_GITHUB_CLIENT_ID", "BG_SSO_GITHUB_CLIENT_ID")
	ghSecret := config.GetEnv("COBWEB_SSO_GITHUB_CLIENT_SECRET", "BG_SSO_GITHUB_CLIENT_SECRET")
	if ghClientID != "" && ghSecret != "" {
		gh := sso.NewGitHubOAuthProvider(ghClientID, ghSecret)
		providers["github"] = gh
	}

	// Google (OpenID Connect).
	if googleID := config.GetEnv("COBWEB_SSO_GOOGLE_CLIENT_ID", "BG_SSO_GOOGLE_CLIENT_ID"); googleID != "" {
		googleSecret := config.GetEnv("COBWEB_SSO_GOOGLE_CLIENT_SECRET", "BG_SSO_GOOGLE_CLIENT_SECRET")
		if googleSecret != "" {
			if gp, err := sso.NewOIDCProvider("google", googleID, googleSecret, sso.GoogleDiscoveryURL); err == nil {
				providers["google"] = gp
			} else {
				log.Printf("sso: google provider disabled: %v", err)
			}
		}
	}

	// Generic OpenID Connect provider (Okta, Keycloak, Azure AD, ...).
	if discoveryURL := config.GetEnv("COBWEB_SSO_OIDC_DISCOVERY_URL", "BG_SSO_OIDC_DISCOVERY_URL"); discoveryURL != "" {
		oidcID := config.GetEnv("COBWEB_SSO_OIDC_CLIENT_ID", "BG_SSO_OIDC_CLIENT_ID")
		oidcSecret := config.GetEnv("COBWEB_SSO_OIDC_CLIENT_SECRET", "BG_SSO_OIDC_CLIENT_SECRET")
		if oidcID != "" && oidcSecret != "" {
			if op, err := sso.NewOIDCProvider("oidc", oidcID, oidcSecret, discoveryURL); err == nil {
				providers["oidc"] = op
			} else {
				log.Printf("sso: oidc provider disabled: %v", err)
			}
		}
	}

	return &SSOHandler{
		userRepo:     userRepo,
		masterSecret: masterSecret,
		providers:    providers,
		defaultRole:  defaultRole,
	}
}

func (h *SSOHandler) ListProviders(w http.ResponseWriter, r *http.Request) {
	list := make([]map[string]string, 0, len(h.providers))
	for name := range h.providers {
		list = append(list, map[string]string{"name": name, "id": name})
	}
	normalize.WriteJSON(w, http.StatusOK, map[string]any{
		"data":                list,
		"mock_enabled":        h.isMockAllowed(),
		"token_login_enabled": h.adminToken != "",
	})
}

// TokenLogin exchanges a configured admin access token (COBWEB_ADMIN_TOKEN) for an authenticated admin session cookie.
func (h *SSOHandler) TokenLogin(w http.ResponseWriter, r *http.Request) {
	if h.adminToken == "" {
		normalize.WriteError(w, r, http.StatusForbidden, "forbidden", "admin token login is not configured", "token_login_disabled")
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Token) == "" {
		normalize.WriteError(w, r, http.StatusBadRequest, "invalid_request", "token is required", "invalid_request")
		return
	}
	provided := strings.TrimSpace(req.Token)
	if subtle.ConstantTimeCompare([]byte(provided), []byte(h.adminToken)) != 1 {
		normalize.WriteError(w, r, http.StatusUnauthorized, "unauthorized", "invalid admin access token", "invalid_token")
		return
	}
	jwtToken, err := sso.GenerateJWT("admin-token-user", "admin@cobweb.local", "Cobweb Admin", "admin", h.masterSecret, 24*time.Hour)
	if err != nil {
		normalize.WriteError(w, r, http.StatusInternalServerError, "internal_error", "failed to issue session token", "session_error")
		return
	}
	sso.SetSessionCookie(w, jwtToken)
	normalize.WriteJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"user": map[string]string{
			"id":    "admin-token-user",
			"email": "admin@cobweb.local",
			"name":  "Cobweb Admin",
			"role":  "admin",
		},
	})
}

func (h *SSOHandler) Login(w http.ResponseWriter, r *http.Request) {
	providerName := chi.URLParam(r, "provider")
	p, ok := h.providers[providerName]
	if !ok {
		if providerName == "mock" {
			if !h.isMockAllowed() {
				normalize.WriteError(w, r, http.StatusForbidden, "forbidden", "mock SSO login is disabled outside development", "mock_sso_disabled")
				return
			}
			h.mockSSOLogin(w, r)
			return
		}
		if len(h.providers) == 0 && h.isMockAllowed() {
			h.mockSSOLogin(w, r)
			return
		}
		normalize.WriteError(w, r, http.StatusNotFound, "not_found", "sso provider not configured", "provider_not_found")
		return
	}

	state := generateRandomState()
	http.SetCookie(w, &http.Cookie{
		Name:     sso.SSOStateCookieName,
		Value:    state,
		Path:     "/",
		HttpOnly: true,
		MaxAge:   300, // 5 Minutes
	})

	redirectURI := getRedirectURI(r, providerName)
	authURL := p.GetAuthURL(state, redirectURI)
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (h *SSOHandler) Callback(w http.ResponseWriter, r *http.Request) {
	providerName := chi.URLParam(r, "provider")
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")

	stateCookie, err := r.Cookie(sso.SSOStateCookieName)
	if err != nil || stateCookie.Value == "" || stateCookie.Value != state {
		normalize.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid or expired CSRF state token", "invalid_state")
		return
	}

	p, ok := h.providers[providerName]
	if !ok {
		normalize.WriteError(w, r, http.StatusNotFound, "not_found", "sso provider not found", "provider_not_found")
		return
	}

	redirectURI := getRedirectURI(r, providerName)
	profile, err := p.ExchangeCode(r.Context(), code, redirectURI)
	if err != nil {
		normalize.WriteError(w, r, http.StatusBadRequest, "auth_error", err.Error(), "oauth_exchange_failed")
		return
	}

	// Check domain restriction if configured
	if allowedDomains := config.GetEnv("COBWEB_SSO_ALLOWED_DOMAINS", "BG_SSO_ALLOWED_DOMAINS"); allowedDomains != "" {
		allowed := false
		for _, domain := range strings.Split(allowedDomains, ",") {
			domain = strings.TrimSpace(domain)
			if strings.HasSuffix(profile.Email, "@"+domain) {
				allowed = true
				break
			}
		}
		if !allowed {
			normalize.WriteError(w, r, http.StatusForbidden, "auth_error", "email domain is not authorized for SSO access", "domain_restricted")
			return
		}
	}

	// Upsert User & OAuth Identity
	userObj, err := h.userRepo.UpsertUserWithRole(r.Context(), profile.Email, profile.Name, profile.AvatarURL, h.defaultRole)
	if err != nil {
		normalize.WriteError(w, r, http.StatusInternalServerError, "server_error", err.Error(), "user_upsert_failed")
		return
	}

	_ = h.userRepo.UpsertOAuthIdentity(r.Context(), userObj.ID, providerName, profile.ID, profile.Email)

	// Issue JWT Session Cookie
	tokenStr, _ := sso.GenerateJWT(userObj.ID, userObj.Email, userObj.Name, userObj.GlobalRole, h.masterSecret, 7*24*time.Hour)
	sso.SetSessionCookie(w, tokenStr)

	// Redirect to Web Console
	targetURL := config.GetEnv("COBWEB_WEB_URL", "BG_WEB_URL")
	if targetURL == "" {
		targetURL = "http://localhost:3000"
	}
	http.Redirect(w, r, targetURL, http.StatusFound)
}

func (h *SSOHandler) Me(w http.ResponseWriter, r *http.Request) {
	sessionToken := sso.SessionCookieValue(r)
	if sessionToken == "" {
		normalize.WriteError(w, r, http.StatusUnauthorized, "invalid_request_error", "not logged in", "unauthorized")
		return
	}

	claims, err := sso.ValidateJWT(sessionToken, h.masterSecret)
	if err != nil {
		sso.ClearSessionCookie(w)
		normalize.WriteError(w, r, http.StatusUnauthorized, "invalid_request_error", err.Error(), "unauthorized")
		return
	}

	normalize.WriteJSON(w, http.StatusOK, map[string]any{
		"user": claims,
	})
}

func (h *SSOHandler) Logout(w http.ResponseWriter, r *http.Request) {
	sso.ClearSessionCookie(w)
	normalize.WriteJSON(w, http.StatusOK, map[string]any{"status": "logged_out"})
}

func (h *SSOHandler) mockSSOLogin(w http.ResponseWriter, r *http.Request) {
	// Dev Mode Mock SSO Login
	email := "admin@cobweb.io"
	name := "Cobweb Admin"
	var userObjID string
	if h.userRepo != nil {
		u, err := h.userRepo.UpsertUser(r.Context(), email, name, "")
		if err == nil {
			userObjID = u.ID
		}
	}
	if userObjID == "" {
		userObjID = "mock-admin-uuid"
	}

	tokenStr, _ := sso.GenerateJWT(userObjID, email, name, "admin", h.masterSecret, 7*24*time.Hour)
	sso.SetSessionCookie(w, tokenStr)

	targetURL := config.GetEnv("COBWEB_WEB_URL", "BG_WEB_URL")
	if targetURL == "" {
		targetURL = "http://localhost:3000"
	}
	http.Redirect(w, r, targetURL, http.StatusFound)
}

func generateRandomState() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func getRedirectURI(r *http.Request, providerName string) string {
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		host = "localhost:8081"
	}
	return fmt.Sprintf("%s://%s/api/v1/auth/callback/%s", scheme, host, providerName)
}

package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"agy-byom/internal/auth"
	"agy-byom/internal/config"
	"agy-byom/internal/router"
	"agy-byom/internal/telemetry"
)

type sessionCounter struct {
	count uint64
	last  time.Time
}

type Server struct {
	store         *config.Store
	guard         *router.Guard
	telemetry     *telemetry.Store
	cloudCode     *cloudCodeClient
	siwc          *auth.SIWCManager
	httpClient    *http.Client
	startedAt     time.Time
	mux           *http.ServeMux
	sessionMu     sync.Mutex
	sessionCounts map[string]*sessionCounter
	rotateEvery   int
	jsonCacheMu   sync.Mutex
	jsonCache     map[string]cachedJSONResponse
}

// cachedJSONResponse keeps the last good upstream JSON body for idempotent
// config endpoints. If the upstream stalls past the client's deadline, serving
// this stale copy is better than letting Antigravity fall back to CCPA without
// the BYOM orchestrator/executor roles.
type cachedJSONResponse struct {
	body        []byte
	contentType string
	storedAt    time.Time
}

// defaultSessionRotateEvery is deliberately below the 100-request per-session
// cap used by some relays (Xingchi). Each 80 requests starts a fresh key.
const defaultSessionRotateEvery = 80

func sessionRotateLimit() int {
	if v := strings.TrimSpace(os.Getenv("AGY_BYOM_ROTATE_EVERY")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return defaultSessionRotateEvery
}

// nextSessionBucket returns the key bucket for the next request in a
// conversation. Buckets rotate every 80 requests.
func (s *Server) nextSessionBucket(sessionKey string) int {
	if sessionKey == "" {
		return 0
	}
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if s.sessionCounts == nil {
		s.sessionCounts = make(map[string]*sessionCounter)
	}
	c := s.sessionCounts[sessionKey]
	if c == nil {
		c = &sessionCounter{}
		s.sessionCounts[sessionKey] = c
	}
	c.count++
	c.last = time.Now()
	if len(s.sessionCounts) > 2048 {
		cutoff := time.Now().Add(-24 * time.Hour)
		for k, v := range s.sessionCounts {
			if v.last.Before(cutoff) {
				delete(s.sessionCounts, k)
			}
		}
	}
	return int((c.count - 1) / uint64(s.rotateEvery))
}

// advanceSessionBucket forces this conversation onto a fresh key after the
// upstream reports its per-session request cap. It returns the new bucket.
func (s *Server) advanceSessionBucket(sessionKey string) int {
	if sessionKey == "" {
		return 0
	}
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if s.sessionCounts == nil {
		s.sessionCounts = make(map[string]*sessionCounter)
	}
	c := s.sessionCounts[sessionKey]
	if c == nil {
		c = &sessionCounter{}
		s.sessionCounts[sessionKey] = c
	}
	c.count = (c.count/uint64(s.rotateEvery)+1)*uint64(s.rotateEvery) + 1
	c.last = time.Now()
	return int((c.count - 1) / uint64(s.rotateEvery))
}

func New(store *config.Store, tel *telemetry.Store) *Server {
	cfg := store.Get()
	headerTimeout := time.Duration(cfg.Server.UpstreamTimeout) * time.Second
	if headerTimeout <= 0 {
		headerTimeout = 120 * time.Second
	}
	s := &Server{
		store:       store,
		guard:       router.NewGuard(cfg.Guardrails),
		telemetry:   tel,
		cloudCode:   newCloudCodeClient(),
		startedAt:   time.Now().UTC(),
		mux:         http.NewServeMux(),
		rotateEvery: sessionRotateLimit(),
	}
	s.httpClient = &http.Client{
		// Timeout=0 so long streaming responses are never killed mid-stream;
		// ResponseHeaderTimeout guards stalled upstreams before first byte.
		Timeout: 0,
		Transport: &http.Transport{
			MaxIdleConns:          32,
			MaxIdleConnsPerHost:   16,
			IdleConnTimeout:       90 * time.Second,
			ResponseHeaderTimeout: headerTimeout,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("stopped after 3 redirects")
			}
			if req.URL == nil {
				return errors.New("redirect missing target URL")
			}
			allowLAN := s.store.Get().Server.AllowInsecureLAN
			if err := config.ValidateUpstreamURL(req.URL.String(), allowLAN); err != nil {
				return fmt.Errorf("blocked unsafe redirect target %q: %w", req.URL.Host, err)
			}
			if len(via) > 0 && via[0].URL != nil {
				// Prevent remote upstreams from pivoting via redirect into loopback/private hosts
				if !isLoopbackHostname(via[0].URL.Hostname()) && (isLoopbackHostname(req.URL.Hostname()) || isPrivateOrLocalHostname(req.URL.Hostname())) {
					return fmt.Errorf("blocked cross-boundary redirect to local address %q", req.URL.Hostname())
				}
				if !strings.EqualFold(via[0].URL.Host, req.URL.Host) {
					req.Header.Del("Authorization")
					req.Header.Del("x-api-key")
					req.Header.Del("Cookie")
					for k := range req.Header {
						lk := strings.ToLower(k)
						if strings.Contains(lk, "key") || strings.Contains(lk, "token") || strings.Contains(lk, "auth") || strings.Contains(lk, "secret") {
							req.Header.Del(k)
						}
					}
				}
			}
			return nil
		},
	}

	store.OnChange(func(next config.Config) {
		s.guard.UpdateConfig(next.Guardrails)
	})

	accountsPath := auth.DefaultChatGPTAccountsPath(filepath.Dir(store.Path()))
	s.siwc = auth.NewSIWCManager(accountsPath, s.httpClient)

	s.registerRoutes()
	return s
}

func (s *Server) SIWC() *auth.SIWCManager {
	return s.siwc
}

func (s *Server) Handler() http.Handler {
	return s.mux
}

func (s *Server) ListenAddr() string {
	cfg := s.store.Get()
	host := cfg.Server.Host
	if host == "" {
		host = config.DefaultListenHost
	}
	port := cfg.Server.Port
	if port == 0 {
		port = config.DefaultListenPort
	}
	return fmt.Sprintf("%s:%d", host, port)
}

func (s *Server) registerRoutes() {
	// Health check
	s.mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"uptimeSec": int64(time.Since(s.startedAt).Seconds()),
		})
	})

	// Admin REST API (Host + Origin + Sec-Fetch-Site + method-protected)
	s.mux.HandleFunc("/api/v1/overview", s.protectAdminAPI(requireMethod(http.MethodGet, s.handleOverview)))
	s.mux.HandleFunc("/api/v1/config", s.protectAdminAPI(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			s.handleGetConfig(w, r)
		case http.MethodPut, http.MethodPost:
			s.handleUpdateConfig(w, r)
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
	}))
	s.mux.HandleFunc("/api/v1/providers/test", s.protectAdminAPI(requireMethod(http.MethodPost, s.handleTestProvider)))
	s.mux.HandleFunc("/api/v1/providers/test-tools", s.protectAdminAPI(requireMethod(http.MethodPost, s.handleTestTools)))
	s.mux.HandleFunc("/api/v1/providers/models", s.protectAdminAPI(requireMethod(http.MethodPost, s.handleDiscoverModels)))
	s.mux.HandleFunc("/api/v1/providers/detect-local", s.protectAdminAPI(requireMethod(http.MethodGet, s.handleDetectLocal)))
	s.mux.HandleFunc("/api/v1/chatgpt/accounts", s.protectAdminAPI(requireMethod(http.MethodGet, s.handleChatGPTAccounts)))
	s.mux.HandleFunc("/api/v1/chatgpt/signin", s.protectAdminAPI(requireMethod(http.MethodPost, s.handleChatGPTSignIn)))
	s.mux.HandleFunc("/api/v1/chatgpt/import-codex", s.protectAdminAPI(requireMethod(http.MethodPost, s.handleChatGPTImportCodex)))
	s.mux.HandleFunc("/api/v1/chatgpt/signin/status", s.protectAdminAPI(requireMethod(http.MethodGet, s.handleChatGPTSignInStatus)))
	s.mux.HandleFunc("/api/v1/chatgpt/cancel", s.protectAdminAPI(requireMethod(http.MethodPost, s.handleChatGPTCancel)))
	s.mux.HandleFunc("/api/v1/chatgpt/activate", s.protectAdminAPI(requireMethod(http.MethodPost, s.handleChatGPTActivate)))
	s.mux.HandleFunc("/api/v1/chatgpt/remove", s.protectAdminAPI(requireMethod(http.MethodPost, s.handleChatGPTRemove)))
	s.mux.HandleFunc("/api/v1/chatgpt/models", s.protectAdminAPI(requireMethod(http.MethodPost, s.handleChatGPTModels)))
	s.mux.HandleFunc("/api/v1/chatgpt/pool", s.protectAdminAPI(requireMethod(http.MethodPost, s.handleChatGPTPool)))
	s.mux.HandleFunc("/api/v1/chatgpt/toggle", s.protectAdminAPI(requireMethod(http.MethodPost, s.handleChatGPTToggle)))
	s.mux.HandleFunc("/api/v1/chatgpt/reorder", s.protectAdminAPI(requireMethod(http.MethodPost, s.handleChatGPTReorder)))
	s.mux.HandleFunc("/api/v1/chatgpt/reset-cooldown", s.protectAdminAPI(requireMethod(http.MethodPost, s.handleChatGPTResetCooldown)))
	s.mux.HandleFunc("/api/v1/chatgpt/usage", s.protectAdminAPI(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodPost:
			s.handleChatGPTUsage(w, r)
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
	}))
	s.mux.HandleFunc("/api/v1/antigravity/sync", s.protectAdminAPI(requireMethod(http.MethodPost, s.handleAntigravitySync)))
	s.mux.HandleFunc("/api/v1/events", s.protectAdminAPI(requireMethod(http.MethodGet, s.handleLiveEvents)))
	s.mux.HandleFunc("/api/v1/metrics/reset", s.protectAdminAPI(requireMethod(http.MethodPost, s.handleResetMetrics)))
	s.mux.HandleFunc("/api/v1/breaker/reset", s.protectAdminAPI(requireMethod(http.MethodPost, s.handleResetBreaker)))

	// Gemini wire proxy endpoints
	s.mux.HandleFunc("/v1beta/", s.handleGeminiProxy)
	s.mux.HandleFunc("/v1/", s.handleGeminiProxy)
	s.mux.HandleFunc("/models", s.handleGeminiProxy)
	s.mux.HandleFunc("/models/", s.handleGeminiProxy)

	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if isCloudCodePath(r.URL.Path) {
			s.handleCloudCode(w, r)
			return
		}
		if isAICodePath(r.URL.Path) {
			s.handleAICode(w, r)
			return
		}
		if r.URL.Path == "/" {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":      true,
				"service": "agy-byom",
				"ui":      "Use the BYOM Studio plugin inside Antigravity (or CLI agy-byom)",
				"health":  "/healthz",
			})
			return
		}
		http.NotFound(w, r)
	})
}

func requireMethod(method string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != method {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		next(w, r)
	}
}

func isLoopbackHostname(hostname string) bool {
	h := strings.ToLower(strings.TrimSpace(hostname))
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func isPrivateOrLocalHostname(hostname string) bool {
	ip := net.ParseIP(strings.TrimSpace(hostname))
	if ip == nil {
		return false
	}
	return ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

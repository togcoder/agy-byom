package config

import (
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

var allowedAPITypes = map[string]bool{
	"anthropic-messages": true,
	"openai-compatible":  true,
	"openai-responses":   true,
	"gemini-native":      true,
	"kiro":               true, // Kiro subscription (CodeWhisperer) via kiro-cli/IDE sign-in or ksk_ key
}

var allowedAuthTypes = map[string]bool{
	"apiKey":        true,
	"bearer":        true,
	"none":          true,
	"chatgpt-oauth": true,
}

// ValidateConfig checks all structural and security invariants before persisting.
func ValidateConfig(cfg *Config) error {
	return validateConfig(cfg, true)
}

func validateConfig(cfg *Config, strictSubagentEfforts bool) error {
	if cfg == nil {
		return errors.New("config is nil")
	}
	if err := ValidateListenHost(cfg.Server.Host); err != nil {
		return err
	}
	if cfg.Server.Port < 1024 || cfg.Server.Port > 65535 {
		return fmt.Errorf("server.port must be between 1024 and 65535 (got %d)", cfg.Server.Port)
	}
	cfg.Server.ProxyURL = strings.TrimSpace(cfg.Server.ProxyURL)
	if err := ValidateProxyURL(cfg.Server.ProxyURL); err != nil {
		return err
	}

	seenProviders := make(map[string]bool)
	seenAliases := make(map[string]bool)
	for i := range cfg.Providers {
		p := &cfg.Providers[i]
		p.ID = strings.TrimSpace(p.ID)
		if p.ID == "" {
			return fmt.Errorf("provider[%d]: id is required", i)
		}
		if strings.ContainsAny(p.ID, " /\t\n\r") {
			return fmt.Errorf("provider %q: id must not contain spaces or slashes", p.ID)
		}
		if seenProviders[p.ID] {
			return fmt.Errorf("duplicate provider id %q", p.ID)
		}
		seenProviders[p.ID] = true

		if p.API == "" {
			p.API = "anthropic-messages"
		}
		if !allowedAPITypes[p.API] {
			return fmt.Errorf("provider %q: unsupported api type %q", p.ID, p.API)
		}
		NormalizeGeminiNative(p)
		if p.AuthType == "siwc" {
			p.AuthType = "chatgpt-oauth"
		}
		if p.AuthType == "" {
			if p.API == "openai-compatible" || p.API == "openai-responses" {
				p.AuthType = "bearer"
			} else {
				p.AuthType = "apiKey"
			}
		}
		if !allowedAuthTypes[p.AuthType] {
			return fmt.Errorf("provider %q: unsupported auth type %q", p.ID, p.AuthType)
		}
		if p.API == "kiro" {
			// Kiro authenticates with the sign-in kiro-cli/IDE already holds,
			// or with an optional ksk_ API key; there is no user-entered URL.
			// "bearer" is what a provider switched over from an OpenAI-style
			// API keeps, and it would demand an apiKey Kiro never reads.
			switch p.AuthType {
			case "", "apiKey", "bearer":
				p.AuthType = "none"
			}
			if strings.TrimSpace(p.BaseURL) == "" {
				p.BaseURL = "https://kiro.dev"
			}
		}
		if p.AuthType == "chatgpt-oauth" {
			p.API = "openai-responses"
			if strings.TrimSpace(p.BaseURL) == "" {
				p.BaseURL = "https://api.openai.com/v1"
			}
		}
		if p.AccountID != "" {
			p.AccountID = strings.TrimSpace(p.AccountID)
		}
		urlToValidate := p.BaseURL
		if strings.Contains(p.BaseURL, "{accountId}") {
			if p.Enabled || p.AccountID != "" {
				expanded, err := ExpandProviderURL(p.BaseURL, p.AccountID)
				if err != nil {
					return fmt.Errorf("provider %q: %w", p.ID, err)
				}
				urlToValidate = expanded
			} else {
				// Allow saving disabled draft providers before entering accountId while still validating URL shape.
				urlToValidate = strings.ReplaceAll(p.BaseURL, "{accountId}", "placeholder")
			}
		}
		if err := ValidateUpstreamURL(urlToValidate, cfg.Server.AllowInsecureLAN); err != nil {
			return fmt.Errorf("provider %q: %w", p.ID, err)
		}
		if p.Enabled && p.AuthType != "none" && p.AuthType != "chatgpt-oauth" && p.APIKey.IsEmpty() {
			return fmt.Errorf("provider %q: apiKey is required when enabled", p.ID)
		}

		for j := range p.Models {
			m := &p.Models[j]
			m.ID = strings.TrimSpace(m.ID)
			if m.ID == "" {
				return fmt.Errorf("provider %q model[%d]: id is required", p.ID, j)
			}
			m.Alias = strings.TrimSpace(m.Alias)
			if m.Alias == "" {
				// Derived aliases must stay a single path segment: an ID like
				// "anthropic/claude-sonnet" would otherwise be read as
				// provider/model by the router and by Antigravity's picker.
				m.Alias = SanitizeModelAlias(m.ID)
			} else if strings.Contains(m.Alias, "/") {
				return fmt.Errorf("provider %q model %q: alias %q must not contain '/' (it would be read as provider/model)", p.ID, m.ID, m.Alias)
			}
			if seenAliases[m.Alias] {
				return fmt.Errorf("duplicate model alias %q", m.Alias)
			}
			seenAliases[m.Alias] = true
			m.CompactionEffort = strings.ToLower(strings.TrimSpace(m.CompactionEffort))
			if !isCompactionEffortSupported(m.CompactionEffort) {
				return fmt.Errorf("provider %q model %q: unsupported compactionEffort %q", p.ID, m.ID, m.CompactionEffort)
			}
			if m.Pricing != nil {
				for _, v := range []float64{m.Pricing.InputPerM, m.Pricing.OutputPerM, m.Pricing.CacheReadPerM, m.Pricing.CacheCreatePerM} {
					if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
						return fmt.Errorf("provider %q model %q: pricing cannot be negative or non-finite", p.ID, m.ID)
					}
				}
			}
			if len(m.Inputs) == 0 {
				m.Inputs = []string{"text"}
			}
			if m.ContextWindow <= 0 {
				m.ContextWindow = 200000
			}
			if m.MaxTokens <= 0 {
				m.MaxTokens = 32768
			}
			if m.DefaultMaxOut <= 0 {
				m.DefaultMaxOut = min(16384, m.MaxTokens)
			}
			if m.DefaultMaxOut > m.MaxTokens {
				m.DefaultMaxOut = m.MaxTokens
			}
			m.Thinking.Mode = strings.ToLower(strings.TrimSpace(m.Thinking.Mode))
		}
	}

	cfg.Routing.CompactionEffort = strings.ToLower(strings.TrimSpace(cfg.Routing.CompactionEffort))
	if !isCompactionEffortSupported(cfg.Routing.CompactionEffort) {
		return fmt.Errorf("routing.compactionEffort has unsupported value %q", cfg.Routing.CompactionEffort)
	}

	normalizedStatuses, err := normalizeFallbackOnStatuses(cfg.Routing.FallbackOnStatuses)
	if err != nil {
		return err
	}
	cfg.Routing.FallbackOnStatuses = normalizedStatuses

	if len(cfg.Routing.FallbackPools) > 0 {
		normalizedPools, err := normalizeFallbackPools(cfg.Routing.FallbackPools)
		if err != nil {
			return err
		}
		cfg.Routing.FallbackPools = normalizedPools
	}

	knownSubagentModes := map[string]bool{
		"research": true, "browser": true, "self": true, "swarm": true,
		"image-generator": true, "run-workflow": true, "teamwork": true,
		"boost": true, "find-skills": true,
	}
	normalizedSubagentRoutes := make(map[string]SubagentRouteConfig, len(cfg.Routing.SubagentRoutes))
	seenSubagentModes := make(map[string]bool, len(cfg.Routing.SubagentRoutes))
	for mode, route := range cfg.Routing.SubagentRoutes {
		if strings.TrimSpace(mode) == "" {
			return errors.New("routing.subagentRoutes mode is required")
		}
		canonical := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(mode)), "_", "-")
		if canonical == "custom" {
			canonical = "self"
		}
		key := mode
		if knownSubagentModes[canonical] {
			key = canonical
		}
		if seenSubagentModes[key] {
			return fmt.Errorf("duplicate routing.subagentRoutes mode %q", key)
		}
		seenSubagentModes[key] = true
		if knownSubagentModes[canonical] {
			route.Model = strings.TrimSpace(route.Model)
			route.Effort = strings.ToLower(strings.TrimSpace(route.Effort))
			if strictSubagentEfforts && !IsSubagentEffortSupported(route.Effort) {
				return fmt.Errorf("routing.subagentRoutes[%q].effort has unsupported value %q", key, route.Effort)
			}
			if route.Model == "" && route.Effort == "" {
				continue
			}
		}
		normalizedSubagentRoutes[key] = route
	}
	cfg.Routing.SubagentRoutes = normalizedSubagentRoutes

	if cfg.Guardrails.MaxRequestsPerMinute < 0 {
		return errors.New("guardrails.maxRequestsPerMinute cannot be negative")
	}
	if cfg.Guardrails.MaxConcurrent < 1 {
		cfg.Guardrails.MaxConcurrent = 8
	}
	if cfg.Guardrails.BreakerFailureLimit < 1 {
		cfg.Guardrails.BreakerFailureLimit = 5
	}
	if cfg.Guardrails.BreakerCooldownSec < 5 {
		cfg.Guardrails.BreakerCooldownSec = 30
	}
	if cfg.Guardrails.MaxRetries < 0 || cfg.Guardrails.MaxRetries > 5 {
		return errors.New("guardrails.maxRetries must be between 0 and 5")
	}

	cfg.Update.Mode = strings.ToLower(strings.TrimSpace(cfg.Update.Mode))
	if cfg.Update.Mode == "" {
		cfg.Update.Mode = DefaultUpdateMode
	}
	switch cfg.Update.Mode {
	case "notify", "off":
	default:
		return fmt.Errorf("update.mode must be %q or %q (got %q)", "notify", "off", cfg.Update.Mode)
	}
	if cfg.Update.CheckIntervalHours == 0 {
		cfg.Update.CheckIntervalHours = DefaultUpdateCheckIntervalHours
	}
	if cfg.Update.CheckIntervalHours < MinUpdateCheckIntervalHours || cfg.Update.CheckIntervalHours > MaxUpdateCheckIntervalHours {
		return fmt.Errorf("update.checkIntervalHours must be between %d and %d (got %d)", MinUpdateCheckIntervalHours, MaxUpdateCheckIntervalHours, cfg.Update.CheckIntervalHours)
	}

	return nil
}

func isCompactionEffortSupported(effort string) bool {
	switch effort {
	case "", "none", "off", "minimal", "low", "medium", "high", "xhigh":
		return true
	default:
		return false
	}
}

// ExpandProviderURL returns baseURL with {accountId} substituted without
// mutating any stored provider config.
func ExpandProviderURL(baseURL, accountID string) (string, error) {
	const placeholder = "{accountId}"
	if !strings.Contains(baseURL, placeholder) {
		return baseURL, nil
	}
	id := strings.TrimSpace(accountID)
	if id == "" {
		return "", errors.New("accountId is required for this baseUrl")
	}
	for _, r := range id {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return "", errors.New("accountId must contain only letters, digits, '-' or '_'")
		}
	}
	return strings.ReplaceAll(baseURL, placeholder, id), nil
}

// CanonicalURLOrigin returns a normalized scheme, hostname and effective port.
// Invalid, ambiguous or credential-bearing URLs never compare as the same origin.
func CanonicalURLOrigin(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" || u.Hostname() == "" || u.User != nil || u.Opaque != "" || strings.HasSuffix(u.Host, ":") {
		return "", false
	}
	scheme, host, port := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname()), u.Port()
	if port == "" {
		switch scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		default:
			return "", false
		}
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", false
	}
	return scheme + "://" + net.JoinHostPort(host, strconv.Itoa(n)), true
}

// SameBaseURLOrigin only matches valid origins, including their effective port.
func SameBaseURLOrigin(a, b string) bool {
	first, ok := CanonicalURLOrigin(a)
	if !ok {
		return false
	}
	second, ok := CanonicalURLOrigin(b)
	return ok && first == second
}

func maskedCredential(value string) bool {
	return strings.Contains(value, "••••") || value == "[REDACTED]"
}

func resolveOriginBaseURL(p ProviderConfig, allowEmpty bool) (string, error) {
	if strings.Contains(p.BaseURL, "{accountId}") && allowEmpty && strings.TrimSpace(p.AccountID) == "" {
		return strings.ReplaceAll(p.BaseURL, "{accountId}", "placeholder"), nil
	}
	return ExpandProviderURL(p.BaseURL, p.AccountID)
}

// ResolveProviderCredentials restores placeholders only for the same origin.
// Callers may require an explicit new key before testing an origin change.
func ResolveProviderCredentials(p *ProviderConfig, saved *ProviderConfig, requireKeyOnChange bool) error {
	curBaseURL, err := resolveOriginBaseURL(*p, !p.Enabled && !requireKeyOnChange)
	if err != nil {
		return err
	}
	if p.AccountID != "" {
		p.AccountID = strings.TrimSpace(p.AccountID)
	}
	var previous ProviderConfig
	sameOrigin := false
	if saved != nil {
		previous = *saved
		prevBaseURL, err := resolveOriginBaseURL(previous, true)
		if err != nil {
			return err
		}
		sameOrigin = SameBaseURLOrigin(curBaseURL, prevBaseURL)
	}
	key := p.APIKey.Expose()
	if sameOrigin && (key == "" || maskedCredential(key)) {
		p.APIKey = previous.APIKey
	} else if maskedCredential(key) {
		return fmt.Errorf("provider %q: replace masked apiKey with a real key", p.ID)
	} else if saved != nil && !sameOrigin && requireKeyOnChange && key == "" && !previous.APIKey.IsEmpty() && p.AuthType != "none" && p.AuthType != "chatgpt-oauth" {
		return fmt.Errorf("provider %q: apiKey is required when changing origin", p.ID)
	}
	for name, value := range p.CustomHeaders {
		var old string
		found := false
		if saved != nil {
			for oldName, oldValue := range previous.CustomHeaders {
				if strings.EqualFold(name, oldName) {
					old, found = oldValue, true
					break
				}
			}
		}
		if sameOrigin && found && (value == "" || maskedCredential(value)) {
			p.CustomHeaders[name] = old
		} else if maskedCredential(value) || (saved != nil && !sameOrigin && requireKeyOnChange && found && old != "" && value == "") {
			return fmt.Errorf("provider %q header %q: replace credential placeholder when changing origin or adding a header", p.ID, name)
		}
	}
	return nil
}

// SanitizeModelAlias turns an upstream model ID into the short, single-segment
// alias Antigravity's picker and the router accept: lowercase, with the
// characters that would be read as a path or a query replaced by "-".
func SanitizeModelAlias(id string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == ':', r == '-':
			return r
		default:
			return '-'
		}
	}, strings.TrimSpace(id))
}

// ValidateListenHost restricts binding strictly to loopback addresses for security.
func ValidateListenHost(host string) error {
	h := strings.TrimSpace(host)
	if h == "" {
		return errors.New("server.host is required")
	}
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return nil
	}
	ip := net.ParseIP(h)
	if ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("server.host %q rejected: agy-byom only binds to loopback (127.0.0.1 / ::1 / localhost)", host)
}

// ValidateUpstreamURL prevents SSRF and accidental plaintext key leakage.
// HTTPS is mandatory for remote hosts; HTTP is permitted only for loopback,
// or private LAN ranges when allowInsecureLAN is explicitly enabled.
func ValidateUpstreamURL(rawURL string, allowInsecureLAN bool) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return errors.New("baseUrl is required")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid baseUrl: %w", err)
	}
	if u.Host == "" {
		return errors.New("baseUrl missing host")
	}
	if u.User != nil {
		return errors.New("baseUrl must not embed credentials in URL")
	}
	scheme := strings.ToLower(u.Scheme)
	hostname := strings.ToLower(u.Hostname())

	switch scheme {
	case "https":
		// Block cloud metadata endpoints explicitly
		if isMetadataHost(hostname) {
			return fmt.Errorf("blocked metadata host %q", hostname)
		}
		return nil
	case "http":
		if hostname == "localhost" || hostname == "127.0.0.1" || hostname == "::1" {
			return nil
		}
		ip := net.ParseIP(hostname)
		if ip != nil && ip.IsLoopback() {
			return nil
		}
		if allowInsecureLAN && ip != nil && ip.IsPrivate() && !isMetadataHost(hostname) {
			return nil
		}
		return fmt.Errorf("insecure http:// rejected for %q (use https://, or localhost, or opt-in allowInsecureLan for private IPs)", hostname)
	default:
		return fmt.Errorf("unsupported URL scheme %q (only https or local http allowed)", scheme)
	}
}

func isMetadataHost(hostname string) bool {
	if hostname == "169.254.169.254" || hostname == "metadata.google.internal" || hostname == "metadata" {
		return true
	}
	ip := net.ParseIP(hostname)
	if ip != nil && ip.IsLinkLocalUnicast() {
		return true
	}
	return false
}

// allowedFallbackStatusTokens are the non-numeric tokens accepted by
// routing.fallbackOnStatuses.
var allowedFallbackStatusTokens = map[string]bool{
	"any": true,
	"4xx": true, "5xx": true,
}

// normalizeFallbackOnStatuses lowercases, trims, dedupes and validates the
// routing.fallbackOnStatuses tokens, preserving the author's order so the
// stored config stays readable and diff-stable.
func normalizeFallbackOnStatuses(in []string) ([]string, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, raw := range in {
		token := strings.ToLower(strings.TrimSpace(raw))
		if token == "" {
			continue
		}
		if allowedFallbackStatusTokens[token] {
			if !seen[token] {
				seen[token] = true
				out = append(out, token)
			}
			continue
		}
		code, err := strconv.Atoi(token)
		if err != nil || code < 400 || code > 599 {
			return nil, fmt.Errorf("routing.fallbackOnStatuses has invalid entry %q (want 400-599, 4xx, 5xx or any)", raw)
		}
		canonical := strconv.Itoa(code)
		if !seen[canonical] {
			seen[canonical] = true
			out = append(out, canonical)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// normalizeFallbackPools trims, dedupes and validates routing.fallbackPools,
// rejecting empty pool names/lists, invalid model references, and models
// assigned to more than one pool.
func normalizeFallbackPools(in map[string]FallbackPoolConfig) (map[string]FallbackPoolConfig, error) {
	names := make([]string, 0, len(in))
	for name := range in {
		names = append(names, name)
	}
	sort.Strings(names)

	out := make(map[string]FallbackPoolConfig, len(in))
	modelOwner := make(map[string]string)
	for _, rawName := range names {
		name := strings.TrimSpace(rawName)
		if name == "" {
			return nil, errors.New("routing.fallbackPools name is required")
		}
		if _, dupName := out[name]; dupName {
			return nil, fmt.Errorf("duplicate routing.fallbackPools name %q", name)
		}
		pool := in[rawName]
		models := make([]string, 0, len(pool.Models))
		seenInPool := make(map[string]bool, len(pool.Models))
		for i, rawRef := range pool.Models {
			ref := strings.TrimSpace(rawRef)
			if ref == "" || !strings.Contains(ref, "/") || strings.HasPrefix(ref, "/") || strings.HasSuffix(ref, "/") {
				return nil, fmt.Errorf("routing.fallbackPools[%q].models[%d] must be a non-empty provider/model reference", name, i)
			}
			key := strings.ToLower(ref)
			if prevPool, exists := modelOwner[key]; exists && prevPool != name {
				return nil, fmt.Errorf("routing.fallbackPools: model %q belongs to both %q and %q", ref, prevPool, name)
			}
			if !seenInPool[key] {
				seenInPool[key] = true
				modelOwner[key] = name
				models = append(models, ref)
			}
		}
		if len(models) == 0 {
			return nil, fmt.Errorf("routing.fallbackPools[%q].models must contain at least one model", name)
		}
		var isolated *bool
		if pool.Isolated != nil {
			isolated = boolPtr(*pool.Isolated)
		}
		out[name] = FallbackPoolConfig{
			Models:   models,
			Isolated: isolated,
		}
	}
	return out, nil
}

// NormalizeGeminiNative repairs what is left over when the Google preset
// (OpenAI-compatible URL, bearer auth) is switched to the native dialect. On
// Google's host only OAuth access tokens go in the Authorization header; API
// keys need x-goog-api-key.
func NormalizeGeminiNative(p *ProviderConfig) {
	if p.API != "gemini-native" {
		return
	}
	u, err := url.Parse(strings.TrimSpace(p.BaseURL))
	if err != nil || !strings.EqualFold(u.Hostname(), "generativelanguage.googleapis.com") {
		return
	}
	if path, found := strings.CutSuffix(strings.TrimRight(u.Path, "/"), "/openai"); found {
		u.Path = path
		p.BaseURL = u.String()
	}
	if p.AuthType == "" || p.AuthType == "bearer" && !strings.HasPrefix(p.APIKey.Expose(), "ya29.") {
		p.AuthType = "apiKey"
	}
}

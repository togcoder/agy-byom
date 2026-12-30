package config

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// persistedProvider mirrors ProviderConfig but writes raw API keys explicitly
// ONLY when persisting to the 0600 config vault file on disk.
type persistedProvider struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Enabled       bool              `json:"enabled"`
	API           string            `json:"api"`
	BaseURL       string            `json:"baseUrl"`
	AuthType      string            `json:"auth"`
	APIKeyRaw     string            `json:"apiKey"`
	FastMode      bool              `json:"fastMode,omitempty"`
	AccountID     string            `json:"accountId,omitempty"`
	CustomHeaders map[string]string `json:"customHeaders,omitempty"`
	Source        string            `json:"source,omitempty"`
	Models        []ModelConfig     `json:"models"`
}

type persistedServerConfig struct {
	Host             string `json:"host"`
	Port             int    `json:"port"`
	ProxyURL         string `json:"proxyUrl,omitempty"`
	AllowInsecureLAN bool   `json:"allowInsecureLan,omitempty"`
	ReadTimeoutSec   int    `json:"readTimeoutSec"`
	WriteTimeoutSec  int    `json:"writeTimeoutSec"`
	UpstreamTimeout  int    `json:"upstreamTimeoutSec"`
	LogPrompts       bool   `json:"logPrompts"`
}

type persistedConfig struct {
	SchemaVersion int                   `json:"schemaVersion"`
	Server        persistedServerConfig `json:"server"`
	Providers     []persistedProvider   `json:"providers"`
	Routing       RoutingConfig         `json:"routing"`
	Guardrails    GuardrailConfig       `json:"guardrails"`
	Antigravity   AntigravityConfig     `json:"antigravity"`
	Update        UpdateConfig          `json:"update"`
	UpdatedAt     time.Time             `json:"updatedAt,omitempty"`
}

// Store manages thread-safe access and atomic 0600 persistence for Config.
type Store struct {
	mu        sync.RWMutex
	writeMu   sync.Mutex
	path      string
	cfg       Config
	listeners []func(Config)
}

// DefaultConfigDir returns an OS-native per-user config directory.
func DefaultConfigDir() (string, error) {
	if env := strings.TrimSpace(os.Getenv("AGY_BYOM_CONFIG_DIR")); env != "" {
		return env, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return "", herr
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "agy-byom"), nil
}

// DefaultConfigPath returns the path to the 0600 config vault file.
func DefaultConfigPath() (string, error) {
	dir, err := DefaultConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

// DefaultDataDir returns the path for telemetry & runtime state.
func DefaultDataDir() (string, error) {
	dir, err := DefaultConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "data"), nil
}

func NewStore(path string) (*Store, error) {
	if path == "" {
		var err error
		path, err = DefaultConfigPath()
		if err != nil {
			return nil, err
		}
	}
	s := &Store{
		path: path,
		cfg:  DefaultConfig(),
	}
	if err := s.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return s, nil
}

func (s *Store) Path() string {
	return s.path
}

func (s *Store) Exists() bool {
	_, err := os.Stat(s.path)
	return err == nil
}

func (s *Store) OnChange(fn func(Config)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listeners = append(s.listeners, fn)
}

func (s *Store) Get() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneConfig(s.cfg)
}

// Load reads config from disk without notifying listeners (used during initialization).
func (s *Store) Load() error {
	_, err := s.reload(false)
	return err
}

// Reload reads config from disk under writeMu, updates in-memory state, and notifies listeners.
func (s *Store) Reload() (Config, error) {
	return s.reload(true)
}

func (s *Store) reload(notify bool) (Config, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := rejectSymlink(s.path); err != nil {
		return Config{}, err
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return Config{}, err
	}
	var pc persistedConfig
	if err := json.Unmarshal(raw, &pc); err != nil {
		return Config{}, fmt.Errorf("parse config %s: %w", s.path, err)
	}
	cfg := fromPersisted(pc)
	applyDefaults(&cfg)
	if err := validateConfig(&cfg, false); err != nil {
		return Config{}, fmt.Errorf("invalid config %s: %w", s.path, err)
	}
	return s.commitLocked(cfg, notify), nil
}

func (s *Store) commitLocked(cfg Config, notify bool) Config {
	s.mu.Lock()
	s.cfg = cloneConfig(cfg)
	var listeners []func(Config)
	if notify {
		listeners = append(listeners, s.listeners...)
	}
	s.mu.Unlock()

	for _, fn := range listeners {
		fn(cloneConfig(cfg))
	}
	return cloneConfig(cfg)
}

// Save validates, persists atomically with 0600 permissions, and notifies listeners.
func (s *Store) Save(next Config) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.saveLocked(next)
}

func (s *Store) saveLocked(next Config) error {
	applyDefaults(&next)
	if err := ValidateConfig(&next); err != nil {
		return err
	}
	next.UpdatedAt = time.Now().UTC()

	if err := s.writeAtomic(next); err != nil {
		return err
	}

	s.commitLocked(next, true)
	return nil
}

// UpdateFromAPI merges incoming UI/API config with existing secrets so masked
// placeholders never overwrite stored credentials, then validates & saves.
func (s *Store) UpdateFromAPI(incoming Config) (Config, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	current := s.Get()
	incoming.Server.ProxyURL = strings.TrimSpace(incoming.Server.ProxyURL)
	if maskedCredential(incoming.Server.ProxyURL) {
		if current.Server.ProxyURL != "" && (incoming.Server.ProxyURL == MaskProxyURL(current.Server.ProxyURL) || incoming.Server.ProxyURL == "[REDACTED]") {
			incoming.Server.ProxyURL = current.Server.ProxyURL
		} else {
			return Config{}, errors.New("server.proxyUrl: replace masked proxyUrl with a real URL")
		}
	}
	existing := make(map[string]*ProviderConfig, len(current.Providers))
	for i := range current.Providers {
		p := &current.Providers[i]
		existing[p.ID] = p
	}
	for i := range incoming.Providers {
		p := &incoming.Providers[i]
		if err := ResolveProviderCredentials(p, existing[p.ID], false); err != nil {
			return Config{}, err
		}
	}

	if err := s.saveLocked(incoming); err != nil {
		return Config{}, err
	}
	return s.Get(), nil
}

const maxConfigTransferBytes = 2 << 20

func sanitizeExportedBaseURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	const acctPlaceholder = "{accountId}"
	sentinel := "byomaccountid"
	for strings.Contains(raw, sentinel) {
		sentinel += "x"
	}
	work := raw
	hasPlaceholder := strings.Contains(work, acctPlaceholder)
	if hasPlaceholder {
		work = strings.ReplaceAll(work, acctPlaceholder, sentinel)
	}
	u, err := url.Parse(work)
	if err != nil {
		if idx := strings.IndexAny(raw, "?#"); idx >= 0 {
			return raw[:idx]
		}
		return raw
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	cleaned := u.String()
	if hasPlaceholder {
		cleaned = strings.ReplaceAll(cleaned, sentinel, acctPlaceholder)
	}
	return cleaned
}

// ExportRedactedConfig exports configuration without credential values or local
// access-control settings. It never reads separately stored OAuth tokens.
func (s *Store) ExportRedactedConfig(format string) ([]byte, error) {
	cfg := s.Get()
	for i := range cfg.Providers {
		cfg.Providers[i].BaseURL = sanitizeExportedBaseURL(cfg.Providers[i].BaseURL)
		cfg.Providers[i].APIKey = NewSecret("")
		for name := range cfg.Providers[i].CustomHeaders {
			cfg.Providers[i].CustomHeaders[name] = ""
		}
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	for section, names := range map[string][]string{
		"server":      {"allowInsecureLan", "proxyUrl"},
		"antigravity": {"unlockOrchestrator", "extraOrchestrators"},
	} {
		var object map[string]json.RawMessage
		if err := json.Unmarshal(fields[section], &object); err != nil {
			return nil, err
		}
		for _, name := range names {
			delete(object, name)
		}
		fields[section], err = json.Marshal(object)
		if err != nil {
			return nil, err
		}
	}
	raw, err = json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "json":
		return raw, nil
	case "base64":
		return []byte(base64.StdEncoding.EncodeToString(raw)), nil
	default:
		return nil, fmt.Errorf("unknown export format %q", format)
	}
}

// ImportConfig atomically merges or replaces the vault configuration while
// preserving local-only controls, paths, and same-origin credential bindings.
func (s *Store) ImportConfig(data []byte, mode string) (Config, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = "merge"
	}
	if mode != "merge" && mode != "replace" {
		return Config{}, fmt.Errorf("unknown import mode %q", mode)
	}
	if len(data) > maxConfigTransferBytes {
		return Config{}, errors.New("config import exceeds 2 MiB")
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return Config{}, errors.New("config import is empty")
	}
	if data[0] != '{' {
		encoded := string(data)
		if data[0] == '"' {
			if err := json.Unmarshal(data, &encoded); err != nil {
				return Config{}, errors.New("invalid encoded config")
			}
		}
		decoded, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(encoded))
		if err != nil {
			return Config{}, errors.New("invalid base64 config")
		}
		if len(decoded) > maxConfigTransferBytes {
			return Config{}, errors.New("decoded config import exceeds 2 MiB")
		}
		data = bytes.TrimSpace(decoded)
	}
	if len(data) == 0 || data[0] != '{' {
		return Config{}, errors.New("config import must be a JSON object")
	}
	var incoming Config
	if err := json.Unmarshal(data, &incoming); err != nil {
		return Config{}, fmt.Errorf("invalid config JSON: %w", err)
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	current := s.Get()
	existing := make(map[string]*ProviderConfig, len(current.Providers))
	for i := range current.Providers {
		existing[current.Providers[i].ID] = &current.Providers[i]
	}
	seenProviders := make(map[string]bool)
	importedModels := make(map[string]bool)
	for i := range incoming.Providers {
		p := &incoming.Providers[i]
		p.ID = strings.TrimSpace(p.ID)
		if seenProviders[p.ID] {
			return Config{}, fmt.Errorf("duplicate provider id %q", p.ID)
		}
		seenProviders[p.ID] = true
		for j := range p.Models {
			p.Models[j].ID = strings.TrimSpace(p.Models[j].ID)
			key := p.ID + "\x00" + p.Models[j].ID
			if importedModels[key] {
				return Config{}, fmt.Errorf("duplicate model id %q for provider %q", p.Models[j].ID, p.ID)
			}
			importedModels[key] = true
		}
		if err := ResolveProviderCredentials(p, existing[p.ID], false); err != nil {
			return Config{}, err
		}
	}
	next := incoming
	if mode == "merge" {
		next = mergeTransferredConfig(current, incoming, importedModels)
	}
	next.Server.AllowInsecureLAN = current.Server.AllowInsecureLAN
	next.Server.ProxyURL = current.Server.ProxyURL
	next.Antigravity.UnlockOrchestrator = current.Antigravity.UnlockOrchestrator
	next.Antigravity.ExtraOrchestrators = cloneStrings(current.Antigravity.ExtraOrchestrators)
	next.Antigravity.SettingsPath = current.Antigravity.SettingsPath
	next.Antigravity.IDESettingsPath = current.Antigravity.IDESettingsPath
	next.Antigravity.HubSettingsPath = current.Antigravity.HubSettingsPath
	if err := s.saveLocked(next); err != nil {
		return Config{}, err
	}
	return s.Get(), nil
}

func mergeTransferredConfig(current, incoming Config, importedModels map[string]bool) Config {
	next := cloneConfig(current)
	indices := make(map[string]int, len(next.Providers))
	for i, p := range next.Providers {
		indices[p.ID] = i
	}
	for _, p := range incoming.Providers {
		if i, found := indices[p.ID]; found {
			models := append([]ModelConfig(nil), next.Providers[i].Models...)
			modelIndices := make(map[string]int, len(models))
			for j, m := range models {
				modelIndices[m.ID] = j
			}
			for _, m := range p.Models {
				if j, ok := modelIndices[m.ID]; ok {
					models[j] = m
				} else {
					modelIndices[m.ID] = len(models)
					models = append(models, m)
				}
			}
			p.Models = models
			next.Providers[i] = p
		} else {
			indices[p.ID] = len(next.Providers)
			next.Providers = append(next.Providers, p)
		}
	}
	// Keep aliases of untouched models stable, then disambiguate imported ones.
	used := make(map[string]bool)
	for _, p := range next.Providers {
		for _, m := range p.Models {
			if !importedModels[p.ID+"\x00"+m.ID] {
				used[m.Alias] = true
			}
		}
	}
	for i := range next.Providers {
		p := &next.Providers[i]
		for j := range p.Models {
			m := &p.Models[j]
			if !importedModels[p.ID+"\x00"+m.ID] {
				continue
			}
			alias := strings.TrimSpace(m.Alias)
			if alias == "" {
				alias = SanitizeModelAlias(m.ID)
			}
			if used[alias] {
				base := SanitizeModelAlias(p.ID) + "-" + alias
				alias = base
				for n := 2; used[alias]; n++ {
					alias = fmt.Sprintf("%s-%d", base, n)
				}
			}
			m.Alias = alias
			used[alias] = true
		}
	}
	mergeTransferredRouting(&next.Routing, incoming.Routing)
	next.Antigravity.ExposeTierAliases = next.Antigravity.ExposeTierAliases || incoming.Antigravity.ExposeTierAliases
	next.Antigravity.EnableContextTrim = next.Antigravity.EnableContextTrim || incoming.Antigravity.EnableContextTrim
	return next
}

func mergeTransferredRouting(dst *RoutingConfig, src RoutingConfig) {
	for _, pair := range []struct {
		dst *string
		src string
	}{
		{&dst.DefaultModel, src.DefaultModel}, {&dst.BackgroundModel, src.BackgroundModel},
		{&dst.BackgroundEffort, src.BackgroundEffort}, {&dst.CompactionEffort, src.CompactionEffort},
		{&dst.MultimodalModel, src.MultimodalModel},
	} {
		if strings.TrimSpace(pair.src) != "" {
			*pair.dst = pair.src
		}
	}
	if dst.TierMap == nil {
		dst.TierMap = make(map[string]string)
	}
	for k, v := range src.TierMap {
		dst.TierMap[k] = v
	}
	if dst.SubagentRoutes == nil {
		dst.SubagentRoutes = make(map[string]SubagentRouteConfig)
	}
	for k, v := range src.SubagentRoutes {
		dst.SubagentRoutes[k] = v
	}
	if src.SubagentRoutingEnabled != nil {
		dst.SubagentRoutingEnabled = boolPtr(*src.SubagentRoutingEnabled)
	}
	dst.FallbackOrder = appendUniqueStrings(dst.FallbackOrder, src.FallbackOrder)
	if len(src.FallbackPools) > 0 {
		if dst.FallbackPools == nil {
			dst.FallbackPools = make(map[string]FallbackPoolConfig, len(src.FallbackPools))
		}
		for name, pool := range src.FallbackPools {
			existingPool, exists := dst.FallbackPools[name]
			mergedModels := appendUniqueStrings(existingPool.Models, pool.Models)
			var isolated *bool
			if pool.Isolated != nil {
				isolated = boolPtr(*pool.Isolated)
			} else if exists && existingPool.Isolated != nil {
				isolated = boolPtr(*existingPool.Isolated)
			}
			dst.FallbackPools[name] = FallbackPoolConfig{
				Models:   mergedModels,
				Isolated: isolated,
			}
		}
	}
	dst.FallbackOnStatuses = appendUniqueStrings(dst.FallbackOnStatuses, src.FallbackOnStatuses)
	dst.BackgroundGuard = dst.BackgroundGuard || src.BackgroundGuard
	dst.MultimodalAutoRoute = dst.MultimodalAutoRoute || src.MultimodalAutoRoute
	dst.FallbackEnabled = dst.FallbackEnabled || src.FallbackEnabled
	dst.PromptCacheControl = dst.PromptCacheControl || src.PromptCacheControl
}

func appendUniqueStrings(dst, src []string) []string {
	seen := make(map[string]bool, len(dst)+len(src))
	for _, s := range dst {
		seen[s] = true
	}
	for _, s := range src {
		if !seen[s] {
			dst = append(dst, s)
			seen[s] = true
		}
	}
	return dst
}

func (s *Store) writeAtomic(cfg Config) error {
	dir := filepath.Dir(s.path)
	if err := ensureSafeDir(dir); err != nil {
		return err
	}
	if err := rejectSymlink(s.path); err != nil {
		return err
	}

	pc := toPersisted(cfg)
	data, err := json.MarshalIndent(pc, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if runtime.GOOS != "windows" {
		if err := tmp.Chmod(0o600); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		return fmt.Errorf("atomic rename config: %w", err)
	}
	cleanup = false
	return nil
}

func ensureSafeDir(dir string) error {
	info, err := os.Lstat(dir)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlink config directory: %s", dir)
		}
		if !info.IsDir() {
			return fmt.Errorf("config path is not a directory: %s", dir)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(dir, 0o700)
	}
	return nil
}

func rejectSymlink(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing symlink file for security: %s", path)
	}
	return nil
}

func toPersisted(cfg Config) persistedConfig {
	providers := make([]persistedProvider, len(cfg.Providers))
	for i, p := range cfg.Providers {
		providers[i] = persistedProvider{
			ID:            p.ID,
			Name:          p.Name,
			Enabled:       p.Enabled,
			API:           p.API,
			BaseURL:       p.BaseURL,
			AuthType:      p.AuthType,
			APIKeyRaw:     p.APIKey.Expose(),
			AccountID:     p.AccountID,
			FastMode:      p.FastMode,
			CustomHeaders: cloneMap(p.CustomHeaders),
			Source:        p.Source,
			Models:        append([]ModelConfig{}, p.Models...),
		}
	}
	return persistedConfig{
		SchemaVersion: cfg.SchemaVersion,
		Server: persistedServerConfig{
			Host:             cfg.Server.Host,
			Port:             cfg.Server.Port,
			ProxyURL:         cfg.Server.ProxyURL,
			AllowInsecureLAN: cfg.Server.AllowInsecureLAN,
			ReadTimeoutSec:   cfg.Server.ReadTimeoutSec,
			WriteTimeoutSec:  cfg.Server.WriteTimeoutSec,
			UpstreamTimeout:  cfg.Server.UpstreamTimeout,
			LogPrompts:       cfg.Server.LogPrompts,
		},
		Providers:   providers,
		Routing:     cfg.Routing,
		Guardrails:  cfg.Guardrails,
		Antigravity: cfg.Antigravity,
		Update:      cfg.Update,
		UpdatedAt:   cfg.UpdatedAt,
	}
}

func fromPersisted(pc persistedConfig) Config {
	providers := make([]ProviderConfig, len(pc.Providers))
	for i, p := range pc.Providers {
		providers[i] = ProviderConfig{
			ID:            p.ID,
			Name:          p.Name,
			Enabled:       p.Enabled,
			API:           p.API,
			BaseURL:       p.BaseURL,
			AuthType:      p.AuthType,
			APIKey:        NewSecret(p.APIKeyRaw),
			AccountID:     p.AccountID,
			FastMode:      p.FastMode,
			CustomHeaders: cloneMap(p.CustomHeaders),
			Source:        p.Source,
			Models:        append([]ModelConfig{}, p.Models...),
		}
	}
	return Config{
		SchemaVersion: pc.SchemaVersion,
		Server: ServerConfig{
			Host:             pc.Server.Host,
			Port:             pc.Server.Port,
			ProxyURL:         pc.Server.ProxyURL,
			AllowInsecureLAN: pc.Server.AllowInsecureLAN,
			ReadTimeoutSec:   pc.Server.ReadTimeoutSec,
			WriteTimeoutSec:  pc.Server.WriteTimeoutSec,
			UpstreamTimeout:  pc.Server.UpstreamTimeout,
			LogPrompts:       pc.Server.LogPrompts,
		},
		Providers:   providers,
		Routing:     pc.Routing,
		Guardrails:  pc.Guardrails,
		Antigravity: pc.Antigravity,
		Update:      pc.Update,
		UpdatedAt:   pc.UpdatedAt,
	}
}

func applyDefaults(cfg *Config) {
	def := DefaultConfig()
	if cfg.SchemaVersion == 0 {
		cfg.SchemaVersion = CurrentSchemaVer
	}
	if cfg.Server.Host == "" {
		cfg.Server.Host = def.Server.Host
	}
	if cfg.Server.Port == 0 {
		cfg.Server.Port = def.Server.Port
	}
	if cfg.Server.ReadTimeoutSec == 0 {
		cfg.Server.ReadTimeoutSec = def.Server.ReadTimeoutSec
	}
	if cfg.Server.WriteTimeoutSec == 0 {
		cfg.Server.WriteTimeoutSec = def.Server.WriteTimeoutSec
	}
	if cfg.Server.UpstreamTimeout == 0 {
		cfg.Server.UpstreamTimeout = def.Server.UpstreamTimeout
	}
	if cfg.Routing.TierMap == nil {
		cfg.Routing.TierMap = map[string]string{}
	}
	if cfg.Routing.SubagentRoutes == nil {
		cfg.Routing.SubagentRoutes = map[string]SubagentRouteConfig{}
	}
	if cfg.Routing.SubagentRoutingEnabled == nil {
		cfg.Routing.SubagentRoutingEnabled = boolPtr(true)
	}
	if cfg.Guardrails.MaxRequestsPerMinute <= 0 {
		cfg.Guardrails.MaxRequestsPerMinute = def.Guardrails.MaxRequestsPerMinute
	}
	if cfg.Guardrails.MaxConcurrent == 0 {
		cfg.Guardrails.MaxConcurrent = def.Guardrails.MaxConcurrent
	}
	if cfg.Guardrails.BreakerFailureLimit == 0 {
		cfg.Guardrails.BreakerFailureLimit = def.Guardrails.BreakerFailureLimit
	}
	if cfg.Guardrails.BreakerCooldownSec == 0 {
		cfg.Guardrails.BreakerCooldownSec = def.Guardrails.BreakerCooldownSec
	}
	cfg.Update.Mode = strings.ToLower(strings.TrimSpace(cfg.Update.Mode))
	if cfg.Update.Mode == "" {
		cfg.Update.Mode = def.Update.Mode
	}
	if cfg.Update.CheckIntervalHours == 0 {
		cfg.Update.CheckIntervalHours = def.Update.CheckIntervalHours
	}
	sanitizeLegacySources(cfg)
}

// sanitizeLegacySources migrates legacy provider sources and strips retired
// model tags on load/save without ever dropping providers, models, or API keys.
func sanitizeLegacySources(cfg *Config) {
	const legacySource = "omp"
	for i := range cfg.Providers {
		p := &cfg.Providers[i]
		if strings.EqualFold(strings.TrimSpace(p.Source), legacySource) {
			p.Source = "manual"
		}
		for j := range p.Models {
			m := &p.Models[j]
			if len(m.Tags) == 0 {
				continue
			}
			filtered := make([]string, 0, len(m.Tags))
			changed := false
			for _, tag := range m.Tags {
				if strings.EqualFold(strings.TrimSpace(tag), legacySource) {
					changed = true
					continue
				}
				filtered = append(filtered, tag)
			}
			if changed {
				if len(filtered) == 0 {
					m.Tags = nil
				} else {
					m.Tags = filtered
				}
			}
		}
	}
}

func cloneConfig(cfg Config) Config {
	out := cfg
	out.Providers = make([]ProviderConfig, len(cfg.Providers))
	for i, p := range cfg.Providers {
		cp := p
		cp.CustomHeaders = cloneMap(p.CustomHeaders)
		cp.Models = make([]ModelConfig, len(p.Models))
		for j, m := range p.Models {
			cm := m
			cm.Inputs = append([]string{}, m.Inputs...)
			cm.Roles = append([]string{}, m.Roles...)
			cm.Tags = append([]string{}, m.Tags...)
			cm.Thinking.Efforts = append([]string{}, m.Thinking.Efforts...)
			if m.Pricing != nil {
				pricing := *m.Pricing
				cm.Pricing = &pricing
			}
			cp.Models[j] = cm
		}
		out.Providers[i] = cp
	}
	out.Routing.TierMap = cloneMap(cfg.Routing.TierMap)
	if cfg.Routing.SubagentRoutingEnabled != nil {
		out.Routing.SubagentRoutingEnabled = boolPtr(*cfg.Routing.SubagentRoutingEnabled)
	}
	if cfg.Routing.SubagentRoutes != nil {
		out.Routing.SubagentRoutes = make(map[string]SubagentRouteConfig, len(cfg.Routing.SubagentRoutes))
		for mode, route := range cfg.Routing.SubagentRoutes {
			out.Routing.SubagentRoutes[mode] = route
		}
	}
	out.Routing.FallbackOrder = cloneStrings(cfg.Routing.FallbackOrder)
	if cfg.Routing.FallbackPools != nil {
		out.Routing.FallbackPools = make(map[string]FallbackPoolConfig, len(cfg.Routing.FallbackPools))
		for name, pool := range cfg.Routing.FallbackPools {
			cp := FallbackPoolConfig{
				Models: cloneStrings(pool.Models),
			}
			if pool.Isolated != nil {
				cp.Isolated = boolPtr(*pool.Isolated)
			}
			out.Routing.FallbackPools[name] = cp
		}
	}
	out.Routing.FallbackOnStatuses = cloneStrings(cfg.Routing.FallbackOnStatuses)
	out.Antigravity.ExtraOrchestrators = cloneStrings(cfg.Antigravity.ExtraOrchestrators)
	out.Antigravity.SyncedModels = cloneStrings(cfg.Antigravity.SyncedModels)
	return out
}

// cloneStrings copies a string slice, keeping nil as nil so an unset list does
// not turn into an empty one on the JSON wire.
func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func cloneMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

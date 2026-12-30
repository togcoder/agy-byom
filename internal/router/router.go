package router

import (
	"fmt"
	"slices"
	"strings"

	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
)

type ResolvedTarget struct {
	Provider       config.ProviderConfig
	Model          config.ModelConfig
	Ref            string // "provider/model"
	Reason         string // "direct", "tier:flash", "background-guard", "multimodal-reroute", "default", "fallback"
	EffortOverride string
	SubagentMode   string
	SkipCache      bool
}

type Plan struct {
	Primary   ResolvedTarget
	Fallbacks []ResolvedTarget
}

type ModelIndex struct {
	catalog            map[string]ResolvedTarget
	prefix             string
	unlockOrchestrator bool
}

func NewModelIndex(cfg config.Config) *ModelIndex {
	return &ModelIndex{
		catalog:            buildCatalog(cfg),
		prefix:             cfg.Antigravity.ModelPrefix,
		unlockOrchestrator: cfg.Antigravity.UnlockOrchestrator,
	}
}

func (i *ModelIndex) ResolveExplicit(requestedModel string) (ResolvedTarget, bool) {
	if i == nil {
		return ResolvedTarget{}, false
	}
	key := i.cleanRequestedModel(requestedModel)
	if key == "" {
		return ResolvedTarget{}, false
	}
	return lookupTarget(i.catalog, key)
}

func (i *ModelIndex) IsExplicitlyConfigured(requestedModel string) bool {
	if i == nil {
		return false
	}
	if _, ok := i.ResolveExplicit(requestedModel); ok {
		return true
	}
	return i.unlockOrchestrator && isOrchestratorPlaceholder(i.cleanRequestedModel(requestedModel))
}

func (i *ModelIndex) cleanRequestedModel(raw string) string {
	return cleanRequestedModel(raw, i.prefix, i.catalog)
}

// Resolve computes the primary target and ordered fallback chain for an incoming
// Gemini request based on requested model ID, tier map, background guard,
// multimodal requirements, and live circuit-breaker health.
func Resolve(cfg config.Config, requestedModel string, sig protocol.RequestSignals, guard *Guard) (Plan, error) {
	return ResolveWithIndex(cfg, NewModelIndex(cfg), requestedModel, sig, guard)
}

// ResolveWithIndex resolves a request using a caller-supplied ModelIndex so
// request handlers can reuse a single catalog build across preflight checks and routing.
func ResolveWithIndex(cfg config.Config, index *ModelIndex, requestedModel string, sig protocol.RequestSignals, guard *Guard) (Plan, error) {
	if index == nil {
		// Build catalog index before normalizing the request so an exact configured
		// provider/model ref always wins over a colliding ModelPrefix.
		index = NewModelIndex(cfg)
	}
	catalog := index.catalog
	if len(catalog) == 0 {
		return Plan{}, fmt.Errorf("no enabled providers or models configured")
	}
	reqClean := index.cleanRequestedModel(requestedModel)

	var primary *ResolvedTarget

	// 1. Background request guard (e.g., conversation title, /compact, /btw)
	background := cfg.Routing.BackgroundGuard && isBackgroundUtilityRequest(reqClean, sig)
	if background {
		if target, ok := lookupTarget(catalog, cfg.Routing.BackgroundModel); ok {
			t := target
			t.Reason = "background-guard"
			t.EffortOverride = cfg.Routing.BackgroundEffort
			if t.EffortOverride == "" {
				t.EffortOverride = "minimal"
			}
			primary = &t
		}
	}

	subagentMode := NormalizeSubagentMode(sig.SubagentMode)
	var subagentEffort string
	if primary == nil {
		if route, ok := ResolveSubagentRoute(cfg, subagentMode); ok {
			subagentEffort = route.Effort
			if route.Model != "" {
				if target, found := lookupTarget(catalog, route.Model); found {
					t := target
					t.Reason = "subagent:" + subagentMode
					t.EffortOverride = route.Effort
					primary = &t
				}
			}
		}
	}

	// 2. Direct lookup by ref, alias, or model ID
	if primary == nil && reqClean != "" {
		if target, ok := lookupTarget(catalog, reqClean); ok {
			t := target
			t.Reason = "direct"
			primary = &t
		}
	}

	// 2b. Orchestrator placeholder: Antigravity's tier-gated "Orchestrator" picker
	// row (gemini-pro-orchestrator / gemini-pro-coordinator) is injected into the
	// catalog by agy-byom so the mode works on any tier. Route it to the first
	// enabled orchestrator-role BYOM model; planner/executor pins override this.
	if primary == nil && cfg.Antigravity.UnlockOrchestrator && isOrchestratorPlaceholder(reqClean) {
		for _, p := range cfg.Providers {
			if !p.Enabled {
				continue
			}
			for _, m := range p.Models {
				if !m.Enabled || !m.AllowsRole("orchestrator") {
					continue
				}
				if target, ok := lookupTarget(catalog, p.ID+"/"+m.ID); ok {
					t := target
					t.Reason = "orchestrator-placeholder"
					if m.Reasoning && t.EffortOverride == "" {
						t.EffortOverride = "high"
					}
					primary = &t
					break
				}
			}
			if primary != nil {
				break
			}
		}
	}

	// 3. Tier routing (flash / flash_lite / pro / smart aliases)
	if primary == nil {
		if tierKey := detectTierKey(reqClean); tierKey != "" {
			if mapped := cfg.Routing.TierMap[tierKey]; mapped != "" {
				if target, ok := lookupTarget(catalog, mapped); ok {
					t := target
					t.Reason = "tier:" + tierKey
					primary = &t
				}
			}
		}
	}

	// 4. Default route
	if primary == nil {
		if target, ok := lookupTarget(catalog, cfg.Routing.DefaultModel); ok {
			t := target
			t.Reason = "default"
			primary = &t
		} else {
			// Fallback to first enabled model in catalog
			for _, p := range cfg.Providers {
				if !p.Enabled {
					continue
				}
				for _, m := range p.Models {
					if m.Enabled {
						t := ResolvedTarget{
							Provider: p,
							Model:    m,
							Ref:      p.ID + "/" + m.ID,
							Reason:   "default",
						}
						primary = &t
						break
					}
				}
				if primary != nil {
					break
				}
			}
		}
	}

	if primary == nil {
		return Plan{}, fmt.Errorf("could not resolve target model for %q", requestedModel)
	}

	if subagentEffort != "" && (primary.EffortOverride == "" || primary.Reason == "orchestrator-placeholder") {
		primary.EffortOverride = subagentEffort
	}

	// 5. Multimodal auto-routing: if request has image/video and primary lacks it,
	// transparently reroute to a capable target, preferring configured fallbacks.
	needsImage := sig.HasImage && !primary.Model.SupportsMedia("image")
	needsVideo := sig.HasVideo && !primary.Model.SupportsMedia("video")
	// Unsupported audio degrades to a text note, so it is a preference: look for
	// a target that also hears, but never give up an image or video reroute.
	needsAudio := sig.HasAudio && !hearsAudio(primary.Provider, primary.Model)
	required := needsImage || needsVideo || !takesAudioMP4(sig, primary.Provider, primary.Model)
	if cfg.Routing.MultimodalAutoRoute && (required || needsAudio) {
		allowFallbackSearch := strings.HasPrefix(primary.Reason, "subagent:") && cfg.Routing.FallbackEnabled
		mm, ok := findMultimodalTarget(cfg, catalog, sig, guard, allowFallbackSearch)
		if !ok && required && sig.HasAudio {
			deaf := sig
			deaf.HasAudio = false
			mm, ok = findMultimodalTarget(cfg, catalog, deaf, guard, allowFallbackSearch)
		}
		if ok {
			mm.EffortOverride = primary.EffortOverride
			primary = &mm
		}
	}

	primary.SubagentMode = subagentMode

	// 6. Build fallback list
	var fallbacks []ResolvedTarget
	if cfg.Routing.FallbackEnabled {
		seen := map[string]bool{primary.Ref: true}
		appendFallback := func(ref string) {
			if target, ok := lookupTarget(catalog, ref); ok && !seen[target.Ref] {
				if sig.HasVideo && !target.Model.SupportsMedia("video") {
					return
				}
				if sig.HasImage && !target.Model.SupportsMedia("image") {
					return
				}
				if !takesAudioMP4(sig, target.Provider, target.Model) {
					return
				}
				seen[target.Ref] = true
				target.Reason = "fallback"
				fallbacks = append(fallbacks, target)
			}
		}

		poolIsolated := false
		if pool, inPool := findFallbackPool(cfg, primary.Ref); inPool {
			for _, ref := range pool.Models {
				// Full refs only: a bare ID or alias could name another pool's model.
				if target, ok := lookupTarget(catalog, ref); ok && strings.EqualFold(target.Ref, strings.TrimSpace(ref)) {
					appendFallback(ref)
				}
			}
			poolIsolated = pool.IsIsolated()
		}
		// Pool members keep precedence over spillover, so each group is ordered
		// on its own.
		pooled := len(fallbacks)

		if !poolIsolated {
			for _, ref := range cfg.Routing.FallbackOrder {
				appendFallback(ref)
			}
			// Add any remaining enabled models not already in fallback order
			for _, p := range cfg.Providers {
				if !p.Enabled {
					continue
				}
				for _, m := range p.Models {
					if !m.Enabled {
						continue
					}
					ref := p.ID + "/" + m.ID
					if seen[ref] {
						continue
					}
					if sig.HasVideo && !m.SupportsMedia("video") {
						continue
					}
					if sig.HasImage && !m.SupportsMedia("image") {
						continue
					}
					if !takesAudioMP4(sig, p, m) {
						continue
					}
					seen[ref] = true
					fallbacks = append(fallbacks, ResolvedTarget{
						Provider: p,
						Model:    m,
						Ref:      ref,
						Reason:   "fallback",
					})
				}
			}
		}
		if sig.HasAudio {
			preferAudio(fallbacks[:pooled])
			preferAudio(fallbacks[pooled:])
		}
	}

	for i := range fallbacks {
		fallbacks[i].SubagentMode = subagentMode
		if fallbacks[i].EffortOverride == "" {
			fallbacks[i].EffortOverride = primary.EffortOverride
		}
	}

	// If primary provider's circuit breaker is currently open and a healthy fallback exists,
	// promote the first healthy fallback immediately to avoid wasting latency.
	if guard != nil && !guard.AllowProvider(primary.Provider.ID) && len(fallbacks) > 0 {
		for i, fb := range fallbacks {
			if guard.AllowProvider(fb.Provider.ID) {
				oldPrimary := *primary
				fb.Reason = "breaker-failover"
				primary = &fb
				fallbacks = append(fallbacks[:i], fallbacks[i+1:]...)
				fallbacks = append(fallbacks, oldPrimary)
				break
			}
		}
	}

	if sig.IsCompaction {
		globalEffort := strings.TrimSpace(cfg.Routing.CompactionEffort)
		if globalEffort == "" && cfg.Routing.BackgroundGuard {
			globalEffort = strings.TrimSpace(cfg.Routing.BackgroundEffort)
		}
		if globalEffort == "" {
			globalEffort = "minimal"
		}
		primary.EffortOverride = globalEffort
		if modelEffort := strings.TrimSpace(primary.Model.CompactionEffort); modelEffort != "" {
			primary.EffortOverride = modelEffort
		}
		for i := range fallbacks {
			fallbacks[i].EffortOverride = globalEffort
			if modelEffort := strings.TrimSpace(fallbacks[i].Model.CompactionEffort); modelEffort != "" {
				fallbacks[i].EffortOverride = modelEffort
			}
		}
	}
	primary.SkipCache = sig.IsCompaction || background
	for i := range fallbacks {
		fallbacks[i].SkipCache = primary.SkipCache
	}
	return Plan{
		Primary:   *primary,
		Fallbacks: fallbacks,
	}, nil
}

// hearsAudio reports whether m declares audio and its dialect can send it.
func hearsAudio(p config.ProviderConfig, m config.ModelConfig) bool {
	return m.SupportsMedia("audio") && len(protocol.AudioInputMIMETypes(p.API, p.AuthType)) > 0
}

// preferAudio moves targets that accept audio to the front, keeping the
// configured order otherwise.
func preferAudio(targets []ResolvedTarget) {
	rank := func(t ResolvedTarget) int {
		if hearsAudio(t.Provider, t.Model) {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(targets, func(a, b ResolvedTarget) int { return rank(a) - rank(b) })
}

// takesAudioMP4 reports whether m can receive the request's sound-bearing MP4
// clips, if it has any: as video, or as audio on a dialect that forwards
// audio/mp4.
func takesAudioMP4(sig protocol.RequestSignals, p config.ProviderConfig, m config.ModelConfig) bool {
	return !sig.HasAudioMP4 || m.SupportsMedia("video") ||
		m.SupportsMedia("audio") && protocol.ForwardsAudioMP4Video(p.API, p.AuthType)
}

func findMultimodalTarget(cfg config.Config, catalog map[string]ResolvedTarget, sig protocol.RequestSignals, guard *Guard, allowFallbackSearch bool) (ResolvedTarget, bool) {
	capable := func(target ResolvedTarget) bool {
		return (!sig.HasImage || target.Model.SupportsMedia("image")) &&
			(!sig.HasAudio || hearsAudio(target.Provider, target.Model)) &&
			(!sig.HasVideo || target.Model.SupportsMedia("video")) &&
			takesAudioMP4(sig, target.Provider, target.Model)
	}

	// Preserve the configured multimodal target for every request. Broader
	// fallback scanning is opt-in to an explicit subagent route and the existing
	// fallback policy; ordinary traffic keeps its configured route otherwise.
	if target, ok := lookupTarget(catalog, cfg.Routing.MultimodalModel); ok && capable(target) {
		target.Reason = "multimodal-reroute"
		return target, true
	}
	if !allowFallbackSearch {
		return ResolvedTarget{}, false
	}

	providerOpen := make(map[string]bool)
	if guard != nil {
		providerIDs := make([]string, 0, len(cfg.Providers))
		seenProviders := make(map[string]bool, len(cfg.Providers))
		for _, provider := range cfg.Providers {
			if !seenProviders[provider.ID] {
				providerIDs = append(providerIDs, provider.ID)
				seenProviders[provider.ID] = true
			}
		}
		for _, health := range guard.Snapshot(providerIDs) {
			providerOpen[health.ProviderID] = health.State == BreakerOpen
		}
	}
	seenTargets := make(map[string]bool)
	var backup ResolvedTarget
	hasBackup := false
	consider := func(ref string) (ResolvedTarget, bool) {
		target, ok := lookupTarget(catalog, ref)
		if !ok || seenTargets[target.Ref] || !capable(target) {
			return ResolvedTarget{}, false
		}
		seenTargets[target.Ref] = true
		target.Reason = "multimodal-reroute"
		if guard == nil || !providerOpen[target.Provider.ID] {
			return target, true
		}
		if !hasBackup {
			backup = target
			hasBackup = true
		}
		return ResolvedTarget{}, false
	}

	for _, ref := range cfg.Routing.FallbackOrder {
		if target, ok := consider(ref); ok {
			return target, true
		}
	}
	for _, provider := range cfg.Providers {
		if !provider.Enabled {
			continue
		}
		for _, model := range provider.Models {
			if !model.Enabled {
				continue
			}
			if target, ok := consider(provider.ID + "/" + model.ID); ok {
				return target, true
			}
		}
	}
	return backup, hasBackup
}

func buildCatalog(cfg config.Config) map[string]ResolvedTarget {
	out := make(map[string]ResolvedTarget)
	// put indexes one lookup key, keeping the first enabled provider on a
	// collision: a raw model ID shared by two providers must route
	// deterministically to the first, while "provider/model" refs stay unique
	// and can always disambiguate.
	put := func(key string, t ResolvedTarget) {
		key = strings.ToLower(strings.TrimSpace(key))
		if key == "" {
			return
		}
		if _, exists := out[key]; exists {
			return
		}
		out[key] = t
	}
	// Full provider/model refs first so they always win over another
	// provider's bare ID or alias that happens to match the same string.
	for _, p := range cfg.Providers {
		if !p.Enabled {
			continue
		}
		for _, m := range p.Models {
			if !m.Enabled {
				continue
			}
			put(p.ID+"/"+m.ID, ResolvedTarget{Provider: p, Model: m, Ref: p.ID + "/" + m.ID})
		}
	}
	for _, p := range cfg.Providers {
		if !p.Enabled {
			continue
		}
		for _, m := range p.Models {
			if !m.Enabled {
				continue
			}
			t := ResolvedTarget{Provider: p, Model: m, Ref: p.ID + "/" + m.ID}
			put(m.ID, t)
			put(m.Alias, t)
		}
	}
	// Secondary lookup for Google AI Studio models stored with a "models/" prefix
	// (cleanRequestedModel strips "models/" from incoming paths).
	for _, p := range cfg.Providers {
		if !p.Enabled {
			continue
		}
		for _, m := range p.Models {
			if !m.Enabled {
				continue
			}
			lowID := strings.ToLower(m.ID)
			trimmed := strings.TrimPrefix(lowID, "models/")
			if trimmed == "" || trimmed == lowID {
				continue
			}
			put(trimmed, ResolvedTarget{Provider: p, Model: m, Ref: p.ID + "/" + m.ID})
		}
	}
	return out
}

// IsExplicitlyConfiguredModel reports whether requestedModel directly matches a
// configured model ref, ID, alias, prefixed models/ ID, or enabled orchestrator
// placeholder. Unlike IsConfiguredModel, it never treats a tier-map match as an
// explicit model, so callers can distinguish native model IDs from tier aliases.
func IsExplicitlyConfiguredModel(cfg config.Config, requestedModel string) bool {
	return NewModelIndex(cfg).IsExplicitlyConfigured(requestedModel)
}

// ResolveExplicitModel resolves only a configured model ref, ID, or alias. It
// applies the same catalog-aware ModelPrefix normalization as Resolve, but does
// not consult tiers, defaults, placeholders, or fallback routing.
func ResolveExplicitModel(cfg config.Config, requestedModel string) (ResolvedTarget, bool) {
	return NewModelIndex(cfg).ResolveExplicit(requestedModel)
}

// IsConfiguredModel reports whether requestedModel resolves to a configured
// BYOM model, alias, orchestrator placeholder, or tier key.
func IsConfiguredModel(cfg config.Config, requestedModel string) bool {
	index := NewModelIndex(cfg)
	catalog := index.catalog
	reqClean := index.cleanRequestedModel(requestedModel)
	if reqClean == "" {
		return false
	}
	if _, ok := lookupTarget(catalog, reqClean); ok || cfg.Antigravity.UnlockOrchestrator && isOrchestratorPlaceholder(reqClean) {
		return true
	}
	if tierKey := detectTierKey(reqClean); tierKey != "" && cfg.Routing.TierMap[tierKey] != "" {
		if _, ok := lookupTarget(catalog, cfg.Routing.TierMap[tierKey]); ok {
			return true
		}
	}
	return false
}

func ResolveSubagentRoute(cfg config.Config, mode string) (config.SubagentRouteConfig, bool) {
	if !cfg.Routing.SubagentRoutingActive() {
		return config.SubagentRouteConfig{}, false
	}
	mode = NormalizeSubagentMode(mode)
	route, ok := cfg.Routing.SubagentRoutes[mode]
	if !ok {
		for key, candidate := range cfg.Routing.SubagentRoutes {
			if NormalizeSubagentMode(key) == mode {
				route, ok = candidate, true
				break
			}
		}
	}
	route.Effort = strings.ToLower(strings.TrimSpace(route.Effort))
	if !config.IsSubagentEffortSupported(route.Effort) {
		// A legacy value remains visible in Studio but is not sent upstream.
		route.Effort = ""
	}
	return route, ok && (route.Model != "" || route.Effort != "")
}

// NormalizeSubagentMode returns the canonical routing key for a subagent mode.
func NormalizeSubagentMode(mode string) string {
	mode = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(mode)), "_", "-")
	if mode == "custom" {
		return "self"
	}
	return mode
}

func lookupTarget(catalog map[string]ResolvedTarget, key string) (ResolvedTarget, bool) {
	k := strings.ToLower(strings.TrimSpace(key))
	if k == "" {
		return ResolvedTarget{}, false
	}
	t, ok := catalog[k]
	return t, ok
}

func cleanRequestedModel(raw, prefix string, catalog map[string]ResolvedTarget) string {
	s := strings.TrimSpace(raw)
	// Exact configured refs must win before removing Google's models/ path
	// prefix, which can also be a real provider ID.
	if _, ok := lookupTarget(catalog, s); ok {
		return s
	}
	s = strings.TrimPrefix(s, "models/")
	if _, ok := lookupTarget(catalog, s); ok {
		return s
	}
	if prefix != "" {
		s = strings.TrimPrefix(s, prefix)
	}
	return strings.TrimSpace(s)
}

func detectTierKey(req string) string {
	l := strings.ToLower(strings.TrimSpace(req))
	switch {
	case l == "flash_lite" || l == "flash-lite" || l == "byom-lite" ||
		strings.HasPrefix(l, "gemini-") && (strings.Contains(l, "flash-lite") || strings.Contains(l, "flash_lite")):
		return "flash_lite"
	case l == "flash" || l == "byom-fast" || l == "fast" ||
		strings.HasPrefix(l, "gemini-") && strings.Contains(l, "flash"):
		return "flash"
	case l == "pro" || l == "byom-pro" || l == "deep" || l == "max" ||
		(strings.HasPrefix(l, "gemini-") && (strings.Contains(l, "-pro") || strings.Contains(l, "neon") || strings.Contains(l, "carbon") || strings.Contains(l, "argon"))):
		return "pro"
	default:
		return ""
	}
}

// isOrchestratorPlaceholder reports whether req is Antigravity's special
// Orchestrator/coordinator mode selector rather than a real model.
func isOrchestratorPlaceholder(req string) bool {
	l := strings.ToLower(strings.TrimSpace(req))
	return l == "gemini-pro-coordinator" || l == "gemini-pro-orchestrator" ||
		strings.HasPrefix(l, "gemini-pro-orchestrator-")
}

// isBackgroundUtilityRequest detects lightweight non-interactive agent utility
// calls (conversation title generation, /compact summaries, /btw side-queries).
// Only the flash_lite tier is treated as background unconditionally; for any
// other model the request must be small AND match a utility hint, so real
// interactive turns on the user's chosen model are never rerouted or stripped
// of prompt-cache breakpoints by accident.
func isBackgroundUtilityRequest(reqModel string, sig protocol.RequestSignals) bool {
	l := strings.ToLower(reqModel)
	if l == "flash_lite" || strings.Contains(l, "flash-lite") || strings.Contains(l, "flash_lite") {
		return true
	}
	if sig.HasImage || sig.HasAudio || sig.HasVideo || sig.HasAudioMP4 || sig.HasTools || sig.ApproxInputTokens > 4000 {
		return false
	}
	sys := strings.ToLower(sig.SystemPreview)
	user := strings.ToLower(sig.LastUserPreview)
	combined := sys + "\n" + user

	utilityHints := []string{
		"generate a short title",
		"generate a concise title",
		"conversation title",
		"summarize the conversation",
		"compact summary",
		"title for this chat",
		"3-5 words title",
	}
	for _, hint := range utilityHints {
		if strings.Contains(sys, hint) || (sig.ApproxInputTokens <= 1500 && strings.Contains(combined, hint)) {
			return true
		}
	}
	return false
}

// findFallbackPool returns the pool listing primaryRef. Pool members match only
// as full provider/model refs, never by bare model ID or alias, so
// ValidateConfig's one-pool-per-ref rule also holds for resolved targets.
func findFallbackPool(cfg config.Config, primaryRef string) (config.FallbackPoolConfig, bool) {
	for _, pool := range cfg.Routing.FallbackPools {
		for _, ref := range pool.Models {
			if strings.EqualFold(strings.TrimSpace(ref), primaryRef) {
				return pool, true
			}
		}
	}
	return config.FallbackPoolConfig{}, false
}

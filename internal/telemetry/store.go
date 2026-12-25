package telemetry

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"time"
)

const maxRecentRequests = 200

// RequestEvent stores strictly redacted operational metadata (zero prompt/code content).
type RequestEvent struct {
	ID                string    `json:"id"`
	Timestamp         time.Time `json:"timestamp"`
	RequestedModel    string    `json:"requestedModel"`
	ProviderID        string    `json:"providerId"`
	AccountID         string    `json:"accountId,omitempty"`
	ModelID           string    `json:"modelId"`
	ModelRef          string    `json:"modelRef"`
	RouteReason       string    `json:"routeReason"`
	SubagentMode      string    `json:"subagentMode,omitempty"`
	Effort            string    `json:"effort,omitempty"`
	RequestedTier     string    `json:"requestedTier,omitempty"`
	ActualTier        string    `json:"actualTier,omitempty"`
	Stream            bool      `json:"stream"`
	FallbackUsed      bool      `json:"fallbackUsed,omitempty"`
	StatusCode        int       `json:"statusCode"`
	LatencyMs         int64     `json:"latencyMs"`
	TTFTMs            int64     `json:"ttftMs,omitempty"`
	InputTokens       int       `json:"inputTokens"`
	OutputTokens      int       `json:"outputTokens"`
	CacheReadTokens   int       `json:"cacheReadTokens"`
	CacheCreateTokens int       `json:"cacheCreateTokens"`
	CacheUnknown      bool      `json:"cacheUnknown,omitempty"` // upstream caches but reports no counts
	EstimatedCostUSD  float64   `json:"estimatedCostUsd"`
	ContextWindow     int       `json:"contextWindow,omitempty"`
	ErrorClass        string    `json:"errorClass,omitempty"`
	Error             string    `json:"error,omitempty"`
}

type ContextSnapshot struct {
	ModelRef      string  `json:"modelRef"`
	PromptTokens  int     `json:"promptTokens"`
	ContextWindow int     `json:"contextWindow"`
	FillPct       float64 `json:"fillPct"`
	Advice        string  `json:"advice"` // "healthy", "watch", "compact"
}

type SavingsSnapshot struct {
	TotalEquivUSD float64 `json:"totalEquivUsd"`
	CacheSavedUSD float64 `json:"cacheSavedUsd"`
	RefInputPerM  float64 `json:"refInputPerM"`
	RefOutputPerM float64 `json:"refOutputPerM"`
}

type ModelStats struct {
	ModelRef          string  `json:"modelRef"`
	ProviderID        string  `json:"providerId"`
	ModelID           string  `json:"modelId"`
	Requests          int64   `json:"requests"`
	Errors            int64   `json:"errors"`
	InputTokens       int64   `json:"inputTokens"`
	OutputTokens      int64   `json:"outputTokens"`
	CacheReadTokens   int64   `json:"cacheReadTokens"`
	CacheCreateTokens int64   `json:"cacheCreateTokens"`
	CacheUnknown      bool    `json:"cacheUnknown,omitempty"`
	CacheHitRatePct   float64 `json:"cacheHitRatePct"`
	AvgLatencyMs      int64   `json:"avgLatencyMs"`
	AvgTTFTMs         int64   `json:"avgTtftMs"`
	TotalLatencyMs    int64   `json:"totalLatencyMs"`
	TotalTTFTMs       int64   `json:"totalTtftMs"`
	TTFTCount         int64   `json:"ttftCount"`
	EstimatedCostUSD  float64 `json:"estimatedCostUsd"`
}

type SubagentStats struct {
	Mode           string    `json:"mode"`
	Requests       int64     `json:"requests"`
	Errors         int64     `json:"errors"`
	AvgLatencyMs   int64     `json:"avgLatencyMs"`
	TotalLatencyMs int64     `json:"totalLatencyMs"`
	LastModelRef   string    `json:"lastModelRef,omitempty"`
	LastEffort     string    `json:"lastEffort,omitempty"`
	LastRequestAt  time.Time `json:"lastRequestAt,omitempty"`
}

type ProviderStats struct {
	ProviderID        string  `json:"providerId"`
	Requests          int64   `json:"requests"`
	Errors            int64   `json:"errors"`
	InputTokens       int64   `json:"inputTokens"`
	OutputTokens      int64   `json:"outputTokens"`
	CacheReadTokens   int64   `json:"cacheReadTokens"`
	CacheCreateTokens int64   `json:"cacheCreateTokens"`
	CacheUnknown      bool    `json:"cacheUnknown,omitempty"`
	CacheHitRatePct   float64 `json:"cacheHitRatePct"`
	AvgLatencyMs      int64   `json:"avgLatencyMs"`
	AvgTTFTMs         int64   `json:"avgTtftMs"`
	EquivUSD          float64 `json:"equivUsd"`
	CacheSavedUSD     float64 `json:"cacheSavedUsd"`
	EstimatedCostUSD  float64 `json:"estimatedCostUsd"`
	ModelCount        int     `json:"modelCount"`
}

type AccountStats struct {
	ProviderID        string    `json:"providerId"`
	AccountID         string    `json:"accountId"`
	Requests          int64     `json:"requests"`
	Errors            int64     `json:"errors"`
	InputTokens       int64     `json:"inputTokens"`
	OutputTokens      int64     `json:"outputTokens"`
	CacheReadTokens   int64     `json:"cacheReadTokens"`
	CacheCreateTokens int64     `json:"cacheCreateTokens"`
	CacheUnknown      bool      `json:"cacheUnknown,omitempty"`
	CacheHitRatePct   float64   `json:"cacheHitRatePct"`
	AvgLatencyMs      int64     `json:"avgLatencyMs"`
	AvgTTFTMs         int64     `json:"avgTtftMs"`
	TotalLatencyMs    int64     `json:"totalLatencyMs"`
	TotalTTFTMs       int64     `json:"totalTtftMs"`
	TTFTCount         int64     `json:"ttftCount"`
	LastRequestAt     time.Time `json:"lastRequestAt,omitempty"`
	EstimatedCostUSD  float64   `json:"estimatedCostUsd"`
}

type TimeBucket struct {
	Key              string  `json:"key"` // YYYY-MM-DD or YYYY-MM-DDTHH
	Requests         int64   `json:"requests"`
	Errors           int64   `json:"errors"`
	InputTokens      int64   `json:"inputTokens"`
	OutputTokens     int64   `json:"outputTokens"`
	CacheReadTokens  int64   `json:"cacheReadTokens"`
	EstimatedCostUSD float64 `json:"estimatedCostUsd"`
}

type Summary struct {
	StartedAt          time.Time        `json:"startedAt"`
	TotalRequests      int64            `json:"totalRequests"`
	TotalErrors        int64            `json:"totalErrors"`
	TotalInputTokens   int64            `json:"totalInputTokens"`
	TotalOutputTokens  int64            `json:"totalOutputTokens"`
	TotalCacheRead     int64            `json:"totalCacheReadTokens"`
	TotalCacheCreate   int64            `json:"totalCacheCreateTokens"`
	OverallCacheHitPct float64          `json:"overallCacheHitPct"`
	AvgLatencyMs       int64            `json:"avgLatencyMs"`
	LatestContext      *ContextSnapshot `json:"latestContext,omitempty"`
	Savings            SavingsSnapshot  `json:"savings"`
	EstimatedCostUSD   float64          `json:"estimatedCostUsd"`
	ByProvider         []ProviderStats  `json:"byProvider"`
	ByAccount          []AccountStats   `json:"byAccount"`
	ByModel            []ModelStats     `json:"byModel"`
	BySubagent         []SubagentStats  `json:"bySubagent"`
	Hourly             []TimeBucket     `json:"hourly"`
	Daily              []TimeBucket     `json:"daily"`
	RecentRequests     []RequestEvent   `json:"recentRequests"`
}

type persistedState struct {
	TotalRequests    int64                     `json:"totalRequests"`
	TotalErrors      int64                     `json:"totalErrors"`
	TotalInput       int64                     `json:"totalInput"`
	TotalOutput      int64                     `json:"totalOutput"`
	TotalCacheRead   int64                     `json:"totalCacheRead"`
	TotalCacheCreate int64                     `json:"totalCacheCreate"`
	TotalLatencyMs   int64                     `json:"totalLatencyMs"`
	EstimatedCostUSD float64                   `json:"estimatedCostUsd"`
	ByModel          map[string]*ModelStats    `json:"byModel"`
	ByAccount        map[string]*AccountStats  `json:"byAccount,omitempty"`
	BySubagent       map[string]*SubagentStats `json:"bySubagent,omitempty"`
	Hourly           map[string]*TimeBucket    `json:"hourly"`
	Daily            map[string]*TimeBucket    `json:"daily"`
	Recent           []RequestEvent            `json:"recent"`
}

type Store struct {
	mu          sync.RWMutex
	writeMu     sync.Mutex
	filePath    string
	startedAt   time.Time
	state       persistedState
	subscribers map[chan RequestEvent]struct{}
	flushTimer  *time.Timer
	dirty       bool
	dirtySeq    uint64
	gen         uint64
}

func NewStore(dataDir string) *Store {
	s := &Store{
		startedAt:   time.Now().UTC(),
		subscribers: make(map[chan RequestEvent]struct{}),
		state: persistedState{
			ByModel:    make(map[string]*ModelStats),
			ByAccount:  make(map[string]*AccountStats),
			BySubagent: make(map[string]*SubagentStats),
			Hourly:     make(map[string]*TimeBucket),
			Daily:      make(map[string]*TimeBucket),
		},
	}
	if dataDir != "" {
		s.filePath = filepath.Join(dataDir, "metrics.json")
		s.load()
	}
	return s
}

// SanitizeEstimatedCost keeps invalid arithmetic out of telemetry and JSON.
func SanitizeEstimatedCost(cost float64) float64 {
	if !(cost > 0) || math.IsInf(cost, 0) {
		return 0
	}
	return cost
}

func addEstimatedCost(acc, delta float64) float64 {
	acc = SanitizeEstimatedCost(acc)
	delta = SanitizeEstimatedCost(delta)
	sum := acc + delta
	if math.IsInf(sum, 1) || math.IsNaN(sum) {
		return math.MaxFloat64
	}
	return sum
}

func sanitizeEstimatedCosts(st *persistedState) {
	st.EstimatedCostUSD = SanitizeEstimatedCost(st.EstimatedCostUSD)
	for _, model := range st.ByModel {
		if model != nil {
			model.EstimatedCostUSD = SanitizeEstimatedCost(model.EstimatedCostUSD)
		}
	}
	for _, account := range st.ByAccount {
		if account != nil {
			account.EstimatedCostUSD = SanitizeEstimatedCost(account.EstimatedCostUSD)
		}
	}
	for _, buckets := range []map[string]*TimeBucket{st.Hourly, st.Daily} {
		for _, bucket := range buckets {
			if bucket != nil {
				bucket.EstimatedCostUSD = SanitizeEstimatedCost(bucket.EstimatedCostUSD)
			}
		}
	}
	for i := range st.Recent {
		st.Recent[i].EstimatedCostUSD = SanitizeEstimatedCost(st.Recent[i].EstimatedCostUSD)
	}
}

func (s *Store) Record(ev RequestEvent) {
	if s == nil {
		return
	}
	ev.EstimatedCostUSD = SanitizeEstimatedCost(ev.EstimatedCostUSD)
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}

	s.mu.Lock()
	s.state.TotalRequests++
	if ev.StatusCode >= 400 || ev.Error != "" {
		s.state.TotalErrors++
	}
	s.state.TotalInput += int64(ev.InputTokens)
	s.state.TotalOutput += int64(ev.OutputTokens)
	s.state.TotalCacheRead += int64(ev.CacheReadTokens)
	s.state.TotalCacheCreate += int64(ev.CacheCreateTokens)
	s.state.TotalLatencyMs += ev.LatencyMs
	s.state.EstimatedCostUSD = addEstimatedCost(s.state.EstimatedCostUSD, ev.EstimatedCostUSD)

	ref := ev.ModelRef
	if ref == "" {
		ref = ev.ProviderID + "/" + ev.ModelID
	}
	ms, ok := s.state.ByModel[ref]
	if !ok {
		ms = &ModelStats{
			ModelRef:   ref,
			ProviderID: ev.ProviderID,
			ModelID:    ev.ModelID,
		}
		s.state.ByModel[ref] = ms
	}
	ms.Requests++
	if ev.StatusCode >= 400 || ev.Error != "" {
		ms.Errors++
	}
	ms.InputTokens += int64(ev.InputTokens)
	ms.OutputTokens += int64(ev.OutputTokens)
	ms.CacheReadTokens += int64(ev.CacheReadTokens)
	ms.CacheCreateTokens += int64(ev.CacheCreateTokens)
	ms.CacheUnknown = ms.CacheUnknown || ev.CacheUnknown
	ms.EstimatedCostUSD = addEstimatedCost(ms.EstimatedCostUSD, ev.EstimatedCostUSD)
	ms.TotalLatencyMs += ev.LatencyMs
	if ev.TTFTMs > 0 {
		ms.TotalTTFTMs += ev.TTFTMs
		ms.TTFTCount++
	}

	if ev.AccountID != "" {
		if s.state.ByAccount == nil {
			s.state.ByAccount = make(map[string]*AccountStats)
		}
		addAccountEvent(s.state.ByAccount, ev)
	}
	if ev.SubagentMode != "" && ev.RouteReason != "background-guard" {
		if s.state.BySubagent == nil {
			s.state.BySubagent = make(map[string]*SubagentStats)
		}
		addSubagentEvent(s.state.BySubagent, ev)
	}

	hourKey := ev.Timestamp.UTC().Format("2006-01-02T15")
	hb := s.state.Hourly[hourKey]
	if hb == nil {
		hb = &TimeBucket{Key: hourKey}
		s.state.Hourly[hourKey] = hb
	}
	addBucket(hb, ev)

	dayKey := ev.Timestamp.UTC().Format("2006-01-02")
	db := s.state.Daily[dayKey]
	if db == nil {
		db = &TimeBucket{Key: dayKey}
		s.state.Daily[dayKey] = db
	}
	addBucket(db, ev)

	// Prune old buckets (keep 48h hourly, 30d daily)
	s.pruneBucketsLocked(ev.Timestamp.UTC())

	// Prepend to ring buffer (newest first)
	s.state.Recent = append([]RequestEvent{ev}, s.state.Recent...)
	if len(s.state.Recent) > maxRecentRequests {
		s.state.Recent = s.state.Recent[:maxRecentRequests]
	}

	// Non-blocking send under s.mu.Lock guarantees ch cannot be closed concurrently by Subscribe's unsub.
	for ch := range s.subscribers {
		select {
		case ch <- ev:
		default:
		}
	}
	s.dirtySeq++
	s.scheduleSaveLocked()
	s.mu.Unlock()
}

// FallbackAttempt is one link in a failed routing chain: which target was
// tried, how it failed, and how long it took before the gateway moved on.
type FallbackAttempt struct {
	ModelRef   string `json:"modelRef"`
	Class      string `json:"class"`
	StatusCode int    `json:"statusCode"`
	LatencyMs  int64  `json:"latencyMs,omitempty"`
}

// ErrorRecord is the durable, append-only half of the telemetry split. The
// in-memory Summary keeps only the last 200 requests (and a fallback storm can
// evict all of them in one shot), so every distinct failed request is also
// appended to errors.jsonl. Root* fields carry the FIRST failure of the chain:
// the last one is usually a downstream casualty of a cancellation and answers
// the wrong question.
type ErrorRecord struct {
	ID             string            `json:"id"`
	Timestamp      time.Time         `json:"timestamp"`
	RequestedModel string            `json:"requestedModel"`
	Role           string            `json:"role,omitempty"`
	RootModelRef   string            `json:"rootModelRef,omitempty"`
	RootClass      string            `json:"rootClass,omitempty"`
	RootStatus     int               `json:"rootStatus,omitempty"`
	RootSummary    string            `json:"rootSummary,omitempty"`
	Attempts       int               `json:"attempts"`
	SkippedBreaker int               `json:"skippedBreaker,omitempty"`
	SkippedContext int               `json:"skippedContext,omitempty"`
	LatencyMs      int64             `json:"latencyMs"`
	Chain          []FallbackAttempt `json:"chain,omitempty"`
}

const errorsLogName = "errors.jsonl"
const errorsLogMaxBytes = 5 * 1024 * 1024

// RecordError appends one JSON line to errors.jsonl next to metrics.json. It is
// deliberately fire-and-forget: telemetry must never fail a user request.
func (s *Store) RecordError(rec ErrorRecord) {
	if s == nil || s.filePath == "" {
		return
	}
	if rec.Timestamp.IsZero() {
		rec.Timestamp = time.Now().UTC()
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return
	}
	line = append(line, '\n')

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	path := filepath.Join(filepath.Dir(s.filePath), errorsLogName)
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	if info, statErr := os.Stat(path); statErr == nil && info.Size() >= errorsLogMaxBytes {
		_ = os.Rename(path, path+".1")
	}
	f, openErr := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if openErr != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(line)
}

// Flush immediately persists pending telemetry changes to disk (used on shutdown and tests).
func (s *Store) Flush() {
	s.mu.Lock()
	if s.flushTimer != nil {
		s.flushTimer.Stop()
		s.flushTimer = nil
	}
	if !s.dirty || s.filePath == "" {
		s.mu.Unlock()
		return
	}
	sanitizeEstimatedCosts(&s.state)
	data, err := json.Marshal(s.state)
	path := s.filePath
	gen := s.gen
	seq := s.dirtySeq
	s.mu.Unlock()
	if err != nil {
		return
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.mu.RLock()
	stale := s.gen != gen
	s.mu.RUnlock()
	if stale {
		return
	}
	if err := writeAtomicFile(path, data); err != nil {
		return
	}

	s.mu.Lock()
	if s.gen == gen && s.dirtySeq == seq {
		s.dirty = false
	}
	s.mu.Unlock()
}

func (s *Store) scheduleSaveLocked() {
	if s.filePath == "" {
		return
	}
	s.dirty = true
	if s.flushTimer != nil {
		return
	}
	s.flushTimer = time.AfterFunc(400*time.Millisecond, func() {
		s.Flush()
	})
}

func (s *Store) Subscribe() (chan RequestEvent, func()) {
	ch := make(chan RequestEvent, 32)
	s.mu.Lock()
	s.subscribers[ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		if _, ok := s.subscribers[ch]; ok {
			delete(s.subscribers, ch)
			close(ch)
		}
		s.mu.Unlock()
	}
}

func (s *Store) Reset() {
	s.mu.Lock()
	if s.flushTimer != nil {
		s.flushTimer.Stop()
		s.flushTimer = nil
	}
	s.state = persistedState{
		ByModel:    make(map[string]*ModelStats),
		ByAccount:  make(map[string]*AccountStats),
		BySubagent: make(map[string]*SubagentStats),
		Hourly:     make(map[string]*TimeBucket),
		Daily:      make(map[string]*TimeBucket),
	}
	s.dirty = false
	s.dirtySeq++
	s.gen++
	path := s.filePath
	data, err := json.Marshal(s.state)
	s.mu.Unlock()
	if err == nil && path != "" {
		s.writeMu.Lock()
		_ = writeAtomicFile(path, data)
		s.writeMu.Unlock()
	}
}

func (s *Store) Summary(recentLimit int) Summary {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if recentLimit <= 0 || recentLimit > maxRecentRequests {
		recentLimit = 50
	}

	sum := Summary{
		StartedAt:         s.startedAt,
		TotalRequests:     s.state.TotalRequests,
		TotalErrors:       s.state.TotalErrors,
		TotalInputTokens:  s.state.TotalInput,
		TotalOutputTokens: s.state.TotalOutput,
		TotalCacheRead:    s.state.TotalCacheRead,
		TotalCacheCreate:  s.state.TotalCacheCreate,
		EstimatedCostUSD:  SanitizeEstimatedCost(s.state.EstimatedCostUSD),
	}
	if sum.TotalRequests > 0 {
		sum.AvgLatencyMs = s.state.TotalLatencyMs / sum.TotalRequests
	}
	totalPrompt := sum.TotalInputTokens + sum.TotalCacheRead + sum.TotalCacheCreate
	if totalPrompt > 0 {
		sum.OverallCacheHitPct = float64(sum.TotalCacheRead) * 100.0 / float64(totalPrompt)
	}

	// Estimated equivalent cloud API value saved (reference frontier pricing: $3/1M in, $15/1M out, 90% discount on cache read)
	const refInPerM = 3.0
	const refOutPerM = 15.0
	equivIn := float64(totalPrompt) / 1_000_000.0 * refInPerM
	equivOut := float64(sum.TotalOutputTokens) / 1_000_000.0 * refOutPerM
	cacheSaved := float64(sum.TotalCacheRead) / 1_000_000.0 * (refInPerM * 0.90)
	sum.Savings = SavingsSnapshot{
		TotalEquivUSD: equivIn + equivOut,
		CacheSavedUSD: cacheSaved,
		RefInputPerM:  refInPerM,
		RefOutputPerM: refOutPerM,
	}

	// Latest non-background active context window meter
	for _, ev := range s.state.Recent {
		if ev.StatusCode >= 400 || ev.RouteReason == "background-guard" {
			continue
		}
		promptTok := ev.InputTokens + ev.CacheReadTokens + ev.CacheCreateTokens
		if promptTok <= 0 {
			continue
		}
		ctxWin := ev.ContextWindow
		if ctxWin <= 0 {
			ctxWin = 1000000
		}
		pct := float64(promptTok) * 100.0 / float64(ctxWin)
		advice := "healthy"
		if pct >= 60.0 || promptTok >= 400000 {
			advice = "compact"
		} else if pct >= 25.0 || promptTok >= 180000 {
			advice = "watch"
		}
		sum.LatestContext = &ContextSnapshot{
			ModelRef:      ev.ModelRef,
			PromptTokens:  promptTok,
			ContextWindow: ctxWin,
			FillPct:       pct,
			Advice:        advice,
		}
		break
	}

	type provAccum struct {
		stats      ProviderStats
		totalLatMs int64
		totalTTFT  int64
		ttftCount  int64
	}
	provMap := make(map[string]*provAccum)

	for _, ms := range s.state.ByModel {
		cp := *ms
		if cp.Requests > 0 {
			cp.AvgLatencyMs = cp.TotalLatencyMs / cp.Requests
		}
		if cp.TTFTCount > 0 {
			cp.AvgTTFTMs = cp.TotalTTFTMs / cp.TTFTCount
		}
		denom := cp.InputTokens + cp.CacheReadTokens + cp.CacheCreateTokens
		if denom > 0 {
			cp.CacheHitRatePct = float64(cp.CacheReadTokens) * 100.0 / float64(denom)
		}
		sum.ByModel = append(sum.ByModel, cp)

		pid := cp.ProviderID
		if pid == "" {
			pid = "unknown"
		}
		pa, ok := provMap[pid]
		if !ok {
			pa = &provAccum{stats: ProviderStats{ProviderID: pid}}
			provMap[pid] = pa
		}
		pa.stats.Requests += cp.Requests
		pa.stats.Errors += cp.Errors
		pa.stats.InputTokens += cp.InputTokens
		pa.stats.OutputTokens += cp.OutputTokens
		pa.stats.CacheReadTokens += cp.CacheReadTokens
		pa.stats.CacheCreateTokens += cp.CacheCreateTokens
		pa.stats.CacheUnknown = pa.stats.CacheUnknown || cp.CacheUnknown
		pa.stats.EstimatedCostUSD = addEstimatedCost(pa.stats.EstimatedCostUSD, cp.EstimatedCostUSD)
		pa.stats.ModelCount++
		pa.totalLatMs += cp.TotalLatencyMs
		pa.totalTTFT += cp.TotalTTFTMs
		pa.ttftCount += cp.TTFTCount
	}
	sort.Slice(sum.ByModel, func(i, j int) bool {
		if sum.ByModel[i].Requests != sum.ByModel[j].Requests {
			return sum.ByModel[i].Requests > sum.ByModel[j].Requests
		}
		return sum.ByModel[i].ModelRef < sum.ByModel[j].ModelRef
	})

	for _, pa := range provMap {
		ps := pa.stats
		if ps.Requests > 0 {
			ps.AvgLatencyMs = pa.totalLatMs / ps.Requests
		}
		if pa.ttftCount > 0 {
			ps.AvgTTFTMs = pa.totalTTFT / pa.ttftCount
		}
		pPrompt := ps.InputTokens + ps.CacheReadTokens + ps.CacheCreateTokens
		if pPrompt > 0 {
			ps.CacheHitRatePct = float64(ps.CacheReadTokens) * 100.0 / float64(pPrompt)
		}
		ps.EquivUSD = (float64(pPrompt)/1_000_000.0)*refInPerM + (float64(ps.OutputTokens)/1_000_000.0)*refOutPerM
		ps.CacheSavedUSD = (float64(ps.CacheReadTokens) / 1_000_000.0) * (refInPerM * 0.90)
		sum.ByProvider = append(sum.ByProvider, ps)
	}
	sort.Slice(sum.ByProvider, func(i, j int) bool {
		if sum.ByProvider[i].Requests != sum.ByProvider[j].Requests {
			return sum.ByProvider[i].Requests > sum.ByProvider[j].Requests
		}
		return sum.ByProvider[i].ProviderID < sum.ByProvider[j].ProviderID
	})

	for _, as := range s.state.ByAccount {
		cp := *as
		if cp.Requests > 0 {
			cp.AvgLatencyMs = cp.TotalLatencyMs / cp.Requests
		}
		if cp.TTFTCount > 0 {
			cp.AvgTTFTMs = cp.TotalTTFTMs / cp.TTFTCount
		}
		denom := cp.InputTokens + cp.CacheReadTokens + cp.CacheCreateTokens
		if denom > 0 {
			cp.CacheHitRatePct = float64(cp.CacheReadTokens) * 100.0 / float64(denom)
		}
		sum.ByAccount = append(sum.ByAccount, cp)
	}
	sort.Slice(sum.ByAccount, func(i, j int) bool {
		if sum.ByAccount[i].Requests != sum.ByAccount[j].Requests {
			return sum.ByAccount[i].Requests > sum.ByAccount[j].Requests
		}
		return sum.ByAccount[i].AccountID < sum.ByAccount[j].AccountID
	})

	for _, stats := range s.state.BySubagent {
		cp := *stats
		if cp.Requests > 0 {
			cp.AvgLatencyMs = cp.TotalLatencyMs / cp.Requests
		}
		sum.BySubagent = append(sum.BySubagent, cp)
	}
	sort.Slice(sum.BySubagent, func(i, j int) bool {
		return sum.BySubagent[i].Mode < sum.BySubagent[j].Mode
	})

	sum.Hourly = sortedBuckets(s.state.Hourly, 24)
	sum.Daily = sortedBuckets(s.state.Daily, 14)

	n := min(recentLimit, len(s.state.Recent))
	sum.RecentRequests = append([]RequestEvent{}, s.state.Recent[:n]...)
	return sum
}

func addAccountEvent(m map[string]*AccountStats, ev RequestEvent) {
	if ev.AccountID == "" {
		return
	}
	key := ev.ProviderID + "::" + ev.AccountID
	as, ok := m[key]
	if !ok {
		as = &AccountStats{
			ProviderID: ev.ProviderID,
			AccountID:  ev.AccountID,
		}
		m[key] = as
	}
	as.Requests++
	if ev.StatusCode >= 400 || ev.Error != "" {
		as.Errors++
	}
	as.InputTokens += int64(ev.InputTokens)
	as.OutputTokens += int64(ev.OutputTokens)
	as.CacheReadTokens += int64(ev.CacheReadTokens)
	as.CacheCreateTokens += int64(ev.CacheCreateTokens)
	as.CacheUnknown = as.CacheUnknown || ev.CacheUnknown
	as.EstimatedCostUSD = addEstimatedCost(as.EstimatedCostUSD, ev.EstimatedCostUSD)
	as.TotalLatencyMs += ev.LatencyMs
	if ev.TTFTMs > 0 {
		as.TotalTTFTMs += ev.TTFTMs
		as.TTFTCount++
	}
	if ev.Timestamp.After(as.LastRequestAt) {
		as.LastRequestAt = ev.Timestamp
	}
}

func addSubagentEvent(m map[string]*SubagentStats, ev RequestEvent) {
	if ev.SubagentMode == "" || ev.RouteReason == "background-guard" {
		return
	}
	stats := m[ev.SubagentMode]
	if stats == nil {
		stats = &SubagentStats{Mode: ev.SubagentMode}
		m[ev.SubagentMode] = stats
	}
	stats.Requests++
	if ev.StatusCode >= 400 || ev.Error != "" {
		stats.Errors++
	}
	stats.TotalLatencyMs += ev.LatencyMs
	if ev.Timestamp.After(stats.LastRequestAt) || ev.Timestamp.Equal(stats.LastRequestAt) {
		stats.LastRequestAt = ev.Timestamp
		stats.LastModelRef = ev.ModelRef
		if stats.LastModelRef == "" {
			stats.LastModelRef = ev.ProviderID + "/" + ev.ModelID
		}
		stats.LastEffort = ev.Effort
	}
}

func addBucket(b *TimeBucket, ev RequestEvent) {
	b.Requests++
	if ev.StatusCode >= 400 || ev.Error != "" {
		b.Errors++
	}
	b.InputTokens += int64(ev.InputTokens)
	b.OutputTokens += int64(ev.OutputTokens)
	b.CacheReadTokens += int64(ev.CacheReadTokens)
	b.EstimatedCostUSD = addEstimatedCost(b.EstimatedCostUSD, ev.EstimatedCostUSD)
}

func sortedBuckets(m map[string]*TimeBucket, limit int) []TimeBucket {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > limit {
		keys = keys[len(keys)-limit:]
	}
	out := make([]TimeBucket, 0, len(keys))
	for _, k := range keys {
		out = append(out, *m[k])
	}
	return out
}

func (s *Store) pruneBucketsLocked(now time.Time) {
	hourCutoff := now.Add(-48 * time.Hour).Format("2006-01-02T15")
	for k := range s.state.Hourly {
		if k < hourCutoff {
			delete(s.state.Hourly, k)
		}
	}
	dayCutoff := now.Add(-30 * 24 * time.Hour).Format("2006-01-02")
	for k := range s.state.Daily {
		if k < dayCutoff {
			delete(s.state.Daily, k)
		}
	}
}

func (s *Store) load() {
	if s.filePath == "" {
		return
	}
	raw, err := os.ReadFile(s.filePath)
	if err != nil {
		return
	}
	var st persistedState
	if err := json.Unmarshal(raw, &st); err != nil {
		_ = os.WriteFile(s.filePath+".bad", raw, 0o600)
		return
	}
	sanitizeEstimatedCosts(&st)
	if st.ByModel == nil {
		st.ByModel = make(map[string]*ModelStats)
	}
	if st.ByAccount == nil {
		st.ByAccount = make(map[string]*AccountStats)
		// Backfill per-account counters from recent history on upgrade from older metrics.json.
		for _, ev := range st.Recent {
			if ev.AccountID != "" {
				addAccountEvent(st.ByAccount, ev)
			}
		}
	}
	if st.BySubagent == nil {
		st.BySubagent = make(map[string]*SubagentStats)
		// Recent is newest-first; process older entries first so ties keep the most recent event.
		for i := min(len(st.Recent), maxRecentRequests) - 1; i >= 0; i-- {
			addSubagentEvent(st.BySubagent, st.Recent[i])
		}
	}
	if st.Hourly == nil {
		st.Hourly = make(map[string]*TimeBucket)
	}
	if st.Daily == nil {
		st.Daily = make(map[string]*TimeBucket)
	}
	s.state = st
}

func writeAtomicFile(filePath string, data []byte) error {
	if filePath == "" {
		return nil
	}
	dir := filepath.Dir(filePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".metrics-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if runtime.GOOS != "windows" {
		_ = tmp.Chmod(0o600)
	}
	_, werr := tmp.Write(data)
	var serr error
	if werr == nil {
		serr = tmp.Sync()
	}
	cerr := tmp.Close()
	if werr != nil {
		_ = os.Remove(tmpName)
		return werr
	}
	if serr != nil {
		_ = os.Remove(tmpName)
		return serr
	}
	if cerr != nil {
		_ = os.Remove(tmpName)
		return cerr
	}
	if err := os.Rename(tmpName, filePath); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

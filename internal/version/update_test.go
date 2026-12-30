package version

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func releaseServer(t *testing.T, payload string, status int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if status != 0 && status != http.StatusOK {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"message":"rate limit exceeded"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func TestCompareSemver(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.4.1", "1.4.1", 0},
		{"v1.4.1", "1.4.1", 0},
		{"1.4.2", "1.4.1", 1},
		{"1.4.1", "1.4.2", -1},
		{"1.5.0", "1.4.9", 1},
		{"1.4", "1.4.0", 0},
		{"2", "1.9.9", 1},
		{"1.0.0-rc.1", "1.0.0", -1},
		{"1.0.0", "1.0.0-rc.1", 1},
		{"1.0.0-rc.2", "1.0.0-rc.1", 1},
		{"1.0.0-rc.1", "1.0.0-rc.2", -1},
		{"1.0.0-alpha", "1.0.0-beta", -1},
		{"1.0.0+build1", "1.0.0", 0},
		{"v1.0.0", "v0.9.9", 1},
	}
	for _, tc := range cases {
		if got := CompareSemver(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareSemver(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestUpdateCheckDisabled(t *testing.T) {
	for _, tc := range []struct {
		val  string
		want bool
	}{
		{"", false},
		{"0", false},
		{"false", false},
		{"no", false},
		{"1", true},
		{"true", true},
		{"TRUE", true},
		{"yes", true},
		{" Yes ", true},
	} {
		t.Setenv(UpdateCheckEnvVar, tc.val)
		if got := UpdateCheckDisabled(); got != tc.want {
			t.Errorf("UpdateCheckDisabled() with %s=%q = %v, want %v", UpdateCheckEnvVar, tc.val, got, tc.want)
		}
	}
}

func TestCheckLatestNewerReleaseAvailable(t *testing.T) {
	srv, calls := releaseServer(t, `{"tag_name":"v9.9.9","html_url":"https://example.test/releases/v9.9.9"}`, 0)
	info := CheckLatest(context.Background(), srv.Client(), srv.URL, "1.4.1")
	if calls.Load() != 1 {
		t.Fatalf("expected exactly one request, got %d", calls.Load())
	}
	if !info.UpdateAvailable {
		t.Fatalf("expected an update to be available: %+v", info)
	}
	if info.LatestVersion != "9.9.9" {
		t.Fatalf("unexpected latest version %q", info.LatestVersion)
	}
	if info.CurrentVersion != "1.4.1" {
		t.Fatalf("unexpected current version %q", info.CurrentVersion)
	}
	if info.ReleaseURL != "https://example.test/releases/v9.9.9" {
		t.Fatalf("unexpected release URL %q", info.ReleaseURL)
	}
	if info.Error != "" {
		t.Fatalf("unexpected error %q", info.Error)
	}
	if info.CheckedAt == "" {
		t.Fatal("expected checkedAt to be populated")
	}
}

func TestCheckLatestUpToDate(t *testing.T) {
	srv, _ := releaseServer(t, `{"tag_name":"v1.4.1","html_url":"https://example.test/releases/v1.4.1"}`, 0)
	info := CheckLatest(context.Background(), srv.Client(), srv.URL, "1.4.1")
	if info.UpdateAvailable {
		t.Fatalf("expected no update for identical versions: %+v", info)
	}
	if info.LatestVersion != "1.4.1" {
		t.Fatalf("unexpected latest version %q", info.LatestVersion)
	}
}

func TestCheckLatestAheadOfRelease(t *testing.T) {
	// A locally built version newer than the published release must not be
	// reported as an available update.
	srv, _ := releaseServer(t, `{"tag_name":"v1.0.0","html_url":"https://example.test/releases/v1.0.0"}`, 0)
	info := CheckLatest(context.Background(), srv.Client(), srv.URL, "1.4.1")
	if info.UpdateAvailable {
		t.Fatalf("expected no update when local version is ahead: %+v", info)
	}
	if info.LatestVersion != "1.0.0" {
		t.Fatalf("unexpected latest version %q", info.LatestVersion)
	}
}

func TestCheckLatestPrereleaseNotOffered(t *testing.T) {
	srv, _ := releaseServer(t, `{"tag_name":"v2.0.0-rc.1","html_url":"https://example.test/releases/v2.0.0-rc.1","prerelease":true}`, 0)
	info := CheckLatest(context.Background(), srv.Client(), srv.URL, "1.4.1")
	if info.UpdateAvailable {
		t.Fatalf("prerelease must not be offered as an update: %+v", info)
	}
	if info.LatestVersion != "2.0.0-rc.1" {
		t.Fatalf("unexpected latest version %q", info.LatestVersion)
	}
}

func TestCheckLatestFailsOpenOnServerError(t *testing.T) {
	srv, _ := releaseServer(t, "", http.StatusInternalServerError)
	info := CheckLatest(context.Background(), srv.Client(), srv.URL, "1.4.1")
	if info.UpdateAvailable {
		t.Fatalf("expected fail-open on 500: %+v", info)
	}
	if info.Error == "" {
		t.Fatal("expected an error description for a 500 response")
	}
	if info.CurrentVersion != "1.4.1" {
		t.Fatalf("unexpected current version %q", info.CurrentVersion)
	}
}

func TestCheckLatestFailsOpenOnRateLimit(t *testing.T) {
	srv, _ := releaseServer(t, "", http.StatusForbidden)
	info := CheckLatest(context.Background(), srv.Client(), srv.URL, "1.4.1")
	if info.UpdateAvailable {
		t.Fatalf("expected fail-open on rate limit: %+v", info)
	}
	if info.Error == "" {
		t.Fatal("expected an error description for a rate-limited response")
	}
}

func TestCheckLatestFailsOpenOnNetworkError(t *testing.T) {
	srv, _ := releaseServer(t, `{"tag_name":"v9.9.9"}`, 0)
	url := srv.URL
	srv.Close() // nothing is listening anymore
	info := CheckLatest(context.Background(), &http.Client{Timeout: 2 * time.Second}, url, "1.4.1")
	if info.UpdateAvailable {
		t.Fatalf("expected fail-open on network error: %+v", info)
	}
	if info.Error == "" {
		t.Fatal("expected an error description for a network failure")
	}
}

func TestCheckLatestFailsOpenOnMalformedPayload(t *testing.T) {
	srv, _ := releaseServer(t, `{"tag_name":`, 0)
	info := CheckLatest(context.Background(), srv.Client(), srv.URL, "1.4.1")
	if info.UpdateAvailable {
		t.Fatalf("expected fail-open on malformed JSON: %+v", info)
	}
	if info.Error == "" {
		t.Fatal("expected an error description for malformed JSON")
	}
}

func TestCheckLatestFailsOpenOnMissingTag(t *testing.T) {
	srv, _ := releaseServer(t, `{"html_url":"https://example.test/releases/"}`, 0)
	info := CheckLatest(context.Background(), srv.Client(), srv.URL, "1.4.1")
	if info.UpdateAvailable {
		t.Fatalf("expected fail-open when tag_name is missing: %+v", info)
	}
	if info.Error == "" {
		t.Fatal("expected an error description for a missing tag_name")
	}
}

func TestCheckLatestDisabledSkipsNetwork(t *testing.T) {
	t.Setenv(UpdateCheckEnvVar, "1")
	srv, calls := releaseServer(t, `{"tag_name":"v9.9.9"}`, 0)
	info := CheckLatest(context.Background(), srv.Client(), srv.URL, "1.4.1")
	if calls.Load() != 0 {
		t.Fatalf("disabled check must not hit the network, got %d calls", calls.Load())
	}
	if info.UpdateAvailable {
		t.Fatalf("disabled check must not report an update: %+v", info)
	}
	if info.Error == "" {
		t.Fatal("expected the disabled state to be described in the error field")
	}
}

func TestCheckLatestUsesGitHubHeaders(t *testing.T) {
	var gotUA, gotAccept string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		gotAccept = r.Header.Get("Accept")
		_, _ = w.Write([]byte(`{"tag_name":"v1.4.1"}`))
	}))
	defer srv.Close()

	CheckLatest(context.Background(), srv.Client(), srv.URL, "1.4.1")
	if !strings.Contains(gotUA, "agy-byom/1.4.1") {
		t.Fatalf("unexpected User-Agent %q", gotUA)
	}
	if gotAccept != "application/vnd.github+json" {
		t.Fatalf("unexpected Accept %q", gotAccept)
	}
}

func TestUpdateCheckerCachedNeverBlocksAndCaches(t *testing.T) {
	srv, calls := releaseServer(t, `{"tag_name":"v9.9.9","html_url":"https://example.test/releases/v9.9.9"}`, 0)
	checker := NewUpdateCheckerWithConfig("1.4.1", srv.URL, srv.Client(), time.Hour)

	cached := checker.Cached()
	if cached.UpdateAvailable {
		t.Fatalf("cached result before any check must not report an update: %+v", cached)
	}
	if cached.CurrentVersion != "1.4.1" {
		t.Fatalf("cached result must still report the current version: %+v", cached)
	}
	if calls.Load() != 0 {
		t.Fatalf("Cached() must not perform network calls, got %d", calls.Load())
	}

	info := checker.Refresh(context.Background())
	if !info.UpdateAvailable {
		t.Fatalf("expected update after refresh: %+v", info)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected one request after refresh, got %d", calls.Load())
	}
	if got := checker.Cached(); !got.UpdateAvailable || got.LatestVersion != "9.9.9" {
		t.Fatalf("refreshed value was not cached: %+v", got)
	}
}

func TestUpdateCheckerRefreshIfStaleHonoursTTL(t *testing.T) {
	srv, calls := releaseServer(t, `{"tag_name":"v9.9.9"}`, 0)
	checker := NewUpdateCheckerWithConfig("1.4.1", srv.URL, srv.Client(), time.Hour)

	checker.RefreshIfStale(context.Background())
	if calls.Load() != 1 {
		t.Fatalf("expected one request after the first refresh, got %d", calls.Load())
	}
	checker.RefreshIfStale(context.Background())
	if calls.Load() != 1 {
		t.Fatalf("fresh cache must not trigger another request, got %d", calls.Load())
	}
	if checker.Stale() {
		t.Fatal("cache should be fresh right after a refresh")
	}
}

func TestUpdateCheckerRefreshIfStaleRefetchesAfterTTL(t *testing.T) {
	srv, calls := releaseServer(t, `{"tag_name":"v9.9.9"}`, 0)
	checker := NewUpdateCheckerWithConfig("1.4.1", srv.URL, srv.Client(), 20*time.Millisecond)

	checker.RefreshIfStale(context.Background())
	if calls.Load() != 1 {
		t.Fatalf("expected one request after the first refresh, got %d", calls.Load())
	}
	time.Sleep(40 * time.Millisecond)
	if !checker.Stale() {
		t.Fatal("cache should be stale after the TTL elapsed")
	}
	checker.RefreshIfStale(context.Background())
	if calls.Load() != 2 {
		t.Fatalf("expected a second request after the TTL elapsed, got %d", calls.Load())
	}
}

func TestUpdateCheckerRefreshFailureFailsOpen(t *testing.T) {
	srv, _ := releaseServer(t, "", http.StatusInternalServerError)
	checker := NewUpdateCheckerWithConfig("1.4.1", srv.URL, srv.Client(), time.Hour)

	info := checker.Refresh(context.Background())
	if info.UpdateAvailable {
		t.Fatalf("expected fail-open: %+v", info)
	}
	if info.Error == "" {
		t.Fatal("expected the failure to be recorded")
	}
	// The failed result is cached so a hot path does not hammer GitHub.
	checker.RefreshIfStale(context.Background())
	if checker.Stale() {
		t.Fatal("a freshly cached failure must not be considered stale")
	}
}

// joinContext reports when Refresh starts waiting on an in-flight check, which is
// the only point where a follower asks its context for Done.
type joinContext struct {
	context.Context
	joined chan<- struct{}
}

func (c joinContext) Done() <-chan struct{} {
	select {
	case c.joined <- struct{}{}:
	default:
	}
	return c.Context.Done()
}

func TestUpdateCheckerConcurrentRefreshIssuesOneRequest(t *testing.T) {
	// Only overlapping calls collapse, so the response is held until every
	// follower is waiting on the in-flight check.
	var calls atomic.Int32
	requested, release := make(chan struct{}, 4), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		requested <- struct{}{}
		<-release
		_, _ = w.Write([]byte(`{"tag_name":"v9.9.9"}`))
	}))
	t.Cleanup(srv.Close)
	checker := NewUpdateCheckerWithConfig("1.4.1", srv.URL, srv.Client(), time.Hour)

	var wg sync.WaitGroup
	results := make([]UpdateInfo, 4)
	refresh := func(idx int, ctx context.Context) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[idx] = checker.Refresh(ctx)
		}()
	}
	refresh(0, context.Background())
	<-requested
	joined := make(chan struct{}, 3)
	for i := 1; i < len(results); i++ {
		refresh(i, joinContext{context.Background(), joined})
	}
	for i := 1; i < len(results); i++ {
		select {
		case <-joined:
		case <-requested:
			close(release)
			t.Fatal("a follower issued its own request instead of joining the in-flight one")
		}
	}
	close(release)
	wg.Wait()

	if calls.Load() != 1 {
		t.Fatalf("concurrent refreshes must collapse into one request, got %d", calls.Load())
	}
	for i, info := range results {
		if info.LatestVersion != "9.9.9" {
			t.Fatalf("result %d did not observe the fetched release: %+v", i, info)
		}
	}
}

func TestUpdateCheckerStartBackgroundDoesNotBlock(t *testing.T) {
	srv, calls := releaseServer(t, `{"tag_name":"v9.9.9"}`, 0)
	checker := NewUpdateCheckerWithConfig("1.4.1", srv.URL, srv.Client(), 50*time.Millisecond)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	go func() {
		checker.StartBackground(ctx)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("StartBackground blocked the caller")
	}

	deadline := time.Now().Add(2 * time.Second)
	for calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if calls.Load() == 0 {
		t.Fatal("background refresher never queried the release endpoint")
	}
}

func TestUpdateCheckerStartBackgroundRebindsContext(t *testing.T) {
	srv, calls := releaseServer(t, `{"tag_name":"v9.9.9"}`, 0)
	checker := NewUpdateCheckerWithConfig("1.4.1", srv.URL, srv.Client(), time.Hour)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	checker.StartBackground(ctx)
	checker.StartBackground(ctx)

	deadline := time.Now().Add(2 * time.Second)
	for calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(150 * time.Millisecond)
	if calls.Load() != 1 {
		t.Fatalf("expected exactly one background request, got %d", calls.Load())
	}
}

func TestUpdateCheckerStopBackgroundHaltsRefreshing(t *testing.T) {
	srv, calls := releaseServer(t, `{"tag_name":"v9.9.9"}`, 0)
	checker := NewUpdateCheckerWithConfig("1.4.1", srv.URL, srv.Client(), 20*time.Millisecond)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	checker.StartBackground(ctx)

	deadline := time.Now().Add(2 * time.Second)
	for calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if calls.Load() == 0 {
		t.Fatal("background refresher never queried the release endpoint")
	}

	checker.StopBackground()
	stopped := calls.Load()
	time.Sleep(150 * time.Millisecond)
	if calls.Load() != stopped {
		t.Fatalf("background refresher kept running after StopBackground: %d -> %d", stopped, calls.Load())
	}
}

func TestUpdateCheckerStartBackgroundDisabledDoesNothing(t *testing.T) {
	t.Setenv(UpdateCheckEnvVar, "yes")
	srv, calls := releaseServer(t, `{"tag_name":"v9.9.9"}`, 0)
	checker := NewUpdateCheckerWithConfig("1.4.1", srv.URL, srv.Client(), 10*time.Millisecond)

	checker.StartBackground(context.Background())
	time.Sleep(150 * time.Millisecond)
	if calls.Load() != 0 {
		t.Fatalf("disabled background check must not hit the network, got %d calls", calls.Load())
	}
}

func TestNormalizeRepo(t *testing.T) {
	valid := []string{
		"minhdevtry/agy-byom",
		"Owner_1/Repo-2.0",
		"a/b",
		"org.name/pkg_name",
	}
	for _, repo := range valid {
		got, err := NormalizeRepo(repo)
		if err != nil {
			t.Errorf("NormalizeRepo(%q) unexpected error: %v", repo, err)
		}
		if got != repo {
			t.Errorf("NormalizeRepo(%q) = %q, want %q", repo, got, repo)
		}
	}

	invalid := []string{
		"",
		" ",
		"owner",
		"/repo",
		"owner/",
		"owner/repo/extra",
		" owner/repo",
		"owner/repo ",
		"owner /repo",
		"owner/repo\n",
		"https://github.com/owner/repo",
		"http://github.com/owner/repo",
		"github.com/owner/repo",
		"owner/repo?foo=bar",
		"owner/repo#frag",
		"../repo",
		"owner/..",
		"owner/a..b",
		"a..b/repo",
		"./repo",
		"owner/.",
		"owner/repo@v1",
	}
	for _, repo := range invalid {
		if got, err := NormalizeRepo(repo); err == nil {
			t.Errorf("NormalizeRepo(%q) succeeded with %q, want error", repo, got)
		}
	}
}

func TestReleaseAPIURLForRepoAndDefaults(t *testing.T) {
	wantDefault := "https://api.github.com/repos/" + DefaultUpdateRepo + "/releases/latest"
	if DefaultReleaseAPIURL != wantDefault {
		t.Fatalf("DefaultReleaseAPIURL = %q, want %q", DefaultReleaseAPIURL, wantDefault)
	}
	if got := ReleaseAPIURLForRepo("acme/fork-byom"); got != "https://api.github.com/repos/acme/fork-byom/releases/latest" {
		t.Fatalf("ReleaseAPIURLForRepo(valid) = %q", got)
	}
	if got := ReleaseAPIURLForRepo("https://evil.example/a/b"); got != wantDefault {
		t.Fatalf("ReleaseAPIURLForRepo(invalid) = %q, want fallback %q", got, wantDefault)
	}
}

func TestUpdateCheckerConfigureStopsAndRestartsBackground(t *testing.T) {
	srv, calls := releaseServer(t, `{"tag_name":"v9.9.9"}`, 0)
	checker := NewUpdateCheckerWithConfig("1.4.1", srv.URL, srv.Client(), 20*time.Millisecond)
	if !checker.Enabled() {
		t.Fatal("new checker must default to enabled=true")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	checker.StartBackground(ctx)

	deadline := time.Now().Add(2 * time.Second)
	for calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if calls.Load() == 0 {
		t.Fatal("background refresher never queried the release endpoint")
	}

	// Disabling stops the background loop and clears cached state.
	checker.Configure(time.Hour, false)
	if checker.Enabled() {
		t.Fatal("expected Enabled()=false after Configure(..., false)")
	}
	if checker.TTL() != time.Hour {
		t.Fatalf("expected TTL=1h, got %s", checker.TTL())
	}
	if got := checker.Cached(); got.UpdateAvailable || got.LatestVersion != "" {
		t.Fatalf("expected cleared cached state when disabled, got %+v", got)
	}
	stopped := calls.Load()
	time.Sleep(100 * time.Millisecond)
	if calls.Load() != stopped {
		t.Fatalf("background refresher kept running while disabled: %d -> %d", stopped, calls.Load())
	}

	// Re-enabling restarts the previously started background loop with the new TTL.
	checker.Configure(20*time.Millisecond, true)
	if !checker.Enabled() {
		t.Fatal("expected Enabled()=true after Configure(..., true)")
	}
	deadline = time.Now().Add(2 * time.Second)
	for calls.Load() <= stopped+1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if calls.Load() <= stopped+1 {
		t.Fatalf("expected restarted background ticker to refresh repeatedly, calls=%d stopped=%d", calls.Load(), stopped)
	}
}

func TestUpdateCheckerConfigureGenerationPreventsStaleOverwrite(t *testing.T) {
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var reqCount atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := reqCount.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			close(firstStarted)
			<-releaseFirst
			_, _ = w.Write([]byte(`{"tag_name":"v2.0.0","html_url":"https://example.test/v2.0.0"}`))
			return
		}
		_, _ = w.Write([]byte(`{"tag_name":"v3.0.0","html_url":"https://example.test/v3.0.0"}`))
	}))
	defer srv.Close()

	checker := NewUpdateCheckerWithConfig("1.4.1", srv.URL, srv.Client(), time.Hour)

	staleDone := make(chan UpdateInfo, 1)
	go func() {
		staleDone <- checker.Refresh(context.Background())
	}()
	<-firstStarted

	// Reconfigure while the first Refresh is in flight, then run a newer Refresh.
	checker.Configure(30*time.Minute, true)
	newer := checker.Refresh(context.Background())
	if newer.LatestVersion != "3.0.0" {
		t.Fatalf("expected newer Refresh to return 3.0.0, got %+v", newer)
	}

	// Release the stale in-flight Refresh and verify it does NOT overwrite 3.0.0.
	close(releaseFirst)
	<-staleDone

	cached := checker.Cached()
	if cached.LatestVersion != "3.0.0" {
		t.Fatalf("stale Refresh overwrote newer cached state: %+v", cached)
	}

	// Also verify disabling while a Refresh is in flight prevents stale write.
	reqCount.Store(0)
	firstStarted = make(chan struct{})
	releaseFirst = make(chan struct{})
	go func() {
		staleDone <- checker.Refresh(context.Background())
	}()
	<-firstStarted
	checker.Configure(time.Hour, false)
	close(releaseFirst)
	<-staleDone
	if got := checker.Cached(); got.LatestVersion != "" || got.UpdateAvailable {
		t.Fatalf("stale Refresh populated cache after Configure(..., false): %+v", got)
	}
}

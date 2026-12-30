package version

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"agy-byom/internal/termux"
)

const (
	maxReleaseMetadataBytes = 1 << 20   // 1 MiB
	maxChecksumsBytes       = 1 << 20   // 1 MiB
	maxReleaseAssetBytes    = 128 << 20 // 128 MiB
	selfUpdateHTTPTimeout   = 2 * time.Minute
	maxHTTPRedirects        = 10
)

// ApplyOptions configures StageRelease.
type ApplyOptions struct {
	Repo           string
	CurrentVersion string
	TargetBinary   string
	Force          bool
	Client         *http.Client
	APIBaseURL     string
}

// ApplyResult describes the outcome of staging (or checking) a release.
type ApplyResult struct {
	CurrentVersion    string `json:"currentVersion"`
	LatestVersion     string `json:"latestVersion"`
	TargetVersion     string `json:"targetVersion"`
	ReleaseURL        string `json:"releaseUrl,omitempty"`
	Repo              string `json:"repo"`
	CustomRepoWarning string `json:"customRepoWarning,omitempty"`
	StagedPath        string `json:"stagedPath,omitempty"`
	BinaryPath        string `json:"binaryPath,omitempty"`
	UpToDate          bool   `json:"upToDate"`
	NeedsRestart      bool   `json:"needsRestart"`
}

type githubReleasePayload struct {
	TagName    string               `json:"tag_name"`
	HTMLURL    string               `json:"html_url"`
	Draft      bool                 `json:"draft"`
	Prerelease bool                 `json:"prerelease"`
	Assets     []githubReleaseAsset `json:"assets"`
}

type githubReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

// StageRelease queries the latest non-draft, non-prerelease GitHub release for
// opts.Repo (defaulting to DefaultUpdateRepo), verifies the target asset's
// SHA-256 digest against SHA256SUMS.txt in a single streaming pass, extracts the
// executable if packaged as .tar.gz/.zip, and writes a ready-to-swap binary at
// Result.StagedPath.
func StageRelease(ctx context.Context, opts ApplyOptions) (ApplyResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	rawRepo := opts.Repo
	if rawRepo == "" {
		rawRepo = DefaultUpdateRepo
	}
	repo, err := NormalizeRepo(rawRepo)
	if err != nil {
		return ApplyResult{}, err
	}

	var customWarning string
	if repo != DefaultUpdateRepo {
		customWarning = fmt.Sprintf("updating from custom repository %q instead of official %q", repo, DefaultUpdateRepo)
	}

	curVer := strings.TrimSpace(opts.CurrentVersion)
	if curVer == "" {
		curVer = Version
	}

	targetBin := strings.TrimSpace(opts.TargetBinary)
	if targetBin == "" {
		exe, exeErr := os.Executable()
		if exeErr != nil {
			return ApplyResult{}, fmt.Errorf("resolve current executable: %w", exeErr)
		}
		targetBin = exe
	}
	targetBin, err = filepath.Abs(targetBin)
	if err != nil {
		return ApplyResult{}, fmt.Errorf("resolve target binary path: %w", err)
	}
	if resolved, rerr := filepath.EvalSymlinks(targetBin); rerr == nil {
		targetBin = resolved
	}
	CleanupStaleUpdateFiles(targetBin)

	allowLocalHTTP := strings.TrimSpace(opts.APIBaseURL) != ""
	apiURL, err := resolveStageAPIURL(opts.APIBaseURL, repo)
	if err != nil {
		return ApplyResult{}, err
	}
	client := hardenedUpdateClient(opts.Client, allowLocalHTTP)

	rel, err := fetchLatestRelease(ctx, client, apiURL, curVer)
	if err != nil {
		return ApplyResult{}, err
	}
	if rel.Draft {
		return ApplyResult{}, errors.New("latest release is a draft")
	}
	if rel.Prerelease {
		return ApplyResult{}, errors.New("latest release is a prerelease")
	}
	tag := strings.TrimSpace(rel.TagName)
	if tag == "" {
		return ApplyResult{}, errors.New("release payload has no tag_name")
	}
	latestVer := strings.TrimPrefix(strings.TrimPrefix(tag, "v"), "V")

	res := ApplyResult{
		CurrentVersion:    curVer,
		LatestVersion:     latestVer,
		TargetVersion:     latestVer,
		ReleaseURL:        rel.HTMLURL,
		Repo:              repo,
		CustomRepoWarning: customWarning,
		BinaryPath:        targetBin,
	}

	if CompareSemver(latestVer, curVer) <= 0 && !opts.Force {
		res.UpToDate = true
		return res, nil
	}

	asset, sumsAsset, err := selectReleaseAssets(rel.Assets, assetOS(), runtime.GOARCH)
	if err != nil {
		return ApplyResult{}, err
	}
	if err := validateDownloadURL(sumsAsset.BrowserDownloadURL, allowLocalHTTP); err != nil {
		return ApplyResult{}, fmt.Errorf("invalid SHA256SUMS.txt URL: %w", err)
	}
	if err := validateDownloadURL(asset.BrowserDownloadURL, allowLocalHTTP); err != nil {
		return ApplyResult{}, fmt.Errorf("invalid asset URL: %w", err)
	}

	expectedHash, err := fetchExpectedSHA256(ctx, client, sumsAsset.BrowserDownloadURL, curVer, asset.Name)
	if err != nil {
		return ApplyResult{}, err
	}

	stagedPath, err := downloadAndStageAsset(ctx, client, asset, expectedHash, curVer, targetBin)
	if err != nil {
		return ApplyResult{}, err
	}
	res.StagedPath = stagedPath
	return res, nil
}

// assetOS is the OS part of the release asset to download. A linux build running
// in Termux moves to the android one.
func assetOS() string {
	if termux.Active() {
		return "android"
	}
	return runtime.GOOS
}

func resolveStageAPIURL(apiBaseURL, repo string) (string, error) {
	base := strings.TrimSpace(apiBaseURL)
	if base == "" {
		return ReleaseAPIURLForRepo(repo), nil
	}
	if err := validateDownloadURL(base, true); err != nil {
		return "", fmt.Errorf("invalid APIBaseURL: %w", err)
	}
	base = strings.TrimRight(base, "/")
	if strings.HasSuffix(base, "/releases/latest") {
		return base, nil
	}
	return base + "/repos/" + repo + "/releases/latest", nil
}

func validateDownloadURL(rawURL string, allowLocalHTTP bool) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return err
	}
	if u.Host == "" {
		return errors.New("missing host")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if allowLocalHTTP && isLoopbackHost(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("insecure http URL %q rejected", rawURL)
	default:
		return fmt.Errorf("unsupported URL scheme %q", u.Scheme)
	}
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func hardenedUpdateClient(base *http.Client, allowLocalHTTP bool) *http.Client {
	var c http.Client
	if base != nil {
		c = *base
	} else {
		c.Timeout = selfUpdateHTTPTimeout
	}
	prevCheck := c.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxHTTPRedirects {
			return fmt.Errorf("stopped after %d redirects", maxHTTPRedirects)
		}
		if err := validateDownloadURL(req.URL.String(), allowLocalHTTP); err != nil {
			return err
		}
		if len(via) > 0 && !sameOriginURL(via[len(via)-1].URL, req.URL) {
			req.Header.Del("Authorization")
			req.Header.Del("Proxy-Authorization")
			req.Header.Del("Cookie")
		}
		if prevCheck != nil {
			return prevCheck(req, via)
		}
		return nil
	}
	return &c
}

func sameOriginURL(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

func fetchLatestRelease(ctx context.Context, client *http.Client, apiURL, curVer string) (githubReleasePayload, error) {
	reqCtx, cancel := context.WithTimeout(ctx, updateCheckTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, apiURL, nil)
	if err != nil {
		return githubReleasePayload{}, fmt.Errorf("build release request: %w", err)
	}
	req.Header.Set("User-Agent", "agy-byom/"+curVer)
	req.Header.Set("Accept", "application/vnd.github+json")

	res, err := client.Do(req)
	if err != nil {
		return githubReleasePayload{}, fmt.Errorf("fetch latest release: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return githubReleasePayload{}, fmt.Errorf("fetch latest release: unexpected status %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxReleaseMetadataBytes+1))
	if err != nil {
		return githubReleasePayload{}, fmt.Errorf("read latest release: %w", err)
	}
	if len(body) > maxReleaseMetadataBytes {
		return githubReleasePayload{}, errors.New("release metadata exceeds size limit")
	}
	var rel githubReleasePayload
	if err := json.Unmarshal(body, &rel); err != nil {
		return githubReleasePayload{}, fmt.Errorf("decode latest release: %w", err)
	}
	return rel, nil
}

func selectReleaseAssets(assets []githubReleaseAsset, goos, goarch string) (asset githubReleaseAsset, sums githubReleaseAsset, err error) {
	byName := make(map[string]githubReleaseAsset, len(assets))
	for _, a := range assets {
		if a.Name != "" {
			byName[a.Name] = a
		}
	}
	sums, ok := byName["SHA256SUMS.txt"]
	if !ok || strings.TrimSpace(sums.BrowserDownloadURL) == "" {
		return githubReleaseAsset{}, githubReleaseAsset{}, errors.New("release is missing SHA256SUMS.txt")
	}

	base := fmt.Sprintf("agy-byom-%s-%s", goos, goarch)
	var candidates []string
	if goos == "windows" {
		candidates = []string{base + ".exe", base + ".zip", base + ".tar.gz", base + ".tgz"}
	} else {
		candidates = []string{base, base + ".tar.gz", base + ".tgz", base + ".zip"}
	}
	for _, name := range candidates {
		if found, exists := byName[name]; exists && strings.TrimSpace(found.BrowserDownloadURL) != "" {
			return found, sums, nil
		}
	}
	return githubReleaseAsset{}, githubReleaseAsset{}, fmt.Errorf("release has no asset for %s/%s", goos, goarch)
}

func fetchExpectedSHA256(ctx context.Context, client *http.Client, sumsURL, curVer, assetName string) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, updateCheckTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, sumsURL, nil)
	if err != nil {
		return "", fmt.Errorf("build SHA256SUMS.txt request: %w", err)
	}
	req.Header.Set("User-Agent", "agy-byom/"+curVer)

	res, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download SHA256SUMS.txt: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download SHA256SUMS.txt: unexpected status %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxChecksumsBytes+1))
	if err != nil {
		return "", fmt.Errorf("read SHA256SUMS.txt: %w", err)
	}
	if len(body) > maxChecksumsBytes {
		return "", errors.New("SHA256SUMS.txt exceeds size limit")
	}
	return parseSHA256Sums(string(body), assetName)
}

func parseSHA256Sums(contents, assetName string) (string, error) {
	var matched string
	for _, rawLine := range strings.Split(contents, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum := strings.ToLower(fields[0])
		name := strings.TrimPrefix(strings.TrimPrefix(fields[1], "*"), "./")
		if name != assetName {
			continue
		}
		if len(sum) != 64 {
			return "", fmt.Errorf("invalid SHA-256 digest length for %s in SHA256SUMS.txt", assetName)
		}
		if _, err := hex.DecodeString(sum); err != nil {
			return "", fmt.Errorf("invalid SHA-256 digest for %s in SHA256SUMS.txt: %w", assetName, err)
		}
		if matched != "" && matched != sum {
			return "", fmt.Errorf("conflicting SHA256SUMS.txt entries for %s", assetName)
		}
		matched = sum
	}
	if matched == "" {
		return "", fmt.Errorf("no checksum entry for %s in SHA256SUMS.txt", assetName)
	}
	return matched, nil
}

func downloadAndStageAsset(ctx context.Context, client *http.Client, asset githubReleaseAsset, expectedHex, curVer, targetBin string) (string, error) {
	if asset.Size > maxReleaseAssetBytes {
		return "", fmt.Errorf("asset %s size (%d bytes) exceeds %d byte limit", asset.Name, asset.Size, maxReleaseAssetBytes)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.BrowserDownloadURL, nil)
	if err != nil {
		return "", fmt.Errorf("build asset download request: %w", err)
	}
	req.Header.Set("User-Agent", "agy-byom/"+curVer)

	res, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", asset.Name, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: unexpected status %d", asset.Name, res.StatusCode)
	}
	if res.ContentLength > maxReleaseAssetBytes {
		return "", fmt.Errorf("asset %s Content-Length (%d bytes) exceeds %d byte limit", asset.Name, res.ContentLength, maxReleaseAssetBytes)
	}

	stageDir := filepath.Dir(targetBin)
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return "", fmt.Errorf("prepare staging directory: %w", err)
	}

	dlFile, err := os.CreateTemp(stageDir, ".agy-byom-dl-*")
	if err != nil {
		return "", fmt.Errorf("create download temp file: %w", err)
	}
	dlPath := dlFile.Name()
	removeDL := true
	defer func() {
		_ = dlFile.Close()
		if removeDL {
			_ = os.Remove(dlPath)
		}
	}()

	hasher := sha256.New()
	limited := io.LimitReader(res.Body, maxReleaseAssetBytes+1)
	n, err := io.Copy(dlFile, io.TeeReader(limited, hasher))
	if err != nil {
		return "", fmt.Errorf("download %s: %w", asset.Name, err)
	}
	if n > maxReleaseAssetBytes {
		return "", fmt.Errorf("asset %s exceeds %d byte limit", asset.Name, maxReleaseAssetBytes)
	}

	actualHex := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(actualHex, expectedHex) {
		return "", fmt.Errorf("checksum mismatch for %s: got %s, want %s", asset.Name, actualHex, expectedHex)
	}

	stagePattern := ".agy-byom-stage-*"
	if runtime.GOOS == "windows" {
		stagePattern = ".agy-byom-stage-*.exe"
	}
	stagedFile, err := os.CreateTemp(stageDir, stagePattern)
	if err != nil {
		return "", fmt.Errorf("create staged binary file: %w", err)
	}
	stagedPath := stagedFile.Name()
	removeStaged := true
	defer func() {
		if stagedFile != nil {
			_ = stagedFile.Close()
		}
		if removeStaged {
			_ = os.Remove(stagedPath)
		}
	}()

	lowerName := strings.ToLower(asset.Name)
	switch {
	case strings.HasSuffix(lowerName, ".tar.gz"), strings.HasSuffix(lowerName, ".tgz"):
		if _, err := dlFile.Seek(0, io.SeekStart); err != nil {
			return "", err
		}
		if err := extractBinaryFromTarGz(dlFile, stagedFile, runtime.GOOS, runtime.GOARCH); err != nil {
			return "", err
		}
	case strings.HasSuffix(lowerName, ".zip"):
		stat, err := dlFile.Stat()
		if err != nil {
			return "", err
		}
		if err := extractBinaryFromZip(dlFile, stat.Size(), stagedFile, runtime.GOOS, runtime.GOARCH); err != nil {
			return "", err
		}
	default:
		// Raw binary: close both files and atomically rename the verified
		// download to stagedPath so no extra copy is needed.
		if err := stagedFile.Close(); err != nil {
			return "", err
		}
		stagedFile = nil
		if err := dlFile.Sync(); err != nil {
			return "", err
		}
		if err := dlFile.Close(); err != nil {
			return "", err
		}
		if err := os.Rename(dlPath, stagedPath); err != nil {
			return "", fmt.Errorf("finalize staged binary: %w", err)
		}
		removeDL = false
		if runtime.GOOS != "windows" {
			if err := os.Chmod(stagedPath, 0o755); err != nil {
				return "", fmt.Errorf("chmod staged binary: %w", err)
			}
		}
		removeStaged = false
		return stagedPath, nil
	}

	if err := stagedFile.Sync(); err != nil {
		return "", err
	}
	if err := stagedFile.Close(); err != nil {
		return "", err
	}
	stagedFile = nil
	if runtime.GOOS != "windows" {
		if err := os.Chmod(stagedPath, 0o755); err != nil {
			return "", fmt.Errorf("chmod staged binary: %w", err)
		}
	}
	removeStaged = false
	return stagedPath, nil
}

func extractBinaryFromTarGz(r io.Reader, dst io.Writer, goos, goarch string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("open tar.gz archive: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read tar.gz archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if !archiveEntryMatchesBinary(hdr.Name, goos, goarch) {
			continue
		}
		n, err := io.Copy(dst, io.LimitReader(tr, maxReleaseAssetBytes+1))
		if err != nil {
			return fmt.Errorf("extract %s: %w", hdr.Name, err)
		}
		if n > maxReleaseAssetBytes {
			return fmt.Errorf("extracted binary %s exceeds %d byte limit", hdr.Name, maxReleaseAssetBytes)
		}
		return nil
	}
	return fmt.Errorf("no agy-byom executable found in tar.gz archive for %s/%s", goos, goarch)
}

func extractBinaryFromZip(ra io.ReaderAt, size int64, dst io.Writer, goos, goarch string) error {
	zr, err := zip.NewReader(ra, size)
	if err != nil {
		return fmt.Errorf("open zip archive: %w", err)
	}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || f.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if !archiveEntryMatchesBinary(f.Name, goos, goarch) {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("open zip entry %s: %w", f.Name, err)
		}
		n, copyErr := io.Copy(dst, io.LimitReader(rc, maxReleaseAssetBytes+1))
		closeErr := rc.Close()
		if copyErr != nil {
			return fmt.Errorf("extract %s: %w", f.Name, copyErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close zip entry %s: %w", f.Name, closeErr)
		}
		if n > maxReleaseAssetBytes {
			return fmt.Errorf("extracted binary %s exceeds %d byte limit", f.Name, maxReleaseAssetBytes)
		}
		return nil
	}
	return fmt.Errorf("no agy-byom executable found in zip archive for %s/%s", goos, goarch)
}

func archiveEntryMatchesBinary(entryName, goos, goarch string) bool {
	cleaned := strings.ReplaceAll(strings.TrimSpace(entryName), "\\", "/")
	if cleaned == "" || strings.HasSuffix(cleaned, "/") {
		return false
	}
	base := path.Base(cleaned)
	if goos == "windows" {
		return base == "agy-byom.exe" || base == fmt.Sprintf("agy-byom-%s-%s.exe", goos, goarch)
	}
	return base == "agy-byom" || base == fmt.Sprintf("agy-byom-%s-%s", goos, goarch)
}

// CleanupStaleUpdateFiles best-effort removes leftover updater staging files
// (`.agy-byom-stage-*`, `.agy-byom-copy-*`, `.agy-byom-dl-*`,
// `.agy-byom-swap-*`) and stale `*.old` backups next to binaryPath, ignoring
// removal or lock errors.
func CleanupStaleUpdateFiles(binaryPath string) {
	trimmed := strings.TrimSpace(binaryPath)
	if trimmed == "" {
		return
	}
	absBin, err := filepath.Abs(trimmed)
	if err != nil {
		return
	}
	dir := filepath.Dir(absBin)
	targetBase := filepath.Base(absBin)

	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if isStaleUpdateSibling(entry.Name(), targetBase) {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}

func isStaleUpdateSibling(name, targetBase string) bool {
	if name == "" || name == targetBase {
		return false
	}
	if runtime.GOOS == "windows" && strings.EqualFold(name, targetBase) {
		return false
	}
	if strings.HasPrefix(name, ".agy-byom-stage-") ||
		strings.HasPrefix(name, ".agy-byom-copy-") ||
		strings.HasPrefix(name, ".agy-byom-dl-") ||
		strings.HasPrefix(name, ".agy-byom-swap-") {
		return true
	}
	if name == targetBase+".old" || strings.HasPrefix(name, targetBase+".old.") {
		return true
	}
	if runtime.GOOS == "windows" {
		oldPrefix := strings.ToLower(targetBase + ".old")
		if strings.EqualFold(name, targetBase+".old") || strings.HasPrefix(strings.ToLower(name), oldPrefix+".") {
			return true
		}
	}
	lower := strings.ToLower(name)
	return strings.HasPrefix(lower, "agy-byom") && (strings.HasSuffix(lower, ".old") || strings.Contains(lower, ".old."))
}

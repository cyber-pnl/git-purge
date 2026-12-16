package cli

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

const (
	releaseRepo    = "cyber-pnl/git-purge"
	checksumsAsset = "checksums.txt"
	maxDownload    = 200 << 20
)

// Overridable in tests.
var (
	apiBaseURL = "https://api.github.com"
	httpClient = &http.Client{
		Timeout: 5 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" {
				return fmt.Errorf("refusing non-HTTPS redirect to %s", req.URL)
			}
			return nil
		},
	}
)

type releaseInfo struct {
	TagName string  `json:"tag_name"`
	Assets  []asset `json:"assets"`
}

type asset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type upgradeOptions struct {
	check  bool
	yes    bool
	target string
}

func newUpgradeCmd(yes *bool) *cobra.Command {
	var check bool
	cmd := &cobra.Command{
		Use:           "upgrade",
		Short:         "Upgrade git-purge to the latest release",
		Long:          "Download the latest GitHub release, verify its checksum, and replace the current binary.",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runUpgrade(upgradeOptions{check: check, yes: *yes})
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "only check whether a newer version is available")
	return cmd
}

func runUpgrade(opts upgradeOptions) error {
	current := resolvedVersion()
	rel, err := fetchLatestRelease()
	if err != nil {
		return err
	}
	latest := rel.TagName

	if compareVersions(latest, current) <= 0 {
		fmt.Printf("git-purge %s is already up to date (latest: %s)\n", current, latest)
		return nil
	}
	if opts.check {
		fmt.Printf("A newer version is available: %s (current: %s)\n", latest, current)
		fmt.Println("Run 'git-purge upgrade' to install it.")
		return nil
	}

	target, err := executablePath(opts.target)
	if err != nil {
		return err
	}
	if !opts.yes {
		ok, err := askConfirm(fmt.Sprintf("Upgrade git-purge from %s to %s?", current, latest))
		if err != nil {
			return err
		}
		if !ok {
			fmt.Println("Upgrade cancelled.")
			return nil
		}
	}

	name := archiveName(runtime.GOOS, runtime.GOARCH)
	fmt.Printf("Upgrading git-purge %s -> %s\n", current, latest)
	fmt.Printf("Downloading %s...\n", name)

	tmpDir, err := os.MkdirTemp("", "git-purge-upgrade-*")
	if err != nil {
		return fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	archivePath, err := downloadReleaseAsset(rel, name, tmpDir)
	if err != nil {
		return err
	}
	binaryPath, err := extractBinary(archivePath, tmpDir, runtime.GOOS)
	if err != nil {
		return err
	}
	if err := installBinary(binaryPath, target); err != nil {
		return err
	}
	fmt.Printf("Installed %s (%s).\n", target, latest)
	return nil
}

func executablePath(override string) (string, error) {
	if override != "" {
		return override, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locate current executable: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return exe, nil
}

func askConfirm(prompt string) (bool, error) {
	fmt.Printf("%s [y/N] ", prompt)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("read confirmation: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true, nil
	default:
		return false, nil
	}
}

func fetchLatestRelease() (*releaseInfo, error) {
	url := strings.TrimRight(apiBaseURL, "/") + "/repos/" + releaseRepo + "/releases/latest"
	req, err := http.NewRequest(http.MethodGet, url, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("build release request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "git-purge/"+resolvedVersion())
	if token := os.Getenv("GITHUB_TOKEN"); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch latest release: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("fetch latest release: %s (set GITHUB_TOKEN to raise the API rate limit)", resp.Status)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch latest release: %s", resp.Status)
	}

	var rel releaseInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel); err != nil {
		return nil, fmt.Errorf("decode release: %w", err)
	}
	if rel.TagName == "" {
		return nil, errors.New("latest release has no tag")
	}
	return &rel, nil
}

func downloadReleaseAsset(rel *releaseInfo, name, dir string) (string, error) {
	var assetURL string
	for _, a := range rel.Assets {
		if a.Name == name {
			assetURL = a.BrowserDownloadURL
			break
		}
	}
	if assetURL == "" {
		return "", fmt.Errorf("release %s does not provide %s (unsupported %s/%s?)", rel.TagName, name, runtime.GOOS, runtime.GOARCH)
	}

	path := filepath.Join(dir, name)
	if err := downloadFile(assetURL, path); err != nil {
		return "", err
	}
	if err := verifyChecksum(rel, name, path); err != nil {
		return "", err
	}
	return path, nil
}

func downloadFile(url, path string) error {
	resp, err := httpClient.Get(url)
	if err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: %s", url, resp.Status)
	}

	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxDownload+1))
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", path, err)
	}
	if n > maxDownload {
		return fmt.Errorf("download %s exceeds size limit", url)
	}
	return nil
}

func verifyChecksum(rel *releaseInfo, name, path string) error {
	var checksumsURL string
	for _, a := range rel.Assets {
		if a.Name == checksumsAsset {
			checksumsURL = a.BrowserDownloadURL
			break
		}
	}
	if checksumsURL == "" {
		return fmt.Errorf("release %s does not provide %s", rel.TagName, checksumsAsset)
	}

	data, err := downloadBytes(checksumsURL, 1<<20)
	if err != nil {
		return err
	}
	want, err := findChecksum(data, name)
	if err != nil {
		return err
	}
	got, err := fileSHA256(path)
	if err != nil {
		return err
	}
	if !strings.EqualFold(want, got) {
		return fmt.Errorf("checksum mismatch for %s: expected %s, got %s", name, want, got)
	}
	return nil
}

func downloadBytes(url string, limit int64) ([]byte, error) {
	resp, err := httpClient.Get(url)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: %s", url, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", url, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("download %s exceeds size limit", url)
	}
	return data, nil
}

func findChecksum(data []byte, name string) (string, error) {
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[1] != name {
			continue
		}
		if len(fields[0]) != sha256.Size*2 {
			return "", fmt.Errorf("invalid checksum for %s", name)
		}
		return fields[0], nil
	}
	return "", fmt.Errorf("%s has no entry for %s", checksumsAsset, name)
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func archiveName(goos, goarch string) string {
	ext := "tar.gz"
	if goos == "windows" {
		ext = "zip"
	}
	return fmt.Sprintf("git-purge_%s_%s.%s", goos, goarch, ext)
}

func extractBinary(archivePath, dir, goos string) (string, error) {
	name := "git-purge"
	if goos == "windows" {
		name += ".exe"
	}
	if strings.HasSuffix(archivePath, ".zip") {
		return extractZipBinary(archivePath, dir, name)
	}
	return extractTarGzBinary(archivePath, dir, name)
}

func extractTarGzBinary(archivePath, dir, name string) (string, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return "", fmt.Errorf("open archive: %w", err)
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", fmt.Errorf("read gzip: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("read tar: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg || filepath.Base(hdr.Name) != name {
			continue
		}
		out := filepath.Join(dir, name)
		if err := writeBinary(out, tr); err != nil {
			return "", err
		}
		return out, nil
	}
	return "", fmt.Errorf("archive does not contain %s", name)
}

func extractZipBinary(archivePath, dir, name string) (string, error) {
	r, err := zip.OpenReader(archivePath)
	if err != nil {
		return "", fmt.Errorf("open zip: %w", err)
	}
	defer r.Close()

	for _, f := range r.File {
		if f.FileInfo().IsDir() || filepath.Base(f.Name) != name {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", fmt.Errorf("open %s in zip: %w", name, err)
		}
		out := filepath.Join(dir, name)
		err = writeBinary(out, rc)
		_ = rc.Close()
		if err != nil {
			return "", err
		}
		return out, nil
	}
	return "", fmt.Errorf("archive does not contain %s", name)
}

func writeBinary(path string, r io.Reader) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	n, err := io.Copy(f, io.LimitReader(r, maxDownload+1))
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", path, err)
	}
	if n > maxDownload {
		return fmt.Errorf("binary %s exceeds size limit", path)
	}
	return os.Chmod(path, 0o755)
}

func installBinary(newPath, target string) error {
	if resolved, err := filepath.EvalSymlinks(target); err == nil {
		target = resolved
	}

	tmp, err := os.CreateTemp(filepath.Dir(target), ".git-purge-upgrade-*")
	if err != nil {
		return fmt.Errorf("create temp file next to %s: %w (try running with sufficient permissions)", target, err)
	}
	tmpName := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}()

	src, err := os.Open(newPath)
	if err != nil {
		return fmt.Errorf("open new binary: %w", err)
	}
	defer src.Close()

	if _, err := io.Copy(tmp, src); err != nil {
		return fmt.Errorf("copy new binary: %w", err)
	}
	if err := tmp.Chmod(0o755); err != nil {
		return fmt.Errorf("chmod new binary: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close new binary: %w", err)
	}

	if runtime.GOOS == "windows" {
		old := target + ".old"
		_ = os.Remove(old)
		if err := os.Rename(target, old); err != nil {
			return fmt.Errorf("replace %s: %w", target, err)
		}
		if err := os.Rename(tmpName, target); err != nil {
			_ = os.Rename(old, target)
			return fmt.Errorf("install %s: %w", target, err)
		}
		_ = os.Remove(old)
		return nil
	}

	if err := os.Rename(tmpName, target); err != nil {
		return fmt.Errorf("replace %s: %w (try running with sufficient permissions)", target, err)
	}
	return nil
}

type semver struct {
	major, minor, patch int
	pre                 string
}

func parseSemver(s string) (semver, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if s == "" {
		return semver{}, false
	}
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	var pre string
	if i := strings.IndexByte(s, '-'); i >= 0 {
		pre = s[i+1:]
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	nums := make([]int, 3)
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return semver{}, false
		}
		nums[i] = n
	}
	return semver{major: nums[0], minor: nums[1], patch: nums[2], pre: pre}, true
}

func compareVersions(a, b string) int {
	av, aok := parseSemver(a)
	bv, bok := parseSemver(b)
	switch {
	case !aok && !bok:
		return 0
	case !aok:
		return -1
	case !bok:
		return 1
	}
	if c := cmpInt(av.major, bv.major); c != 0 {
		return c
	}
	if c := cmpInt(av.minor, bv.minor); c != 0 {
		return c
	}
	if c := cmpInt(av.patch, bv.patch); c != 0 {
		return c
	}
	switch {
	case av.pre == "" && bv.pre == "":
		return 0
	case av.pre == "":
		return 1
	case bv.pre == "":
		return -1
	default:
		return strings.Compare(av.pre, bv.pre)
	}
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

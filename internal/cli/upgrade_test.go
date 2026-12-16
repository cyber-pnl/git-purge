package cli

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"v0.2.0", "v0.2.0", 0},
		{"v0.2.0", "v0.1.9", 1},
		{"v0.1.9", "v0.2.0", -1},
		{"v1.0.0", "v0.9.9", 1},
		{"0.2.0", "v0.2.0", 0},
		{"v0.2.0", "dev", 1},
		{"dev", "v0.2.0", -1},
		{"v0.2.0-rc1", "v0.2.0", -1},
		{"v0.2.0", "v0.2.0-rc1", 1},
		{"v0.2.1", "v0.2.0", 1},
		{"v0.2.0+build", "v0.2.0", 0},
	}
	for _, tt := range tests {
		if got := compareVersions(tt.a, tt.b); got != tt.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestArchiveName(t *testing.T) {
	tests := []struct {
		goos, goarch, want string
	}{
		{"linux", "amd64", "git-purge_linux_amd64.tar.gz"},
		{"darwin", "arm64", "git-purge_darwin_arm64.tar.gz"},
		{"windows", "amd64", "git-purge_windows_amd64.zip"},
	}
	for _, tt := range tests {
		if got := archiveName(tt.goos, tt.goarch); got != tt.want {
			t.Errorf("archiveName(%q, %q) = %q, want %q", tt.goos, tt.goarch, got, tt.want)
		}
	}
}

func TestFindChecksum(t *testing.T) {
	hash := strings.Repeat("a", 64)
	data := []byte(hash + "  other.tar.gz\n" + hash + "  target.tar.gz\n")
	got, err := findChecksum(data, "target.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	if got != hash {
		t.Errorf("got %q, want %q", got, hash)
	}
	if _, err := findChecksum(data, "missing.tar.gz"); err == nil {
		t.Error("expected error for missing checksum")
	}
}

func TestExtractBinaryTarGz(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "a.tar.gz")
	if err := os.WriteFile(archive, makeTarGz(t, "git-purge", []byte("fake")), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := extractBinary(archive, dir, "linux")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "fake" {
		t.Errorf("got %q", data)
	}
}

func TestExtractBinaryZip(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "a.zip")
	if err := os.WriteFile(archive, makeZip(t, "git-purge.exe", []byte("fake")), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := extractBinary(archive, dir, "windows")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "fake" {
		t.Errorf("got %q", data)
	}
}

func TestRunUpgrade(t *testing.T) {
	setVersion(t, "v0.1.0")
	fakeBinary := []byte("#!/bin/sh\necho upgraded\n")
	archive := testArchive(t, fakeBinary)
	newReleaseServer(t, "v9.9.9", archive, sha256Hex(archive))

	target := filepath.Join(t.TempDir(), "git-purge")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := runUpgrade(upgradeOptions{yes: true, target: target}); err != nil {
		t.Fatalf("runUpgrade: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, fakeBinary) {
		t.Errorf("target was not replaced: %q", got)
	}
}

func TestRunUpgradeAlreadyUpToDate(t *testing.T) {
	setVersion(t, "v9.9.9")
	archive := testArchive(t, []byte("new"))
	newReleaseServer(t, "v9.9.9", archive, sha256Hex(archive))

	target := filepath.Join(t.TempDir(), "git-purge")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := runUpgrade(upgradeOptions{yes: true, target: target}); err != nil {
		t.Fatalf("runUpgrade: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "old" {
		t.Errorf("target should not be replaced, got %q", got)
	}
}

func TestRunUpgradeCheckOnly(t *testing.T) {
	setVersion(t, "v0.1.0")
	archive := testArchive(t, []byte("new"))
	newReleaseServer(t, "v9.9.9", archive, sha256Hex(archive))

	target := filepath.Join(t.TempDir(), "git-purge")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := runUpgrade(upgradeOptions{check: true, yes: true, target: target}); err != nil {
		t.Fatalf("runUpgrade: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "old" {
		t.Errorf("check must not replace the binary, got %q", got)
	}
}

func TestRunUpgradeRejectsBadChecksum(t *testing.T) {
	setVersion(t, "v0.1.0")
	archive := testArchive(t, []byte("new"))
	newReleaseServer(t, "v9.9.9", archive, strings.Repeat("0", 64))

	target := filepath.Join(t.TempDir(), "git-purge")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := runUpgrade(upgradeOptions{yes: true, target: target})
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum mismatch, got %v", err)
	}
	got, readErr := os.ReadFile(target)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(got) != "old" {
		t.Errorf("binary must not be replaced on checksum mismatch, got %q", got)
	}
}

func setVersion(t *testing.T, v string) {
	t.Helper()
	old := Version
	Version = v
	t.Cleanup(func() { Version = old })
}

func newReleaseServer(t *testing.T, tag string, archive []byte, checksum string) {
	t.Helper()
	assetName := archiveName(runtime.GOOS, runtime.GOARCH)

	var serverURL string
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/"+releaseRepo+"/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(releaseInfo{
			TagName: tag,
			Assets: []asset{
				{Name: assetName, BrowserDownloadURL: serverURL + "/archive"},
				{Name: checksumsAsset, BrowserDownloadURL: serverURL + "/checksums.txt"},
			},
		})
	})
	mux.HandleFunc("/archive", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(archive)
	})
	mux.HandleFunc("/checksums.txt", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "%s  %s\n", checksum, assetName)
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	serverURL = srv.URL

	oldAPI := apiBaseURL
	apiBaseURL = srv.URL
	t.Cleanup(func() { apiBaseURL = oldAPI })
}

func testArchive(t *testing.T, content []byte) []byte {
	t.Helper()
	if runtime.GOOS == "windows" {
		return makeZip(t, "git-purge.exe", content)
	}
	return makeTarGz(t, "git-purge", content)
}

func makeTarGz(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{
		Name:     name,
		Mode:     0o755,
		Size:     int64(len(content)),
		Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeZip(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

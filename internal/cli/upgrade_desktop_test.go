package cli

import (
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

	pvmBuildinfo "github.com/huangzheng2016/pvm/internal/buildinfo"
)

func TestUpgradeDesktopToTagProceedsWhenCLIMatches(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell stub for gh attestation verify")
	}
	home := t.TempDir()
	t.Setenv("PVM_HOME", home)

	binDir := t.TempDir()
	ghStub := filepath.Join(binDir, "gh")
	if err := os.WriteFile(ghStub, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	assetBody := []byte("fake-desktop-installer-payload")
	assetSum := sha256.Sum256(assetBody)
	sumsBody := []byte(hex.EncodeToString(assetSum[:]) + "  pvm_windows_amd64_setup.exe\n")

	dlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2.0.0/pvm_windows_amd64_setup.exe":
			_, _ = w.Write(assetBody)
		case "/v2.0.0/SHA256SUMS":
			_, _ = w.Write(sumsBody)
		default:
			http.NotFound(w, r)
		}
	}))
	defer dlSrv.Close()

	attSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"attestations":[{"bundle":{"mediaType":"fake"}}]}`)
	}))
	defer attSrv.Close()

	prevBase := releaseDownloadBase
	prevAtt := attestationAPI
	prevVer := pvmBuildinfo.Version
	t.Cleanup(func() {
		releaseDownloadBase = prevBase
		attestationAPI = prevAtt
		pvmBuildinfo.Version = prevVer
	})
	releaseDownloadBase = dlSrv.URL
	attestationAPI = attSrv.URL
	pvmBuildinfo.Version = "v2.0.0"

	code, out := captureStdout(t, func() int {
		return cmdUpgradeDesktop(false, "v2.0.0", "", "exe", "", true, false)
	})
	if code != 0 {
		t.Fatalf("cmdUpgradeDesktop exit %d, stdout=%q", code, out)
	}
	saved := filepath.Join(home, "downloads", "v2.0.0", "pvm_windows_amd64_setup.exe")
	got, err := os.ReadFile(saved)
	if err != nil {
		t.Fatalf("expected downloaded installer at %s: %v", saved, err)
	}
	if string(got) != string(assetBody) {
		t.Fatalf("downloaded content mismatch: got %q", got)
	}
}

func TestUpgradeDesktopCheckUpToDateMentionsToFlag(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PVM_HOME", home)
	prevVer := pvmBuildinfo.Version
	t.Cleanup(func() { pvmBuildinfo.Version = prevVer })
	pvmBuildinfo.Version = "v2.0.0"

	code, out := captureStdout(t, func() int {
		return cmdUpgradeDesktop(true, "v2.0.0", "", "exe", "", true, false)
	})
	if code != 0 {
		t.Fatalf("exit %d, out=%q", code, out)
	}
	if !strings.Contains(out, "--to v2.0.0") {
		t.Fatalf("expected --to hint in output, got %q", out)
	}
}

func TestUpgradeDesktopCheckNoDowngrade(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PVM_HOME", home)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/releases/latest" {
			_ = json.NewEncoder(w).Encode(ghRelease{
				TagName:     "v1.7.7",
				HTMLURL:     "https://example.com/releases/tag/v1.7.7",
				PublishedAt: "2026-12-28T00:00:00Z",
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	prevAPI := releaseAPIBase
	prevRaw := rawContentBase
	prevVer := pvmBuildinfo.Version
	prevJSON := jsonOutput
	t.Cleanup(func() {
		releaseAPIBase = prevAPI
		rawContentBase = prevRaw
		pvmBuildinfo.Version = prevVer
		jsonOutput = prevJSON
	})
	releaseAPIBase = srv.URL + "/releases"
	rawContentBase = srv.URL
	pvmBuildinfo.Version = "v2.1.0"

	jsonOutput = false
	code, out := captureStdout(t, func() int {
		return cmdUpgradeDesktop(true, "", "", "exe", "", true, false)
	})
	if code != 0 {
		t.Fatalf("text check exit %d, out=%q", code, out)
	}
	if !strings.Contains(out, "already up to date") {
		t.Fatalf("expected already up to date in text output, got %q", out)
	}

	jsonOutput = true
	code, out = captureStdout(t, func() int {
		return cmdUpgradeDesktop(true, "", "", "exe", "", true, false)
	})
	if code != 0 {
		t.Fatalf("json check exit %d, out=%q", code, out)
	}
	var resp struct {
		Status string `json:"status"`
		Data   struct {
			Current   string `json:"current"`
			Latest    string `json:"latest"`
			Available bool   `json:"available"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("decode json output %q: %v", out, err)
	}
	if resp.Data.Available || resp.Data.Current != "v2.1.0" || resp.Data.Latest != "v1.7.7" {
		t.Fatalf("unexpected json response: %+v", resp)
	}
}

func TestUpgradeDownloadDesktopQuietIdempotentAndPrune(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PVM_HOME", home)
	// Ensure no gh or network can be used during cache hit.
	t.Setenv("PATH", t.TempDir())

	downloadsRoot := filepath.Join(home, "downloads")
	oldDir := filepath.Join(downloadsRoot, "v1.8.0")
	keepDir := filepath.Join(downloadsRoot, "v1.9.0")
	newerDir := filepath.Join(downloadsRoot, "v2.1.0")
	for _, d := range []string{oldDir, keepDir, newerDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	kind := AvailableDesktopInstallers()[0]
	asset, err := desktopReleaseAsset(kind)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte("verified-desktop-installer")
	sum := sha256.Sum256(body)
	if err := os.WriteFile(filepath.Join(keepDir, asset), body, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(keepDir, "SHA256SUMS"), []byte(hex.EncodeToString(sum[:])+"  "+asset+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	prevBase := releaseDownloadBase
	prevAPI := releaseAPIBase
	prevAtt := attestationAPI
	prevJSON := jsonOutput
	t.Cleanup(func() {
		releaseDownloadBase = prevBase
		releaseAPIBase = prevAPI
		attestationAPI = prevAtt
		jsonOutput = prevJSON
	})
	releaseDownloadBase = "http://127.0.0.1:1"
	releaseAPIBase = "http://127.0.0.1:1"
	attestationAPI = "http://127.0.0.1:1"
	jsonOutput = false

	code, out := captureStdout(t, func() int {
		return CmdUpgrade([]string{"download", "--desktop", "--to", "v1.9.0", "--installer", kind, "--quiet"})
	})
	if code != 0 {
		t.Fatalf("download --desktop --quiet exit %d, out=%q", code, out)
	}
	if out != "" {
		t.Fatalf("expected empty stdout with --quiet, got %q", out)
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatalf("expected old dir %s to be pruned, err=%v", oldDir, err)
	}
	if _, err := os.Stat(newerDir); err != nil {
		t.Fatalf("expected newer dir %s to be kept, err=%v", newerDir, err)
	}

	// Verify --json reports cached=true with zero network.
	code, out = captureStdout(t, func() int {
		return CmdUpgrade([]string{"download", "--desktop", "--to", "v1.9.0", "--installer", kind, "--json"})
	})
	if code != 0 {
		t.Fatalf("download --desktop --json exit %d, out=%q", code, out)
	}
	var resp struct {
		Status string `json:"status"`
		Data   struct {
			Latest string `json:"latest"`
			Cached bool   `json:"cached"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("decode json %q: %v", out, err)
	}
	if resp.Status != "completed" || resp.Data.Latest != "v1.9.0" || !resp.Data.Cached {
		t.Fatalf("unexpected json response: %+v", resp)
	}
}

func TestUpgradeDownloadJSONError(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PVM_HOME", home)
	prevJSON := jsonOutput
	t.Cleanup(func() { jsonOutput = prevJSON })

	code, out := captureStdout(t, func() int {
		return CmdUpgrade([]string{"download", "--desktop", "--installer", "bogus", "--json"})
	})
	if code == 0 {
		t.Fatalf("expected nonzero exit for invalid installer")
	}
	var resp struct {
		Status string `json:"status"`
		Error  struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("expected JSON error output, got %q: %v", out, err)
	}
	if resp.Status != "error" || !strings.Contains(resp.Error.Message, "invalid --installer") {
		t.Fatalf("unexpected JSON error payload: %+v", resp)
	}
}

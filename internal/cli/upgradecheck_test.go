package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/buildinfo"
	"github.com/huangzheng2016/pvm/internal/paths"
)

func TestVersionNewer(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"v0.2.0", "v0.1.0", true},
		{"v0.1.1", "0.1.0-m1", true},
		{"v0.1.0", "0.1.0-m1", true}, // release outranks pre-release of same triple
		{"v0.1.0", "v0.1.0", false},
		{"v0.1.0", "v0.2.0", false},
		{"0.1.0-m1", "v0.1.0", false},
		{"garbage", "v0.1.0", false},
		{"v1.7.7", "v1.8.0", false},
		{"v1.7.7", "v1.7.8-rc1", false},
		{"v1.7.7", "v2.0.1-rc2", false},
		{"v1.7.7", "v1.7.7-dev", false},
		{"v1.7.7", "v1.7.7+local", false},
		{"v1.7.7", "dev", false},
		{"v1.7.7", "garbage", false},
		{"v1.7.8", "v1.7.8-rc1", true},
		{"v1.7.8-rc1", "v1.7.8", false},
		{"v1.7.8-rc10", "v1.7.8-rc2", true},
		{"v1.7.8-rc2", "v1.7.8-rc10", false},
	}
	for _, c := range cases {
		if got := versionNewer(c.a, c.b); got != c.want {
			t.Errorf("versionNewer(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestUpgradeCheckFailureBackoff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run", "version-check.json")
	now := time.Now()
	calls := 0
	fetch := func() (string, error) { calls++; return "", errors.New("offline") }
	refreshUpgradeCheck(path, now, fetch)
	refreshUpgradeCheck(path, now.Add(time.Hour), fetch)
	if calls != 1 {
		t.Fatalf("failed check retried immediately: %d", calls)
	}
	refreshUpgradeCheck(path, now.Add(25*time.Hour), fetch)
	if calls != 2 {
		t.Fatalf("failed check never retried: %d", calls)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0600 {
		t.Fatalf("cache mode %o", st.Mode().Perm())
	}
}

func TestUpgradeCheckDefaultDoesNotConnect(t *testing.T) {
	t.Setenv("PVM_HOME", t.TempDir())
	t.Setenv("PVM_UPDATE_CHECK", "")
	t.Setenv("PVM_NO_UPDATE_CHECK", "")
	oldVersion := buildinfo.Version
	buildinfo.Version = "v1.0.0"
	t.Cleanup(func() { buildinfo.Version = oldVersion })
	transport := http.DefaultTransport
	http.DefaultTransport = upgradeRejectTransport{t}
	t.Cleanup(func() { http.DefaultTransport = transport })
	MaybeNotifyUpgrade()
}

type upgradeRejectTransport struct{ t *testing.T }

func (r upgradeRejectTransport) RoundTrip(*http.Request) (*http.Response, error) {
	r.t.Error("default update check unexpectedly contacted network")
	return nil, errors.New("network disabled")
}

func TestResolveWindowsInstallerKind(t *testing.T) {
	makeExists := func(files ...string) func(string) bool {
		set := map[string]bool{}
		for _, f := range files {
			set[filepath.Clean(f)] = true
		}
		return func(p string) bool { return set[filepath.Clean(p)] }
	}
	dir := filepath.Join("C:", "pvm-app")
	exe := filepath.Join(dir, "pvm-desktop.exe")
	cases := []struct {
		name      string
		exePath   string
		msiHome   string
		nsisUnins string
		exists    []string
		want      string
	}{
		{"sibling uninstall.exe overrides msi registry", exe, `C:\pvm`, "", []string{filepath.Join(dir, "uninstall.exe")}, "exe"},
		{"sibling user-path.ps1 detects msi", exe, "", `C:\old\uninstall.exe`, []string{filepath.Join(dir, "user-path.ps1")}, "msi"},
		{"msi registry fallback", exe, `C:\pvm`, "", nil, "msi"},
		{"nsis registry fallback", exe, "", `C:\pvm\uninstall.exe`, nil, "exe"},
		{"empty fallback is exe", "", "", "", nil, "exe"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := resolveWindowsInstallerKind(c.exePath, c.msiHome, c.nsisUnins, makeExists(c.exists...))
			if got != c.want {
				t.Fatalf("resolveWindowsInstallerKind() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestStripReleaseNotesHeader(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "strips English/Chinese switcher and blank lines",
			in:   "\r\nEnglish | [简体中文](https://example.com/v1.0.0.zh-CN.md)\r\n\r\n## Changes\r\n- Fix bug\r\n",
			want: "## Changes\n- Fix bug",
		},
		{
			name: "strips Chinese/English switcher",
			in:   "[English](v1.0.0.md) | 简体中文\n\n## 更新内容\n- 修复问题\n",
			want: "## 更新内容\n- 修复问题",
		},
		{
			name: "keeps normal markdown",
			in:   "## Highlights\n- Fast start\n",
			want: "## Highlights\n- Fast start",
		},
		{
			name: "header only becomes empty",
			in:   "English | [简体中文](v1.0.0.zh-CN.md)",
			want: "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := stripReleaseNotesHeader(c.in); got != c.want {
				t.Fatalf("stripReleaseNotesHeader() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestCheckDesktopReleaseAndEnsureNotes(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PVM_HOME", home)
	p, err := paths.Default()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}

	var apiCalls, zhTagCalls, zhMasterCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			apiCalls++
			_ = json.NewEncoder(w).Encode(ghRelease{
				TagName:     "v2.1.0",
				Body:        "English | [简体中文](https://example.com/v2.1.0.zh-CN.md)\n\n## English\n- Added update alerts",
				HTMLURL:     "https://example.com/releases/tag/v2.1.0",
				PublishedAt: "2026-12-28T00:00:00Z",
			})
		case "/releases/tags/v2.2.0":
			apiCalls++
			_ = json.NewEncoder(w).Encode(ghRelease{
				TagName:     "v2.2.0",
				Body:        "## v2.2.0\n- New feature",
				HTMLURL:     "https://example.com/releases/tag/v2.2.0",
				PublishedAt: "2026-12-29T00:00:00Z",
			})
		case "/v2.1.0/docs/release-notes/v2.1.0.zh-CN.md":
			zhTagCalls++
			http.NotFound(w, r)
		case "/master/docs/release-notes/v2.1.0.zh-CN.md":
			zhMasterCalls++
			_, _ = w.Write([]byte("[English](v2.1.0.md) | 简体中文\n\n## 中文\n- 新增更新提醒\n"))
		case "/v2.2.0/docs/release-notes/v2.2.0.zh-CN.md":
			zhTagCalls++
			_, _ = w.Write([]byte("## v2.2.0 中文\n- 新功能\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prevAPI := releaseAPIBase
	prevRaw := rawContentBase
	prevVer := buildinfo.Version
	t.Cleanup(func() {
		releaseAPIBase = prevAPI
		rawContentBase = prevRaw
		buildinfo.Version = prevVer
	})
	releaseAPIBase = srv.URL + "/releases"
	rawContentBase = srv.URL
	buildinfo.Version = "v2.0.0"

	ctx := context.Background()
	info, err := CheckDesktopRelease(ctx, p, false)
	if err != nil {
		t.Fatalf("CheckDesktopRelease failed: %v", err)
	}
	if info.Latest != "v2.1.0" || info.PublishedAt != "2026-12-28T00:00:00Z" {
		t.Fatalf("unexpected release info: %+v", info)
	}
	if !strings.Contains(info.NotesEN, "Added update alerts") || strings.Contains(info.NotesEN, "简体中文") {
		t.Fatalf("unexpected NotesEN: %q", info.NotesEN)
	}
	if !strings.Contains(info.NotesZH, "新增更新提醒") || strings.Contains(info.NotesZH, "English") {
		t.Fatalf("unexpected NotesZH: %q", info.NotesZH)
	}
	if zhTagCalls != 1 || zhMasterCalls != 1 {
		t.Fatalf("expected tag+master zh fetch, got tag=%d master=%d", zhTagCalls, zhMasterCalls)
	}

	// Second call within 24h must reuse cache without hitting the server.
	cached, err := CheckDesktopRelease(ctx, p, false)
	if err != nil {
		t.Fatalf("cached CheckDesktopRelease failed: %v", err)
	}
	if cached.Latest != "v2.1.0" || apiCalls != 1 {
		t.Fatalf("expected cache reuse (apiCalls=1), got latest=%q apiCalls=%d", cached.Latest, apiCalls)
	}

	// EnsureReleaseNotes for cached tag with notes must not fetch.
	notes, err := EnsureReleaseNotes(ctx, p, "v2.1.0")
	if err != nil {
		t.Fatalf("EnsureReleaseNotes cached failed: %v", err)
	}
	if apiCalls != 1 || notes.NotesZH == "" {
		t.Fatalf("expected cached notes, got apiCalls=%d notes=%+v", apiCalls, notes)
	}

	// EnsureReleaseNotes for a different tag fetches it.
	notes2, err := EnsureReleaseNotes(ctx, p, "v2.2.0")
	if err != nil {
		t.Fatalf("EnsureReleaseNotes v2.2.0 failed: %v", err)
	}
	if apiCalls != 2 || !strings.Contains(notes2.NotesZH, "新功能") {
		t.Fatalf("unexpected EnsureReleaseNotes v2.2.0: apiCalls=%d notes=%+v", apiCalls, notes2)
	}
}

func TestCheckDesktopReleaseWithTTL(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PVM_HOME", home)
	p, err := paths.Default()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}

	var apiCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/releases/latest" {
			apiCalls++
			_ = json.NewEncoder(w).Encode(ghRelease{
				TagName:     "v2.1.0",
				Body:        "## v2.1.0\n- notes",
				HTMLURL:     "https://example.com/releases/tag/v2.1.0",
				PublishedAt: "2026-12-28T00:00:00Z",
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	prevAPI := releaseAPIBase
	prevRaw := rawContentBase
	prevVer := buildinfo.Version
	t.Cleanup(func() {
		releaseAPIBase = prevAPI
		rawContentBase = prevRaw
		buildinfo.Version = prevVer
	})
	releaseAPIBase = srv.URL + "/releases"
	rawContentBase = srv.URL
	buildinfo.Version = "v2.0.0"

	// 10-minute-old cache entry is reused when ttl is 1h.
	saveReleaseInfoCache(p, ReleaseInfo{
		CheckedAt: time.Now().Add(-10 * time.Minute),
		Latest:    "v2.1.0",
		NotesEN:   "cached notes",
	})
	ctx := context.Background()
	info, err := CheckDesktopReleaseWithTTL(ctx, p, time.Hour, false)
	if err != nil {
		t.Fatalf("fresh CheckDesktopReleaseWithTTL failed: %v", err)
	}
	if apiCalls != 0 || info.NotesEN != "cached notes" {
		t.Fatalf("expected cache reuse, got apiCalls=%d info=%+v", apiCalls, info)
	}

	// 2-hour-old cache entry is refreshed when ttl is 1h.
	saveReleaseInfoCache(p, ReleaseInfo{
		CheckedAt: time.Now().Add(-2 * time.Hour),
		Latest:    "v2.1.0",
		NotesEN:   "stale notes",
	})
	info, err = CheckDesktopReleaseWithTTL(ctx, p, time.Hour, false)
	if err != nil {
		t.Fatalf("stale CheckDesktopReleaseWithTTL failed: %v", err)
	}
	if apiCalls != 1 || !strings.Contains(info.NotesEN, "notes") || info.NotesEN == "stale notes" {
		t.Fatalf("expected refresh, got apiCalls=%d info=%+v", apiCalls, info)
	}
}

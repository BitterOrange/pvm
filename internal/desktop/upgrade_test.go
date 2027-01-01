package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/buildinfo"
	"github.com/huangzheng2016/pvm/internal/cli"
	"github.com/huangzheng2016/pvm/internal/config"
	"github.com/huangzheng2016/pvm/internal/paths"
)

func newTestUpgradeApp(t *testing.T) (*App, *paths.Paths) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("PVM_HOME", home)
	p, err := paths.Default()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	app := New(p, Options{
		Emit: func(string, any) {},
	})
	app.backend = func() (string, error) { return "native", nil }
	app.daemon = &fakeDaemon{healthy: true, routes: map[string]string{}}
	app.sys = system{
		daemonAtLogin: func() (bool, error) { return false, nil },
		daemonTaskOld: func() bool { return false },
		appAtLogin:    func() (bool, error) { return false, nil },
	}
	app.hasAttestationCLI = func() bool { return true }
	return app, p
}

func writeTestReleaseCache(t *testing.T, p *paths.Paths, info cli.ReleaseInfo) {
	t.Helper()
	data, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.Run, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Run, "version-check.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopUpgradeAndSelectInstaller(t *testing.T) {
	prevVer := buildinfo.Version
	buildinfo.Version = "v1.0.0"
	t.Cleanup(func() { buildinfo.Version = prevVer })

	app, p := newTestUpgradeApp(t)
	writeTestReleaseCache(t, p, cli.ReleaseInfo{
		CheckedAt:   time.Now(),
		Latest:      "v1.5.0",
		PublishedAt: "2026-12-28T00:00:00Z",
		ReleaseURL:  "https://example.com/releases/tag/v1.5.0",
		NotesEN:     "English notes",
		NotesZH:     "中文说明",
	})

	info, err := app.DesktopUpgrade()
	if err != nil {
		t.Fatalf("DesktopUpgrade failed: %v", err)
	}
	if !info.Available || info.Latest != "v1.5.0" || info.Current != "v1.0.0" {
		t.Fatalf("unexpected info: %+v", info)
	}
	if info.NotesEN != "English notes" || info.NotesZH != "中文说明" {
		t.Fatalf("expected bilingual notes, got EN=%q ZH=%q", info.NotesEN, info.NotesZH)
	}
	if !info.CanVerifyDownload || info.DownloadURL == "" || !strings.Contains(info.DownloadURL, info.AssetName) {
		t.Fatalf("unexpected download metadata: %+v", info)
	}
	if info.DownloadedPath != "" {
		t.Fatalf("expected empty DownloadedPath before download, got %q", info.DownloadedPath)
	}

	if _, err := app.SelectDesktopInstaller("invalid-kind"); err == nil {
		t.Fatalf("expected error for invalid installer kind")
	}
	if runtime.GOOS == "windows" {
		if len(info.AvailableInstallers) != 1 || info.AvailableInstallers[0] != info.AutoInstallerKind {
			t.Fatalf("expected Windows AvailableInstallers=[%q], got %v", info.AutoInstallerKind, info.AvailableInstallers)
		}
		sel, err := app.SelectDesktopInstaller(info.AutoInstallerKind)
		if err != nil {
			t.Fatalf("SelectDesktopInstaller(%q) failed: %v", info.AutoInstallerKind, err)
		}
		if sel.InstallerKind != info.AutoInstallerKind {
			t.Fatalf("InstallerKind = %q, want %q", sel.InstallerKind, info.AutoInstallerKind)
		}
		otherKind := "msi"
		if info.AutoInstallerKind == "msi" {
			otherKind = "exe"
		}
		if _, err := app.SelectDesktopInstaller(otherKind); err == nil {
			t.Fatalf("expected error when switching Windows installer format from %q to %q", info.AutoInstallerKind, otherKind)
		}
		return
	}
	altKind := "dmg"
	if runtime.GOOS == "linux" {
		altKind = "tar.gz"
	}
	sel, err := app.SelectDesktopInstaller(altKind)
	if err != nil {
		t.Fatalf("SelectDesktopInstaller(%q) failed: %v", altKind, err)
	}
	if sel.InstallerKind != altKind {
		t.Fatalf("InstallerKind = %q, want %q", sel.InstallerKind, altKind)
	}
	if !strings.Contains(sel.DownloadURL, sel.AssetName) {
		t.Fatalf("DownloadURL %q missing asset %q", sel.DownloadURL, sel.AssetName)
	}
}

func TestReleaseNotesFetchesWhenMissing(t *testing.T) {
	prevVer := buildinfo.Version
	buildinfo.Version = "v1.0.0"
	t.Cleanup(func() { buildinfo.Version = prevVer })

	app, p := newTestUpgradeApp(t)
	writeTestReleaseCache(t, p, cli.ReleaseInfo{
		CheckedAt: time.Now(),
		Latest:    "v1.6.0",
	})

	var calls int
	app.fetchNotes = func(_ context.Context, tag string) (cli.ReleaseInfo, error) {
		calls++
		if tag != "v1.6.0" {
			t.Fatalf("unexpected tag %q", tag)
		}
		return cli.ReleaseInfo{
			Latest:      tag,
			PublishedAt: "2026-12-28T01:00:00Z",
			ReleaseURL:  "https://example.com/releases/tag/v1.6.0",
			NotesEN:     "Fetched EN",
			NotesZH:     "已获取中文",
		}, nil
	}

	info, err := app.ReleaseNotes()
	if err != nil {
		t.Fatalf("ReleaseNotes failed: %v", err)
	}
	if calls != 1 || info.NotesEN != "Fetched EN" || info.NotesZH != "已获取中文" {
		t.Fatalf("unexpected ReleaseNotes result: calls=%d info=%+v", calls, info)
	}
	if info.ReleaseURL == "" || info.PublishedAt == "" {
		t.Fatalf("expected metadata populated, got %+v", info)
	}

	// If cache already has notes, fetchNotes must not be called.
	writeTestReleaseCache(t, p, cli.ReleaseInfo{
		CheckedAt: time.Now(),
		Latest:    "v1.6.0",
		NotesEN:   "Cached EN",
	})
	info2, err := app.ReleaseNotes()
	if err != nil {
		t.Fatalf("cached ReleaseNotes failed: %v", err)
	}
	if calls != 1 || info2.NotesEN != "Cached EN" {
		t.Fatalf("expected cached notes without fetch: calls=%d info=%+v", calls, info2)
	}
}

func TestRevealDesktopUpgradeDoesNotQuit(t *testing.T) {
	prevVer := buildinfo.Version
	buildinfo.Version = "v1.0.0"
	t.Cleanup(func() { buildinfo.Version = prevVer })

	app, p := newTestUpgradeApp(t)
	var revealed string
	var quitCalled bool
	app.sys.revealFile = func(path string) error {
		revealed = path
		return nil
	}
	app.quit = func() {
		quitCalled = true
	}

	writeTestReleaseCache(t, p, cli.ReleaseInfo{
		CheckedAt: time.Now(),
		Latest:    "v1.7.0",
	})

	if err := app.RevealDesktopUpgrade(); err == nil {
		t.Fatalf("expected error when installer is not downloaded")
	}

	info, err := app.DesktopUpgrade()
	if err != nil {
		t.Fatal(err)
	}
	dlDir := filepath.Join(p.Home, "downloads", "v1.7.0")
	if err := os.MkdirAll(dlDir, 0o755); err != nil {
		t.Fatal(err)
	}
	payload := []byte("verified-installer")
	sum := sha256.Sum256(payload)
	assetPath := filepath.Join(dlDir, info.AssetName)
	if err := os.WriteFile(assetPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	sums := hex.EncodeToString(sum[:]) + "  " + info.AssetName + "\n"
	if err := os.WriteFile(filepath.Join(dlDir, "SHA256SUMS"), []byte(sums), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := app.RevealDesktopUpgrade(); err != nil {
		t.Fatalf("RevealDesktopUpgrade failed: %v", err)
	}
	if revealed != assetPath {
		t.Fatalf("revealed = %q, want %q", revealed, assetPath)
	}
	if quitCalled {
		t.Fatalf("RevealDesktopUpgrade must not call quit")
	}
}

func TestSetUpdateCheck(t *testing.T) {
	app, p := newTestUpgradeApp(t)
	checked := make(chan struct{}, 1)
	emitted := make(chan string, 1)
	app.checkRelease = func(_ context.Context, _ bool) (cli.ReleaseInfo, error) {
		select {
		case checked <- struct{}{}:
		default:
		}
		return cli.ReleaseInfo{Latest: "v2.0.0"}, nil
	}
	app.emit = func(event string, _ any) {
		select {
		case emitted <- event:
		default:
		}
	}

	if err := app.SetUpdateCheck(false); err != nil {
		t.Fatalf("SetUpdateCheck(false) failed: %v", err)
	}
	s, err := app.Settings()
	if err != nil {
		t.Fatalf("Settings failed: %v", err)
	}
	if s.UpdateCheck {
		t.Fatalf("expected Settings().UpdateCheck = false")
	}
	cfg, err := config.Load(p.ConfigFile())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DesktopUpdateCheckAllowed() {
		t.Fatalf("expected config desktop_update_check off")
	}

	if err := app.SetUpdateCheck(true); err != nil {
		t.Fatalf("SetUpdateCheck(true) failed: %v", err)
	}
	s, err = app.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if !s.UpdateCheck {
		t.Fatalf("expected Settings().UpdateCheck = true")
	}
	select {
	case <-checked:
	case <-time.After(2 * time.Second):
		t.Fatalf("expected background update check after enabling")
	}
	select {
	case ev := <-emitted:
		if ev != "state" {
			t.Fatalf("emitted event = %q, want state", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("expected state event after update check")
	}
}

func TestWatchUpdatesSkipsDevAndEnv(t *testing.T) {
	app, _ := newTestUpgradeApp(t)
	var calls atomic.Int32
	app.checkRelease = func(_ context.Context, _ bool) (cli.ReleaseInfo, error) {
		calls.Add(1)
		return cli.ReleaseInfo{}, nil
	}

	prevVer := buildinfo.Version
	t.Cleanup(func() { buildinfo.Version = prevVer })

	buildinfo.Version = "dev"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	WatchUpdates(ctx, app) // returns immediately for dev

	buildinfo.Version = "v1.0.0"
	t.Setenv("PVM_NO_UPDATE_CHECK", "1")
	WatchUpdates(ctx, app) // returns immediately when opted out

	if calls.Load() != 0 {
		t.Fatalf("expected no checks, got %d", calls.Load())
	}

	// Config off must prevent maybeCheckUpdates from calling checkRelease.
	t.Setenv("PVM_NO_UPDATE_CHECK", "")
	if err := app.SetUpdateCheck(false); err != nil {
		t.Fatal(err)
	}
	app.maybeCheckUpdates(ctx)
	if calls.Load() != 0 {
		t.Fatalf("expected no check when disabled in config, got %d", calls.Load())
	}
}

func TestSetUpdateVia(t *testing.T) {
	f := newFixture(t)
	if err := f.app.SetUpdateVia("nosuch"); err == nil {
		t.Fatal("expected error for unknown update route")
	}
	if err := f.app.SetUpdateVia("direct"); err != nil {
		t.Fatal(err)
	}
	s, err := f.app.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if s.UpdateVia != "direct" {
		t.Fatalf("Settings().UpdateVia = %q, want direct", s.UpdateVia)
	}
	if err := f.app.SetUpdateVia("default"); err != nil {
		t.Fatal(err)
	}
	if s, err := f.app.Settings(); err != nil || s.UpdateVia != "default" {
		t.Fatalf("Settings().UpdateVia = %q, err = %v", s.UpdateVia, err)
	}
	if err := f.app.SetUpdateVia(""); err != nil {
		t.Fatal(err)
	}
	if s, err := f.app.Settings(); err != nil || s.UpdateVia != "" {
		t.Fatalf("Settings().UpdateVia = %q, err = %v", s.UpdateVia, err)
	}
}

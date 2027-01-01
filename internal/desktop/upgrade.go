package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/buildinfo"
	"github.com/huangzheng2016/pvm/internal/cli"
	"github.com/huangzheng2016/pvm/internal/config"
)

// DesktopUpgradeInfo describes the local PVM Desktop self-update state and
// cached bilingual release notes.
type DesktopUpgradeInfo struct {
	Current             string   `json:"current"`
	Latest              string   `json:"latest"`
	Available           bool     `json:"available"`
	InstallerKind       string   `json:"installer_kind"`
	AutoInstallerKind   string   `json:"auto_installer_kind"`
	AvailableInstallers []string `json:"available_installers"`
	AssetName           string   `json:"asset_name"`
	DownloadURL         string   `json:"download_url"`
	ReleaseURL          string   `json:"release_url"`
	PublishedAt         string   `json:"published_at"`
	NotesEN             string   `json:"notes_en"`
	NotesZH             string   `json:"notes_zh"`
	DownloadedPath      string   `json:"downloaded_path"`
	Downloading         bool     `json:"downloading"`
	CanAutoApply        bool     `json:"can_auto_apply"`
	CanVerifyDownload   bool     `json:"can_verify_download"`
}

func desktopAssetForKind(kind string) string {
	switch kind {
	case "exe":
		return "pvm_windows_amd64_setup.exe"
	case "msi":
		return "pvm_windows_amd64_setup.msi"
	case "dmg":
		return "pvm_desktop_darwin_arm64.dmg"
	case "deb":
		return "pvm_desktop_linux_amd64.deb"
	default:
		return "pvm_desktop_linux_amd64.tar.gz"
	}
}

func verifyFileAgainstSums(filePath, sumsPath, assetName string) error {
	raw, err := os.ReadFile(sumsPath)
	if err != nil {
		return fmt.Errorf("read SHA256SUMS: %w", err)
	}
	want := ""
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.TrimPrefix(fields[1], "*") == assetName {
			want = strings.ToLower(fields[0])
			break
		}
	}
	if want == "" {
		return fmt.Errorf("%s not listed in SHA256SUMS", assetName)
	}
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != want {
		return fmt.Errorf("SHA256 mismatch for %s", assetName)
	}
	return nil
}

// WatchUpdates checks for newer PVM Desktop releases shortly after startup and
// periodically thereafter when allowed by config and environment.
func WatchUpdates(ctx context.Context, a *App) {
	if a == nil || buildinfo.Version == "dev" || os.Getenv("PVM_NO_UPDATE_CHECK") == "1" {
		return
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
	}
	a.maybeCheckUpdates(ctx)

	ticker := time.NewTicker(6 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.maybeCheckUpdates(ctx)
		}
	}
}

func (a *App) maybeCheckUpdates(ctx context.Context) {
	if a.native() != nil {
		return
	}
	cfg, err := config.Load(a.p.ConfigFile())
	if err != nil || !cfg.DesktopUpdateCheckAllowed() {
		return
	}
	if a.checkRelease == nil {
		return
	}
	info, err := a.checkRelease(ctx, false)
	if err == nil && info.Latest != "" && a.emit != nil {
		a.emit("state", nil)
	}
	a.maybeAutoDownloadUpdate(ctx)
}

func (a *App) triggerBackgroundUpdateCheck() {
	a.runningMu.Lock()
	ctx := a.watchCtx
	a.runningMu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	go a.maybeCheckUpdates(ctx)
}

func (a *App) triggerBackgroundAutoDownload() {
	a.runningMu.Lock()
	ctx := a.watchCtx
	a.runningMu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	go a.maybeAutoDownloadUpdate(ctx)
}

func (a *App) maybeAutoDownloadUpdate(ctx context.Context) {
	if a.native() != nil {
		return
	}
	if a.updateDownloadAllowed == nil || !a.updateDownloadAllowed(a.p.ConfigFile()) {
		return
	}
	if !a.canVerifyDownload() || a.silentDownload == nil {
		return
	}
	info, err := a.DesktopUpgrade()
	if err != nil || info.Latest == "" || !desktopReleaseTagRe.MatchString(info.Latest) {
		return
	}
	if info.DownloadedPath != "" {
		if a.emit != nil {
			a.emit("state", nil)
		}
		return
	}
	a.upgradeMu.Lock()
	if a.autoDownloading {
		a.upgradeMu.Unlock()
		return
	}
	a.autoDownloading = true
	a.upgradeMu.Unlock()
	if a.emit != nil {
		a.emit("state", nil)
	}

	_ = a.silentDownload(ctx, info.Latest, info.InstallerKind)

	a.upgradeMu.Lock()
	a.autoDownloading = false
	a.upgradeMu.Unlock()
	if a.emit != nil {
		a.emit("state", nil)
	}

	readyInfo, err := a.DesktopUpgrade()
	if err != nil || readyInfo.DownloadedPath == "" {
		return
	}
	a.upgradeMu.Lock()
	alreadyNotified := a.notifiedReadyTag == readyInfo.Latest
	if !alreadyNotified {
		a.notifiedReadyTag = readyInfo.Latest
	}
	a.upgradeMu.Unlock()
	if alreadyNotified {
		return
	}
	if a.emit != nil {
		a.emit("upgrade-ready", readyInfo)
	}
	if a.notifyUpdateReady != nil {
		title := "PVM Desktop " + readyInfo.Latest + " ready to install"
		body := "Verified update downloaded. Open PVM Desktop to install."
		a.notifyUpdateReady(readyInfo.Latest, title, body)
	}
}

func (a *App) canVerifyDownload() bool {
	if a.hasAttestationCLI == nil {
		return cli.HasAttestationCLI()
	}
	return a.hasAttestationCLI()
}

// DesktopUpgrade reports the cached upgrade status, bilingual release notes,
// installer selection, and verified local installer path if downloaded.
func (a *App) DesktopUpgrade() (DesktopUpgradeInfo, error) {
	if err := a.native(); err != nil {
		return DesktopUpgradeInfo{}, err
	}
	autoKind := detectInstallerKind()
	availableInstallers := cli.AvailableDesktopInstallers()
	a.upgradeMu.Lock()
	selected := a.installerKind
	downloading := a.autoDownloading
	a.upgradeMu.Unlock()
	kind := autoKind
	if runtime.GOOS != "windows" && selected != "" && slices.Contains(availableInstallers, selected) {
		kind = selected
	}
	asset := desktopAssetForKind(kind)
	cache, _ := cli.CachedReleaseInfo(a.p)
	latest := cli.CachedUpgrade(a.p)
	info := DesktopUpgradeInfo{
		Current:             buildinfo.Version,
		Latest:              latest,
		Available:           latest != "",
		InstallerKind:       kind,
		AutoInstallerKind:   autoKind,
		AvailableInstallers: availableInstallers,
		AssetName:           asset,
		Downloading:         downloading,
		CanAutoApply:        runtime.GOOS == "windows" && (kind == "exe" || kind == "msi"),
		CanVerifyDownload:   a.canVerifyDownload(),
	}
	if latest != "" {
		info.DownloadURL = cli.DesktopReleaseDownloadURL(latest, asset)
		if cache.Latest == latest {
			info.PublishedAt = cache.PublishedAt
			info.ReleaseURL = cache.ReleaseURL
			info.NotesEN = cache.NotesEN
			info.NotesZH = cache.NotesZH
		}
		dir := filepath.Join(a.p.Home, "downloads", latest)
		candidate := filepath.Join(dir, asset)
		sums := filepath.Join(dir, "SHA256SUMS")
		if verifyFileAgainstSums(candidate, sums, asset) == nil {
			info.DownloadedPath = candidate
		}
	}
	return info, nil
}

// SelectDesktopInstaller overrides the installer format chosen for download
// among the formats supported on this platform and returns the refreshed info.
func (a *App) SelectDesktopInstaller(kind string) (DesktopUpgradeInfo, error) {
	if err := a.native(); err != nil {
		return DesktopUpgradeInfo{}, err
	}
	if runtime.GOOS == "windows" {
		autoKind := detectInstallerKind()
		if kind != autoKind {
			return DesktopUpgradeInfo{}, fmt.Errorf("Windows automatic updates are locked to the current %s installer format; to switch formats, download the other installer manually in a browser and uninstall the current version first", strings.ToUpper(autoKind))
		}
	}
	available := cli.AvailableDesktopInstallers()
	if !slices.Contains(available, kind) {
		return DesktopUpgradeInfo{}, fmt.Errorf("invalid installer kind %q (want one of %s)", kind, strings.Join(available, ", "))
	}
	a.upgradeMu.Lock()
	a.installerKind = kind
	a.upgradeMu.Unlock()
	return a.DesktopUpgrade()
}

// ReleaseNotes ensures bilingual release notes for the latest available
// update are populated (fetching them on demand when not yet cached).
func (a *App) ReleaseNotes() (DesktopUpgradeInfo, error) {
	if err := a.native(); err != nil {
		return DesktopUpgradeInfo{}, err
	}
	info, err := a.DesktopUpgrade()
	if err != nil || info.Latest == "" {
		return info, err
	}
	if info.NotesEN == "" && info.NotesZH == "" && a.fetchNotes != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		rel, ferr := a.fetchNotes(ctx, info.Latest)
		if ferr != nil {
			return info, ferr
		}
		info.NotesEN = rel.NotesEN
		info.NotesZH = rel.NotesZH
		if info.PublishedAt == "" {
			info.PublishedAt = rel.PublishedAt
		}
		if info.ReleaseURL == "" {
			info.ReleaseURL = rel.ReleaseURL
		}
	}
	return info, nil
}

// UpgradeCLI runs `pvm upgrade -y` to upgrade the CLI/daemon binary.
func (a *App) UpgradeCLI() (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	return a.runTask("Upgrade pvm CLI", one("upgrade", "-y")), nil
}

var desktopReleaseTagRe = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?$`)

// DownloadDesktopUpgrade downloads and verifies the selected PVM Desktop
// installer into ~/.pvm/downloads/<tag>/.
func (a *App) DownloadDesktopUpgrade() (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	info, err := a.DesktopUpgrade()
	if err != nil {
		return Task{}, err
	}
	if info.Latest == "" {
		return Task{}, errors.New("no newer PVM Desktop release is known; check for updates first")
	}
	if !desktopReleaseTagRe.MatchString(info.Latest) {
		return Task{}, fmt.Errorf("invalid release tag %q", info.Latest)
	}
	return a.runTask("Download PVM Desktop update", oneCancellable("upgrade", "download", "--desktop", "--to", info.Latest, "--installer", info.InstallerKind)), nil
}

// ApplyDesktopUpgrade verifies the downloaded installer against SHA256SUMS and
// launches it (Windows/macOS) or reveals it in the file manager (Linux).
func (a *App) ApplyDesktopUpgrade() error {
	if err := a.native(); err != nil {
		return err
	}
	info, err := a.DesktopUpgrade()
	if err != nil {
		return err
	}
	if info.DownloadedPath == "" {
		return errors.New("no verified Desktop update is downloaded yet; download it first")
	}
	if a.sys.launchInstaller == nil {
		return errors.New("launching the installer is not supported on this platform")
	}
	if err := a.sys.launchInstaller(info.InstallerKind, info.DownloadedPath); err != nil {
		return err
	}
	if info.CanAutoApply && a.quit != nil && len(RunningTasks(a)) == 0 {
		a.quit()
	}
	return nil
}

// RevealDesktopUpgrade reveals the verified downloaded installer in the host
// file manager without quitting PVM Desktop.
func (a *App) RevealDesktopUpgrade() error {
	if err := a.native(); err != nil {
		return err
	}
	info, err := a.DesktopUpgrade()
	if err != nil {
		return err
	}
	if info.DownloadedPath == "" {
		return errors.New("no verified Desktop update is downloaded yet; download it first")
	}
	if a.sys.revealFile == nil {
		return errors.New("revealing the installer is not supported on this platform")
	}
	return a.sys.revealFile(info.DownloadedPath)
}

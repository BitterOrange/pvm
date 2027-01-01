package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	pvmBuildinfo "github.com/huangzheng2016/pvm/internal/buildinfo"
	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/paths"
)

var releaseDownloadBase = "https://github.com/" + upgradeRepo + "/releases/download"

// DetectDesktopInstaller detects the installer kind that matches the current
// PVM Desktop installation on this host.
func DetectDesktopInstaller() string {
	return detectDesktopInstaller()
}

// AvailableDesktopInstallers lists the installer formats offered for this OS.
func AvailableDesktopInstallers() []string {
	switch runtime.GOOS {
	case "windows":
		return []string{detectDesktopInstaller()}
	case "darwin":
		return []string{"dmg"}
	default:
		return []string{"deb", "tar.gz"}
	}
}

// DesktopReleaseDownloadURL returns the GitHub release download URL for asset
// at tag.
func DesktopReleaseDownloadURL(tag, asset string) string {
	return fmt.Sprintf("%s/%s/%s", releaseDownloadBase, tag, asset)
}

func desktopReleaseAsset(kind string) (string, error) {
	switch kind {
	case "exe":
		return "pvm_windows_amd64_setup.exe", nil
	case "msi":
		return "pvm_windows_amd64_setup.msi", nil
	case "dmg":
		return "pvm_desktop_darwin_arm64.dmg", nil
	case "deb":
		return "pvm_desktop_linux_amd64.deb", nil
	case "tar.gz":
		return "pvm_desktop_linux_amd64.tar.gz", nil
	default:
		return "", fmt.Errorf("invalid --installer %q (want exe, msi, dmg, deb or tar.gz)", kind)
	}
}

func lockUpgradeDownload(ctx context.Context, p *paths.Paths) (*fsutil.Lock, error) {
	if p == nil {
		return nil, fmt.Errorf("paths not initialized")
	}
	if err := os.MkdirAll(p.Run, 0o700); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(p.Run, "upgrade-download.lock")
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	for {
		lock, err := fsutil.TryLock(lockPath)
		if err == nil {
			return lock, nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("lock upgrade download: %w", err)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func verifiedStagedAsset(dst, sumsDst, asset string) bool {
	if info, err := os.Stat(dst); err != nil || info.IsDir() {
		return false
	}
	if info, err := os.Stat(sumsDst); err != nil || info.IsDir() {
		return false
	}
	return verifyArchiveSum(dst, sumsDst, asset) == nil
}

func pruneOldDownloadDirs(downloadsRoot, keepTag string) {
	if downloadsRoot == "" || !releaseTagPattern.MatchString(keepTag) {
		return
	}
	entries, err := os.ReadDir(downloadsRoot)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, "v") || name == keepTag {
			continue
		}
		if versionNewer(keepTag, name) {
			_ = os.RemoveAll(filepath.Join(downloadsRoot, name))
		}
	}
}

func cmdUpgradeDownload(args []string) int {
	fs := newFlagSet("upgrade download", "[--desktop] [--to <tag>] [--installer exe|msi|dmg|deb|tar.gz] [--out <path>] [--via <exit|group|rule-group|default|direct>] [-q|--quiet] [-y] [--json]")
	desktopMode := fs.Bool("desktop", false, "download the verified PVM Desktop installer for this platform")
	to := fs.String("to", "", "download a specific tag")
	via := fs.String("via", "", "route update check, download and attestation via an exit, exit group, rule group, default, or direct (strict, no direct fallback)")
	installer := fs.String("installer", "", "with --desktop: exe | msi | dmg | deb | tar.gz (default: auto-detect)")
	outPath := fs.String("out", "", "save the verified artifact to this path")
	quiet := fs.Bool("q", false, "suppress non-error output")
	quietLong := fs.Bool("quiet", false, "suppress non-error output")
	_ = fs.Bool("y", false, "accepted as no-op for download")
	_ = fs.Bool("yes", false, "accepted as no-op for download")
	if err := fs.Parse(args); err != nil {
		if jsonOutput {
			return failErr(err)
		}
		return 2
	}
	if fs.NArg() != 0 {
		return fatalf("incompatible upgrade download arguments")
	}
	isQuiet := *quiet || *quietLong
	if *desktopMode {
		return cmdUpgradeDesktop(false, *to, *via, *installer, *outPath, true, isQuiet)
	}
	if *installer != "" {
		return fatalf("--installer requires --desktop")
	}
	return cmdUpgradeDownloadCLI(*to, *via, *outPath, isQuiet)
}

func cmdUpgradeDownloadCLI(to, via, outPath string, quiet bool) int {
	asset, err := upgradeAsset()
	if err != nil {
		return fatalf("%v", err)
	}
	arcName := asset + ".tar.gz"
	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	cur := pvmBuildinfo.Version
	tag := to
	var (
		netCfg *upgradeNetwork
		rel    ReleaseInfo
	)
	closeNet := func() {
		if netCfg != nil {
			netCfg.Close()
		}
	}
	defer closeNet()

	if tag == "" {
		netCfg, err = upgradeNet(context.Background(), p, via, 30*time.Second)
		if err != nil {
			return fatalf("%v", err)
		}
		rel, err = fetchReleaseByURL(context.Background(), netCfg.Client, releaseAPIBase+"/latest")
		if err != nil {
			return fatalf("query latest release: %v", err)
		}
		tag = rel.Latest
		saveReleaseInfoCache(p, rel)
	}
	if !releaseTagPattern.MatchString(tag) {
		return fatalf("invalid release tag")
	}
	if tagBelow(tag, [3]int{1, 4, 0}) {
		return fatalf("pvm v1.4+ cannot install %s with --to; use pvm upgrade --rollback -y, or that version's installer", tag)
	}

	lock, err := lockUpgradeDownload(context.Background(), p)
	if err != nil {
		return fatalf("%v", err)
	}
	defer lock.Unlock()

	downloadsRoot := filepath.Join(p.Home, "downloads")
	dlDir := filepath.Join(downloadsRoot, tag)
	dst := outPath
	if dst == "" {
		dst = filepath.Join(dlDir, arcName)
	}
	sumsDst := filepath.Join(filepath.Dir(dst), "SHA256SUMS")
	if verifiedStagedAsset(dst, sumsDst, arcName) {
		if outPath == "" {
			pruneOldDownloadDirs(downloadsRoot, tag)
		}
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{
				"status": "completed",
				"data": map[string]any{
					"current":         cur,
					"latest":          tag,
					"asset_name":      arcName,
					"downloaded_path": dst,
					"cached":          true,
				},
			}))
		}
		if !quiet {
			fmt.Printf("already verified %s\n", dst)
		}
		return 0
	}

	if _, err := lookPathGH(); err != nil {
		return fatalf("GitHub CLI (gh) with attestation support is required to verify release downloads (no GitHub login is needed); install it first")
	}
	if netCfg == nil {
		netCfg, err = upgradeNet(context.Background(), p, via, 30*time.Second)
		if err != nil {
			return fatalf("%v", err)
		}
	}

	url := DesktopReleaseDownloadURL(tag, arcName)
	if !jsonOutput && !quiet {
		fmt.Printf("downloading %s...\n", url)
	}
	tmp, err := os.MkdirTemp("", "pvm-upgrade-download-*")
	if err != nil {
		return fatalf("%v", err)
	}
	defer os.RemoveAll(tmp)
	staged := filepath.Join(tmp, arcName)
	if err := downloadFile(netCfg.Client, url, staged); err != nil {
		return fatalf("download: %v", err)
	}
	sumsURL := DesktopReleaseDownloadURL(tag, "SHA256SUMS")
	sums := filepath.Join(tmp, "SHA256SUMS")
	if err := downloadFile(netCfg.Client, sumsURL, sums); err != nil {
		return fatalf("download sums: %v", err)
	}
	if err := verifyReleaseAttestationWithClient(sums, tag, netCfg.Client, netCfg.Dial); err != nil {
		return fatalf("release provenance: %v", err)
	}
	if err := verifyReleaseAttestationWithClient(staged, tag, netCfg.Client, netCfg.Dial); err != nil {
		return fatalf("release provenance: %v", err)
	}
	if err := verifyArchiveSum(staged, sums, arcName); err != nil {
		return fatalf("checksum: %v", err)
	}

	binName := "pvm"
	if runtime.GOOS == "windows" {
		binName = "pvm.exe"
	}
	bin := filepath.Join(tmp, binName)
	if err := untarSingle(staged, binName, bin); err != nil {
		return fatalf("extract: %v", err)
	}
	if err := os.Chmod(bin, 0o755); err != nil {
		return fatalf("%v", err)
	}
	if err := validateUpgradeBinary(bin, tag); err != nil {
		return fatalf("validate release: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fatalf("%v", err)
	}
	if err := copyFileAtomic(staged, dst); err != nil {
		return fatalf("save archive: %v", err)
	}
	_ = copyFileAtomic(sums, sumsDst)
	if outPath == "" {
		pruneOldDownloadDirs(downloadsRoot, tag)
	}

	if jsonOutput {
		return failErr(writeJSONOut(map[string]any{
			"status": "completed",
			"data": map[string]any{
				"current":         cur,
				"latest":          tag,
				"asset_name":      arcName,
				"downloaded_path": dst,
				"cached":          false,
			},
		}))
	}
	if !quiet {
		fmt.Printf("verified and saved %s\n", dst)
	}
	return 0
}

func cmdUpgradeDesktop(check bool, to, via, installer, outPath string, yes, quiet bool) int {
	kind := installer
	if kind == "" {
		kind = detectDesktopInstaller()
	}
	asset, err := desktopReleaseAsset(kind)
	if err != nil {
		return fatalf("%v", err)
	}
	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	var netCfg *upgradeNetwork
	closeNet := func() {
		if netCfg != nil {
			netCfg.Close()
		}
	}
	defer closeNet()

	tag := to
	var rel ReleaseInfo
	if tag == "" {
		netCfg, err = upgradeNet(context.Background(), p, via, 30*time.Second)
		if err != nil {
			return fatalf("%v", err)
		}
		rel, err = fetchReleaseByURL(context.Background(), netCfg.Client, releaseAPIBase+"/latest")
		if err != nil {
			return fatalf("query latest release: %v", err)
		}
		tag = rel.Latest
	}
	if !releaseTagPattern.MatchString(tag) {
		return fatalf("invalid release tag")
	}
	cur := pvmBuildinfo.Version
	available := cur != tag
	if to == "" {
		available = cur != "dev" && versionNewer(tag, cur)
	}
	canAutoApply := runtime.GOOS == "windows" && (kind == "exe" || kind == "msi")

	if to == "" {
		saveReleaseInfoCache(p, rel)
	}
	downloadsRoot := filepath.Join(p.Home, "downloads")
	dlDir := filepath.Join(downloadsRoot, tag)
	dst := outPath
	if dst == "" {
		dst = filepath.Join(dlDir, asset)
	}
	sumsDst := filepath.Join(filepath.Dir(dst), "SHA256SUMS")
	downloaded := ""
	if _, err := os.Stat(dst); err == nil {
		downloaded = dst
	}

	if check {
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{
				"status": "completed",
				"data": map[string]any{
					"current":         cur,
					"latest":          tag,
					"available":       available,
					"installer_kind":  kind,
					"asset_name":      asset,
					"downloaded_path": downloaded,
					"can_auto_apply":  canAutoApply,
				},
			}))
		}
		if !quiet {
			fmt.Printf("current: %s, latest: %s (%s: %s)\n", cur, tag, kind, asset)
			if !available {
				fmt.Printf("already up to date with pvm (%s); if PVM Desktop is older, run: pvm upgrade --desktop --to %s\n", cur, tag)
			} else if downloaded != "" {
				fmt.Printf("already downloaded: %s\n", downloaded)
			}
		}
		return 0
	}

	if !available && to == "" {
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{
				"status": "completed",
				"data":   map[string]any{"current": cur, "latest": tag, "available": false, "downloaded_path": downloaded},
			}))
		}
		if !quiet {
			fmt.Printf("current pvm: %s, target: %s\nalready up to date with pvm; if PVM Desktop is older, run: pvm upgrade --desktop --to %s\n", cur, tag, tag)
		}
		return 0
	}

	lock, err := lockUpgradeDownload(context.Background(), p)
	if err != nil {
		return fatalf("%v", err)
	}
	defer lock.Unlock()

	if verifiedStagedAsset(dst, sumsDst, asset) {
		if outPath == "" {
			pruneOldDownloadDirs(downloadsRoot, tag)
		}
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{
				"status": "completed",
				"data": map[string]any{
					"current":         cur,
					"latest":          tag,
					"installer_kind":  kind,
					"asset_name":      asset,
					"downloaded_path": dst,
					"can_auto_apply":  canAutoApply,
					"cached":          true,
				},
			}))
		}
		if !quiet {
			fmt.Printf("already verified %s\n", dst)
		}
		return 0
	}

	if !yes && !jsonOutput && !confirmAction(os.Stdin, os.Stdout, fmt.Sprintf("download verified PVM Desktop %s (%s) to %s?", tag, asset, dst)) {
		return fatalf("aborted")
	}

	if _, err := lookPathGH(); err != nil {
		return fatalf("GitHub CLI (gh) with attestation support is required to verify release downloads (no GitHub login is needed); install it first")
	}
	if netCfg == nil {
		netCfg, err = upgradeNet(context.Background(), p, via, 30*time.Second)
		if err != nil {
			return fatalf("%v", err)
		}
	}

	url := DesktopReleaseDownloadURL(tag, asset)
	if !jsonOutput && !quiet {
		fmt.Printf("downloading %s...\n", url)
	}
	tmp, err := os.MkdirTemp("", "pvm-desktop-upgrade-*")
	if err != nil {
		return fatalf("%v", err)
	}
	defer os.RemoveAll(tmp)
	staged := filepath.Join(tmp, asset)
	if err := downloadFile(netCfg.Client, url, staged); err != nil {
		return fatalf("download: %v", err)
	}
	sumsURL := DesktopReleaseDownloadURL(tag, "SHA256SUMS")
	sums := filepath.Join(tmp, "SHA256SUMS")
	if err := downloadFile(netCfg.Client, sumsURL, sums); err != nil {
		return fatalf("download sums: %v", err)
	}
	if err := verifyReleaseAttestationWithClient(sums, tag, netCfg.Client, netCfg.Dial); err != nil {
		return fatalf("release provenance: %v", err)
	}
	if err := verifyReleaseAttestationWithClient(staged, tag, netCfg.Client, netCfg.Dial); err != nil {
		return fatalf("release provenance: %v", err)
	}
	if err := verifyArchiveSum(staged, sums, asset); err != nil {
		return fatalf("checksum: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fatalf("%v", err)
	}
	if err := copyFileAtomic(staged, dst); err != nil {
		return fatalf("save installer: %v", err)
	}
	_ = copyFileAtomic(sums, sumsDst)
	if outPath == "" {
		pruneOldDownloadDirs(downloadsRoot, tag)
	}

	if jsonOutput {
		return failErr(writeJSONOut(map[string]any{
			"status": "completed",
			"data": map[string]any{
				"current":         cur,
				"latest":          tag,
				"installer_kind":  kind,
				"asset_name":      asset,
				"downloaded_path": dst,
				"can_auto_apply":  canAutoApply,
				"cached":          false,
			},
		}))
	}
	if !quiet {
		fmt.Printf("verified and saved %s\n", dst)
	}
	return 0
}

func copyFileAtomic(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmpFile, err := os.CreateTemp(filepath.Dir(dst), ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := io.Copy(tmpFile, in); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// resolveWindowsInstallerKind infers "exe" (NSIS) or "msi" from the running
// executable's sibling files first, then registry hints.
func resolveWindowsInstallerKind(exePath, msiPvmHome, nsisUninstall string, fileExists func(string) bool) string {
	if exePath != "" && fileExists != nil {
		dir := filepath.Dir(exePath)
		if fileExists(filepath.Join(dir, "uninstall.exe")) {
			return "exe"
		}
		if fileExists(filepath.Join(dir, "user-path.ps1")) {
			return "msi"
		}
	}
	if strings.TrimSpace(msiPvmHome) != "" {
		return "msi"
	}
	if strings.TrimSpace(nsisUninstall) != "" {
		return "exe"
	}
	return "exe"
}

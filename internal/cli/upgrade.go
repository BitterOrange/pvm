package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	pvmBuildinfo "github.com/huangzheng2016/pvm/internal/buildinfo"
	"github.com/huangzheng2016/pvm/internal/config"
	"github.com/huangzheng2016/pvm/internal/daemon"
	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/hostegress"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/shellenv"
	"github.com/huangzheng2016/pvm/internal/vm"
)

const upgradeRepo = "BitterOrange/pvm"

type ghRelease struct {
	TagName     string `json:"tag_name"`
	Body        string `json:"body"`
	HTMLURL     string `json:"html_url"`
	PublishedAt string `json:"published_at"`
}

type fallbackRoundTripper struct {
	primary  http.RoundTripper
	fallback http.RoundTripper
}

func (rt *fallbackRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	canRetry := req.Body == nil || req.Method == http.MethodGet || req.Method == http.MethodHead
	var reqCopy *http.Request
	if canRetry {
		reqCopy = req.Clone(req.Context())
	}
	resp, err := rt.primary.RoundTrip(req)
	if err == nil || !canRetry {
		return resp, err
	}
	return rt.fallback.RoundTrip(reqCopy)
}

type upgradeNetwork struct {
	Client *http.Client
	Dial   hostegress.DialFunc // nil unless strict non-direct
	Strict bool
	Target string
	Close  func()
}

// upgradeNet configures the HTTP client and optional CONNECT-proxy dialer for
// update checks, downloads, and attestation verification.
// When both via and config.update_via are empty, legacy behavior is kept:
// try the default exit and fall back to direct/env-proxy on error.
// When an explicit route is set, routing is fail-closed with no fallback.
func upgradeNet(ctx context.Context, p *paths.Paths, via string, headerTimeout time.Duration) (*upgradeNetwork, error) {
	effective := strings.TrimSpace(via)
	if effective == "" && p != nil {
		cfg, err := config.Load(p.ConfigFile())
		if err != nil {
			return nil, fmt.Errorf("load config for update route: %w", err)
		}
		effective = strings.TrimSpace(cfg.UpdateVia)
	}
	directTransport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		ResponseHeaderTimeout: headerTimeout,
	}
	if effective == "" {
		if p != nil {
			if router, err := hostegress.Open(ctx, p, ""); err == nil {
				if !router.IsDirect() && router.Kind() != "noexit" {
					primary := router.HTTPClient(headerTimeout).Transport
					return &upgradeNetwork{
						Client: &http.Client{Transport: &fallbackRoundTripper{primary: primary, fallback: directTransport}},
						Strict: false,
						Target: router.Target(),
						Close:  router.Close,
					}, nil
				}
				router.Close()
			}
		}
		return &upgradeNetwork{
			Client: &http.Client{Transport: directTransport},
			Strict: false,
			Close:  func() {},
		}, nil
	}
	router, err := hostegress.Open(ctx, p, effective)
	if err != nil {
		return nil, fmt.Errorf("update route %q: %w", effective, err)
	}
	if router.IsDirect() {
		router.Close()
		return &upgradeNetwork{
			Client: &http.Client{Transport: directTransport},
			Strict: true,
			Target: "direct",
			Close:  func() {},
		}, nil
	}
	if router.Kind() == "noexit" {
		router.Close()
		return nil, fmt.Errorf("update_via noexit disables update downloads")
	}
	return &upgradeNetwork{
		Client: router.HTTPClient(headerTimeout),
		Dial:   router.DialContext,
		Strict: true,
		Target: router.Target(),
		Close:  router.Close,
	}, nil
}

func lookPathGH() (string, error) {
	if p, err := exec.LookPath("gh"); err == nil {
		return p, nil
	}
	return shellenv.LookPath("gh")
}

// HasAttestationCLI reports whether the GitHub CLI (gh) needed to verify
// release download attestations is available on PATH or the login shell PATH.
func HasAttestationCLI() bool {
	_, err := lookPathGH()
	return err == nil
}

func upgradeAsset() (string, error) {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "darwin/arm64":
		return "pvm_darwin_arm64", nil
	case "linux/amd64":
		return "pvm_linux_amd64", nil
	case "windows/amd64":
		return "pvm_windows_amd64", nil
	default:
		return "", fmt.Errorf("unsupported host %s/%s (upgrade manually from releases)", runtime.GOOS, runtime.GOARCH)
	}
}

func latestReleaseTag(client *http.Client) (string, error) {
	resp, err := client.Get("https://api.github.com/repos/" + upgradeRepo + "/releases/latest")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("github api: %s", resp.Status)
	}
	var rel ghRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return "", err
	}
	if !releaseTagPattern.MatchString(rel.TagName) {
		return "", fmt.Errorf("invalid tag_name in latest release")
	}
	return rel.TagName, nil
}

func CmdUpgrade(args []string) int {
	args = scanJSONFlag(args)
	if len(args) > 0 && args[0] == "download" {
		return cmdUpgradeDownload(args[1:])
	}
	fs := newFlagSet("upgrade", "[download] [--check] [--to <tag>] [--via <exit|group|rule-group|default|direct>] [--rollback] [--no-restart] [--no-backup] [--desktop [--installer exe|msi|dmg|deb|tar.gz] [--out <path>]] [-q|--quiet] [-y] [--json]")
	rollback := fs.Bool("rollback", false, "restore the saved binary and previously running VMs")
	check := fs.Bool("check", false, "only report current vs latest version")
	to := fs.String("to", "", "upgrade to a specific tag")
	via := fs.String("via", "", "route update check, download and attestation via an exit, exit group, rule group, default, or direct (strict, no direct fallback)")
	noRestart := fs.Bool("no-restart", false, "replace the binary without restarting the daemon")
	noBackup := fs.Bool("no-backup", false, "keep no copy of the current binary to roll back to")
	desktopMode := fs.Bool("desktop", false, "check or download the verified PVM Desktop installer for this platform")
	installer := fs.String("installer", "", "with --desktop: exe | msi | dmg | deb | tar.gz (default: auto-detect)")
	outPath := fs.String("out", "", "with --desktop: save the verified installer to this path")
	quiet := fs.Bool("q", false, "suppress non-error output")
	quietLong := fs.Bool("quiet", false, "suppress non-error output")
	yes := fs.Bool("y", false, "skip confirmation")
	if err := fs.Parse(args); err != nil {
		if jsonOutput {
			return failErr(err)
		}
		return 2
	}
	isQuiet := *quiet || *quietLong
	if *desktopMode {
		if fs.NArg() != 0 || *rollback || *noRestart || *noBackup {
			return fatalf("incompatible upgrade arguments")
		}
		return cmdUpgradeDesktop(*check, *to, *via, *installer, *outPath, *yes, isQuiet)
	}
	if *installer != "" || *outPath != "" {
		return fatalf("--installer and --out require --desktop")
	}
	if fs.NArg() != 0 || (*rollback && (*check || *to != "" || *noBackup)) || (*check && (*noRestart || *noBackup)) {
		return fatalf("incompatible upgrade arguments")
	}
	exe, err := os.Executable()
	if err != nil {
		return fatalf("%v", err)
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return fatalf("%v", err)
	}
	if !*check {
		lock, err := fsutil.TryLock(exe + ".upgrade.lock")
		if err != nil {
			return fatalf("lock upgrade: %v", err)
		}
		defer lock.Unlock()
	}
	if *rollback {
		return rollbackUpgrade(exe, *noRestart, *yes)
	}
	asset, err := upgradeAsset()
	if err != nil {
		return fatalf("%v", err)
	}
	// No total timeout: a slow link must still finish; a stalled server
	// fails on the header timeout.
	p, _ := paths.Default()
	netCfg, err := upgradeNet(context.Background(), p, *via, 30*time.Second)
	if err != nil {
		return fatalf("%v", err)
	}
	defer netCfg.Close()
	client := netCfg.Client
	tag := *to
	if tag == "" {
		rel, rerr := fetchReleaseByURL(context.Background(), client, releaseAPIBase+"/latest")
		if rerr != nil {
			return fatalf("query latest release: %v", rerr)
		}
		tag = rel.Latest
		if p != nil {
			saveReleaseInfoCache(p, rel)
		}
	}
	if !releaseTagPattern.MatchString(tag) {
		return fatalf("invalid release tag")
	}
	if tagBelow(tag, [3]int{1, 4, 0}) {
		return fatalf("pvm v1.4+ cannot install %s with --to; use pvm upgrade --rollback -y, or that version's installer", tag)
	}
	cur := pvmBuildinfo.Version
	fmt.Printf("current: %s, target: %s\n", cur, tag)
	upToDate := cur == tag
	if *to == "" {
		upToDate = cur == "dev" || !versionNewer(tag, cur)
	}
	if *check {
		if upToDate {
			fmt.Println("already up to date")
		}
		return 0
	}
	if upToDate {
		fmt.Println("already up to date")
		return 0
	}
	if !*yes && !confirmAction(os.Stdin, os.Stdout, upgradeConfirmPrompt(cur, tag, *noBackup)) {
		return fatalf("aborted")
	}

	tmp, err := os.MkdirTemp("", "pvm-upgrade-*")
	if err != nil {
		return fatalf("%v", err)
	}
	defer os.RemoveAll(tmp)
	arcName := asset + ".tar.gz"
	arc := filepath.Join(tmp, "pvm.tar.gz")
	sums := filepath.Join(tmp, "SHA256SUMS")
	reused := false
	if p != nil {
		dlDir := filepath.Join(p.Home, "downloads", tag)
		stagedArc := filepath.Join(dlDir, arcName)
		stagedSums := filepath.Join(dlDir, "SHA256SUMS")
		if verifiedStagedAsset(stagedArc, stagedSums, arcName) {
			arc = stagedArc
			sums = stagedSums
			reused = true
			fmt.Printf("using verified download %s\n", stagedArc)
		}
	}
	if !reused {
		if _, err := lookPathGH(); err != nil {
			return fatalf("GitHub CLI (gh) with attestation support is required to verify release downloads (no GitHub login is needed); install it first")
		}
		url := fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", upgradeRepo, tag, arcName)
		fmt.Printf("downloading %s...\n", url)
		if err := downloadFile(client, url, arc); err != nil {
			return fatalf("download: %v", err)
		}
		sumsURL := fmt.Sprintf("https://github.com/%s/releases/download/%s/SHA256SUMS", upgradeRepo, tag)
		if err := downloadFile(client, sumsURL, sums); err != nil {
			return fatalf("download sums: %v", err)
		}
		if err := verifyReleaseAttestationWithClient(sums, tag, client, netCfg.Dial); err != nil {
			return fatalf("release provenance: %v", err)
		}
		if err := verifyReleaseAttestationWithClient(arc, tag, client, netCfg.Dial); err != nil {
			return fatalf("release provenance: %v", err)
		}
		if err := verifyArchiveSum(arc, sums, arcName); err != nil {
			return fatalf("checksum: %v", err)
		}
	}

	binName := "pvm"
	if runtime.GOOS == "windows" {
		binName = "pvm.exe"
	}
	bin := filepath.Join(tmp, binName)
	if err := untarSingle(arc, binName, bin); err != nil {
		return fatalf("extract: %v", err)
	}
	if err := os.Chmod(bin, 0o755); err != nil {
		return fatalf("%v", err)
	}
	if err := validateUpgradeBinary(bin, tag); err != nil {
		return fatalf("validate release: %v", err)
	}
	qemuReady, err := checkStagedQEMU(bin, tag)
	if err != nil {
		return fatalf("%v", err)
	}
	data, err := os.ReadFile(bin)
	if err != nil || len(data) == 0 {
		return fatalf("read extracted binary: %v (refusing to replace %s)", err, exe)
	}
	running, daemonRunning, err := upgradeRunningVMs()
	if err != nil {
		return fatalf("inspect daemon before upgrade: %v", err)
	}
	if daemonRunning && !*noRestart {
		fmt.Printf("daemon will restart; %d running user VM(s) will be restored\n", len(running))
	}
	// pvm upgrade never changes QEMU: builds are managed with pvm qemu.
	if *noBackup {
		if err := dropUpgradeRecovery(exe); err != nil {
			return fatalf("%v", err)
		}
	} else if err := saveUpgradeRecovery(exe, upgradeRecovery{Version: cur, Running: running, DaemonRunning: daemonRunning}); err != nil {
		return fatalf("save rollback: %v", err)
	}
	if err := prepareDaemonForRuntimeChange(runtime.GOOS, daemonRunning, *noRestart, func() int { return CmdDaemon([]string{"stop"}) }); err != nil {
		return fatalf("%v", err)
	}
	if err := replaceBinary(exe, data); err != nil {
		return fatalf("replace %s: %v", exe, err)
	}
	hint := "; rollback: pvm upgrade --rollback -y"
	if *noBackup {
		hint = "; no rollback kept"
	}
	if *noRestart {
		fmt.Printf("upgraded to %s; restart the daemon to use it: pvm daemon restart%s\n", tag, hint)
		return 0
	}
	if !daemonRunning {
		fmt.Printf("upgraded to %s; daemon was not running%s\n", tag, hint)
		return 0
	}
	if !qemuReady {
		if rc := restartDaemonOnly(); rc != 0 {
			return fatalf("upgraded to %s but daemon restart failed; set up QEMU (pvm qemu install --use or pvm qemu use official), then run pvm daemon restart%s", tag, hint)
		}
		fmt.Printf("upgraded to %s; daemon restarted. No QEMU build is set up yet, so %d running VM(s) were not started. Choose one, then restore them: pvm qemu install --use (or pvm qemu use official) && pvm daemon restart%s\n", tag, len(running), hint)
		return 0
	}
	if err := restoreUpgradeVMs(running, restartDaemonOnly, func(name string) int { return CmdStart([]string{name}) }); err != nil {
		if *noBackup {
			return fatalf("upgraded to %s but %v; retry with `pvm daemon restart` and `pvm start <vm>`", tag, err)
		}
		return fatalf("upgraded to %s but %v; run `pvm upgrade --rollback -y` to restore the saved binary and VM list", tag, err)
	}
	fmt.Printf("upgraded to %s; daemon restarted and running VMs restored%s\n", tag, hint)
	return 0
}

func upgradeConfirmPrompt(cur, tag string, noBackup bool) string {
	if noBackup {
		return fmt.Sprintf("upgrade pvm %s -> %s without keeping a rollback backup?", cur, tag)
	}
	return fmt.Sprintf("upgrade pvm %s -> %s?", cur, tag)
}

// dropUpgradeRecovery forgets the rollback point of an earlier upgrade
// before an upgrade that keeps none: --rollback would otherwise restore
// that older binary as if it were the one replaced now. Its files stay.
func dropUpgradeRecovery(exe string) error {
	if err := os.Remove(exe + ".upgrade.json"); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("forget the earlier rollback point: %w", err)
	}
	return nil
}

var releaseTagPattern = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?$`)

type upgradeRecovery struct {
	Version       string   `json:"version"`
	Running       []string `json:"running"`
	DaemonRunning bool     `json:"daemon_running"`
	SHA256        string   `json:"sha256"`
}

// attestationAPI lists a release file's attestations by digest; a test
// points it at a local server.
var attestationAPI = "https://api.github.com/repos/" + upgradeRepo + "/attestations"

// verifyReleaseAttestation checks that path was built by this repository's
// release workflow at tag. The attestation is public, so it is fetched
// without a login and verified offline: gh without --bundle would need a
// logged-in GitHub account.
func verifyReleaseAttestation(path, tag string) error {
	return verifyReleaseAttestationWithClient(path, tag, nil, nil)
}

func verifyReleaseAttestationWithClient(path, tag string, client *http.Client, dial hostegress.DialFunc) error {
	name := filepath.Base(path)
	gh, err := lookPathGH()
	if err != nil {
		return fmt.Errorf("GitHub CLI (gh) with attestation support is required to verify release downloads (no GitHub login is needed); install it first")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	bundles, err := fetchAttestationBundles(ctx, client, path, name)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp("", "pvm-attestation-*.jsonl")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, werr := f.Write(bundles)
	if err := errors.Join(werr, f.Close()); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, gh, "attestation", "verify", path, "--bundle", f.Name(), "--repo", upgradeRepo,
		"--signer-workflow", upgradeRepo+"/.github/workflows/build.yml", "--source-ref", "refs/tags/"+tag,
		"--deny-self-hosted-runners", "--hostname", "github.com")
	if dial != nil {
		proxyAddr, stopProxy, err := hostegress.ServeConnectProxy(ctx, dial)
		if err != nil {
			return fmt.Errorf("start attestation proxy: %w", err)
		}
		defer stopProxy()
		cmd.Env = append(os.Environ(),
			"HTTPS_PROXY=http://"+proxyAddr,
			"HTTP_PROXY=http://"+proxyAddr,
			"NO_PROXY=",
		)
	}
	fsutil.ConfigureHiddenCmd(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("attestation verification failed for %s: %v: %s", name, err, firstLine(strings.TrimSpace(string(out))))
	}
	return nil
}

// fetchAttestationBundles returns path's attestation bundles from the GitHub
// API, one JSON object per line, as gh's --bundle reads them.
func fetchAttestationBundles(ctx context.Context, client *http.Client, path, name string) ([]byte, error) {
	if client == nil {
		client = http.DefaultClient
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	f.Close()
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, attestationAPI+"/sha256:"+hex.EncodeToString(h.Sum(nil)), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot reach api.github.com for the attestation of %s: %w", name, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("%s has no attestation from %s, so it is not a build of its release workflow", name, upgradeRepo)
	case (resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests) && resp.Header.Get("X-RateLimit-Remaining") == "0":
		retry := "in an hour"
		if n, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			retry = "after " + time.Unix(n, 0).Format("15:04 MST")
		}
		return nil, fmt.Errorf("the GitHub API allows 60 requests an hour without a login and they are used up; retry %s", retry)
	default:
		return nil, fmt.Errorf("api.github.com answered %s for the attestation of %s", resp.Status, name)
	}
	var body struct {
		Attestations []struct {
			Bundle json.RawMessage `json:"bundle"`
		} `json:"attestations"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&body); err != nil {
		return nil, fmt.Errorf("read the attestation of %s: %w", name, err)
	}
	var out bytes.Buffer
	for _, a := range body.Attestations {
		if len(a.Bundle) == 0 || string(a.Bundle) == "null" {
			continue
		}
		if err := json.Compact(&out, a.Bundle); err != nil {
			return nil, fmt.Errorf("read the attestation of %s: %w", name, err)
		}
		out.WriteByte('\n')
	}
	if out.Len() == 0 {
		return nil, fmt.Errorf("the attestation response for %s holds no bundle", name)
	}
	return out.Bytes(), nil
}

func validateUpgradeBinary(path, version string) error {
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		return fmt.Errorf("not a Go executable: %w", err)
	}
	settings := map[string]string{}
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	if settings["GOOS"] != runtime.GOOS || settings["GOARCH"] != runtime.GOARCH {
		return fmt.Errorf("release platform mismatch (want %s/%s)", runtime.GOOS, runtime.GOARCH)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	verCmd := exec.CommandContext(ctx, path, "version")
	fsutil.ConfigureHiddenCmd(verCmd)
	out, err := verCmd.Output()
	if err != nil {
		return fmt.Errorf("release version command: %w", err)
	}
	if strings.TrimSpace(string(out)) != version {
		return fmt.Errorf("release version does not match requested tag")
	}
	return nil
}

func saveUpgradeRecovery(exe string, state upgradeRecovery) error {
	old, err := os.ReadFile(exe)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(old)
	state.SHA256 = hex.EncodeToString(sum[:])
	backup := exe + ".previous-" + state.SHA256
	if err := fsutil.AtomicWrite(backup, old, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := fsutil.AtomicWrite(exe+".upgrade-"+state.SHA256+".json", data, 0o600); err != nil {
		return fmt.Errorf("save recovery snapshot: %w (original binary unchanged)", err)
	}
	if err := fsutil.AtomicWrite(exe+".upgrade.json", data, 0o600); err != nil {
		return fmt.Errorf("save recovery metadata: %w (original binary unchanged)", err)
	}
	return nil
}

func restoreUpgradeVMs(names []string, restart func() int, start func(string) int) error {
	if restart() != 0 {
		return fmt.Errorf("daemon restart failed; VM recovery list is preserved")
	}
	var failed []string
	for _, name := range names {
		if start(name) != 0 {
			failed = append(failed, name)
		}
	}
	if len(failed) != 0 {
		return fmt.Errorf("VM restore failed for %s (all requested VMs were attempted)", strings.Join(failed, ", "))
	}
	return nil
}

func rollbackUpgrade(exe string, noRestart, yes bool) int {
	raw, err := os.ReadFile(exe + ".upgrade.json")
	if os.IsNotExist(err) {
		return fatalf("no rollback point: pvm upgrade saves one unless run with --no-backup")
	}
	if err != nil {
		return fatalf("read rollback metadata: %v", err)
	}
	var state upgradeRecovery
	if err := json.Unmarshal(raw, &state); err != nil {
		return fatalf("read rollback metadata: %v", err)
	}
	if digest, err := hex.DecodeString(state.SHA256); err != nil || len(digest) != sha256.Size {
		return fatalf("invalid rollback checksum")
	}
	backup := exe + ".previous-" + state.SHA256
	old, err := os.ReadFile(backup)
	if err != nil {
		return fatalf("read saved binary: %v", err)
	}
	sum := sha256.Sum256(old)
	if hex.EncodeToString(sum[:]) != state.SHA256 {
		return fatalf("saved binary checksum mismatch")
	}
	if err := validateUpgradeBinary(backup, state.Version); err != nil {
		return fatalf("validate saved binary: %v", err)
	}
	if err := checkRollbackQEMUPins(state.Version); err != nil {
		return fatalf("%v", err)
	}
	if !yes && !confirmAction(os.Stdin, os.Stdout, "restore saved pvm binary and VM state?") {
		return fatalf("aborted")
	}
	_, daemonRunning, err := upgradeRunningVMs()
	if err != nil {
		return fatalf("inspect daemon before rollback: %v", err)
	}
	if err := prepareDaemonForRuntimeChange(runtime.GOOS, daemonRunning, noRestart, func() int { return CmdDaemon([]string{"stop"}) }); err != nil {
		return fatalf("%v", err)
	}
	if err := replaceBinary(exe, old); err != nil {
		return fatalf("restore binary: %v", err)
	}
	if !noRestart && state.DaemonRunning {
		if err := restoreUpgradeVMs(state.Running, restartDaemonOnly, func(name string) int { return CmdStart([]string{name}) }); err != nil {
			return fatalf("binary restored but %v; retry `pvm upgrade --rollback -y`", err)
		}
	}
	if noRestart {
		fmt.Printf("restored %s; restart daemon: pvm daemon restart; recovery files retained\n", state.Version)
	} else {
		fmt.Printf("restored %s; recovery files retained\n", state.Version)
	}
	return 0
}

// perfVMSince, powerSince and hostGPUSince are the first releases that
// know perfvm, power and host_gpu in config.yaml.
var (
	perfVMSince  = [3]int{1, 5, 5}
	powerSince   = [3]int{1, 5, 7}
	hostGPUSince = [3]int{1, 7, 2}
)

// checkRollbackQEMUPins refuses a rollback to a pvm that would misread the
// QEMU, power or host GPU settings: one before v1.7.2 rejects host_gpu,
// one before v1.5.7 rejects power, one before v1.5.5 rejects perfvm, and
// one before v1.5 runs every VM on the default build with its own CPU
// arguments, so it must not find VMs pinned to a build or guests still
// booting with the PerfVM kernel args.
func checkRollbackQEMUPins(version string) error {
	if !releaseTagPattern.MatchString(version) || !tagBelow(version, hostGPUSince) {
		return nil
	}
	p, err := paths.Default()
	if err != nil {
		return err
	}
	cfg, err := config.Load(p.ConfigFile())
	if err != nil {
		return err
	}
	if tagBelow(version, [3]int{1, 5, 0}) {
		specs, err := vm.ListAll(p)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		var pinned, perfArgs []string
		for _, s := range specs {
			if s.QEMUBuild != "" {
				pinned = append(pinned, s.Name)
			} else if strings.Contains(" "+s.KernelArgs+" ", " "+qemu.KernelArgsAVX+" ") {
				perfArgs = append(perfArgs, s.Name)
			}
		}
		if len(pinned) > 0 {
			return fmt.Errorf("%s runs every VM on the default QEMU build; pinned to a build: %s. For each, first: pvm qemu use default --vm <vm>", version, strings.Join(pinned, ", "))
		}
		// The guest boots with the PerfVM kernel args until its next start
		// under perfvm: off puts noxsave back.
		if len(perfArgs) > 0 {
			return fmt.Errorf("%s does not know the guest kernel args of PerfVM; still booting with them: %s. Set perfvm: off in config.yaml, start each once (pvm start <vm>) and stop it, then remove the perfvm line", version, strings.Join(perfArgs, ", "))
		}
	}
	if tagBelow(version, perfVMSince) && cfg.PerfVM != "" {
		return fmt.Errorf("%s does not know perfvm in config.yaml; remove that line first", version)
	}
	if tagBelow(version, powerSince) && cfg.Power != "" {
		return fmt.Errorf("%s does not know power in config.yaml; run `pvm power auto` (on Windows) or remove that line first", version)
	}
	if cfg.HostGPU != "" {
		return fmt.Errorf("%s does not know host_gpu in config.yaml; run `pvm host-gpu igpu` (on Windows) or remove that line first", version)
	}
	return nil
}

func upgradeRunningVMs() ([]string, bool, error) {
	p, err := paths.Default()
	if err != nil {
		return nil, false, err
	}
	c := daemon.NewClient(p)
	if !c.Healthy() {
		if _, err := os.Stat(p.DaemonRunLock()); err == nil {
			lock, err := fsutil.TryLock(p.DaemonRunLock())
			if err != nil {
				return nil, true, fmt.Errorf("daemon is running but unresponsive; recover it before upgrading")
			}
			lock.Unlock()
		} else if !os.IsNotExist(err) {
			return nil, false, err
		}
		return nil, false, nil
	}
	var infos []vmInfoView
	if err := c.Get("/v1/vms", &infos); err != nil {
		return nil, true, err
	}
	return userVMsRunning(infos), true, nil
}

// runningUserVMs are the user VMs the daemon runs now, gateways left out.
func runningUserVMs(c *daemon.Client) ([]string, error) {
	var infos []vmInfoView
	if err := c.Get("/v1/vms", &infos); err != nil {
		return nil, err
	}
	return userVMsRunning(infos), nil
}

func userVMsRunning(infos []vmInfoView) []string {
	var running []string
	for _, info := range infos {
		if info.Running && info.Spec.Role != "gateway" {
			running = append(running, info.Spec.Name)
		}
	}
	return running
}

func downloadFile(client *http.Client, url, dst string) error {
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s: %s", url, resp.Status)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(f, resp.Body)
	return err
}

func verifyArchiveSum(arc, sumsFile, name string) error {
	data, err := os.ReadFile(sumsFile)
	if err != nil {
		return err
	}
	var want string
	for line := range strings.Lines(string(data)) {
		f := strings.Fields(line)
		if len(f) == 2 && f[1] == name {
			want = f[0]
			break
		}
	}
	if want == "" {
		return fmt.Errorf("no checksum entry for %s", name)
	}
	raw, err := os.ReadFile(arc)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != want {
		return fmt.Errorf("sha256 mismatch for %s", name)
	}
	return nil
}

func untarSingle(arcPath, wantName, dst string) error {
	f, err := os.Open(arcPath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return fmt.Errorf("%s not found in archive", wantName)
		}
		if err != nil {
			return err
		}
		if hdr.Name != wantName {
			continue
		}
		if hdr.Typeflag != tar.TypeReg || hdr.Size <= 0 {
			return fmt.Errorf("invalid executable archive entry")
		}
		out, err := os.Create(dst)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, tr); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	}
}

// tagBelow reports whether release tag v is older than min.
func tagBelow(tag string, min [3]int) bool {
	var v [3]int
	if _, err := fmt.Sscanf(strings.TrimPrefix(tag, "v"), "%d.%d.%d", &v[0], &v[1], &v[2]); err != nil {
		return false
	}
	for i := range v {
		if v[i] != min[i] {
			return v[i] < min[i]
		}
	}
	return false
}

// checkStagedQEMU asks the new pvm whether it accepts the current default
// QEMU before anything is replaced, so an upgrade whose checks reject the
// build stops with nothing changed. Exit 3 (no QEMU set up yet) returns
// ready=false so the caller can guide setup instead of failing VM starts;
// anything else but 0 aborts.
func checkStagedQEMU(bin, tag string) (bool, error) {
	// Under the WSL2 backend the QEMU that matters is the one inside WSL.
	if runtime.GOOS == "windows" {
		if p, err := paths.Default(); err == nil {
			if backend, err := ResolveWindowsBackend(p); err == nil && backend == "wsl" {
				return true, nil
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "qemu", "check", "--default", "--read-only")
	fsutil.ConfigureHiddenCmd(cmd)
	cmd.Env = append(os.Environ(), "PVM_BACKEND=native")
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return false, fmt.Errorf("pvm %s did not finish checking the current QEMU in 60 s; nothing was changed", tag)
	}
	var exit *exec.ExitError
	switch {
	case err == nil:
		noteRecommendedQEMU(bin, tag)
		return true, nil
	case errors.As(err, &exit) && exit.ExitCode() == 3:
		fmt.Printf("note: no QEMU is set up in qemu.json yet; after the upgrade run pvm qemu install --use (or pvm qemu use official) before starting VMs\n")
		return false, nil
	}
	return false, fmt.Errorf("pvm %s does not accept the current default QEMU: %s; install a build it accepts first (pvm qemu ls), then upgrade; nothing was changed", tag, strings.TrimSpace(string(out)))
}

// noteRecommendedQEMU says when the new pvm recommends another project
// build than the default. pvm upgrade never switches builds itself.
func noteRecommendedQEMU(bin, tag string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "qemu", "ls", "--json")
	fsutil.ConfigureHiddenCmd(cmd)
	cmd.Env = append(os.Environ(), "PVM_BACKEND=native")
	out, err := cmd.Output()
	if err != nil {
		return
	}
	var l struct {
		Default     string `json:"default"`
		Recommended string `json:"recommended"`
	}
	if json.Unmarshal(out, &l) != nil || l.Recommended == "" || l.Default == l.Recommended || !qemu.ValidTag(l.Default) {
		return
	}
	fmt.Printf("pvm %s recommends QEMU %s; to use it after the upgrade: pvm qemu install %s --use\n", tag, l.Recommended, l.Recommended)
}

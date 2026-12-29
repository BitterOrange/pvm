package desktop

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/config"
	"github.com/huangzheng2016/pvm/internal/workspace"
)

// WorkspaceFolderMatch describes an existing workspace that contains the
// inspected host folder.
type WorkspaceFolderMatch struct {
	Workspace       Workspace `json:"workspace"`
	RelPath         string    `json:"rel_path"`
	GuestTargetPath string    `json:"guest_target_path"`
	Exact           bool      `json:"exact"`
}

// WorkspaceFolderInspection reports whether a host folder is already mapped to
// one or more workspaces, a safe suggested ID for creating a new one, and fast
// safety preflight results for the Explorer "Create or Open PVM Workspace" flow.
type WorkspaceFolderInspection struct {
	HostPath            string                 `json:"host_path"`
	FolderName          string                 `json:"folder_name"`
	Exists              bool                   `json:"exists"`
	IsDir               bool                   `json:"is_dir"`
	SuggestedID         string                 `json:"suggested_id"`
	DefaultVM           string                 `json:"default_vm"`
	BlockedReason       string                 `json:"blocked_reason"`
	MountCredentialHits []string               `json:"mount_credential_hits"`
	SyncCredentialHits  []string               `json:"sync_credential_hits"`
	ScanTruncated       bool                   `json:"scan_truncated"`
	Matches             []WorkspaceFolderMatch `json:"matches"`
}

func workspaceView(ws *workspace.Workspace) Workspace {
	v := Workspace{
		ID:        ws.ID,
		VM:        ws.VM,
		Mode:      string(ws.Mode),
		HostPath:  ws.HostPath,
		GuestPath: ws.GuestPath,
		ReadOnly:  ws.ReadOnly,
	}
	if !ws.LastTransfer.IsZero() {
		v.LastTransfer = ws.LastTransfer.Format(time.RFC3339)
	}
	return v
}

func desktopUserHomes() []string {
	var homes []string
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		homes = append(homes, h)
	}
	if h := os.Getenv("USERPROFILE"); h != "" {
		homes = append(homes, h)
	}
	return homes
}

func resolveWorkspaceSubdir(ws *workspace.Workspace, hostDir string) (dir string, guestTarget string, err error) {
	if hostDir == "" {
		return ws.HostPath, ws.GuestPath, nil
	}
	cleaned := filepath.Clean(hostDir)
	if !filepath.IsAbs(cleaned) {
		return "", "", fmt.Errorf("%q is not an absolute folder", hostDir)
	}
	rel, ok := workspace.RelInsideHostPath(ws.HostPath, cleaned)
	if !ok {
		return "", "", fmt.Errorf("%s is outside workspace %s (%s)", cleaned, ws.ID, ws.HostPath)
	}
	fi, statErr := os.Stat(cleaned)
	if statErr != nil {
		return "", "", statErr
	}
	if !fi.IsDir() {
		return "", "", fmt.Errorf("%s is not a folder", cleaned)
	}
	guestTarget = ws.GuestPath
	if rel != "" && ws.GuestPath != "" {
		guestTarget = strings.TrimRight(ws.GuestPath, "/") + "/" + rel
	}
	return cleaned, guestTarget, nil
}

// InspectWorkspaceFolder inspects hostPath against registered workspaces and
// runs a bounded safety preflight without modifying any state.
func (a *App) InspectWorkspaceFolder(hostPath string) (WorkspaceFolderInspection, error) {
	if err := a.native(); err != nil {
		return WorkspaceFolderInspection{}, err
	}
	cleaned := filepath.Clean(strings.TrimSpace(hostPath))
	if cleaned == "" || cleaned == "." || !filepath.IsAbs(cleaned) {
		return WorkspaceFolderInspection{}, fmt.Errorf("%q is not an absolute folder", hostPath)
	}
	all, err := workspace.NewStore(a.p).List()
	if err != nil {
		return WorkspaceFolderInspection{}, err
	}
	taken := make([]string, 0, len(all))
	for _, ws := range all {
		taken = append(taken, ws.ID)
	}
	defaultVM := ""
	if cfg, err := config.Load(a.p.ConfigFile()); err == nil {
		defaultVM = cfg.DefaultVM
	}
	if defaultVM == "" {
		if vms, err := a.VMs(); err == nil && len(vms) > 0 {
			defaultVM = vms[0].Name
		}
	}
	preflight := workspace.PreflightFolder(cleaned, desktopUserHomes(), a.p.Home, 5000)
	resolved := cleaned
	if preflight.ResolvedPath != "" {
		resolved = preflight.ResolvedPath
	}
	matches := workspace.FindByHostDir(all, resolved)
	outMatches := make([]WorkspaceFolderMatch, 0, len(matches))
	for _, m := range matches {
		outMatches = append(outMatches, WorkspaceFolderMatch{
			Workspace:       workspaceView(m.Workspace),
			RelPath:         m.RelPath,
			GuestTargetPath: m.GuestTargetPath,
			Exact:           m.Exact,
		})
	}
	mountHits := preflight.MountCredentialHits
	if mountHits == nil {
		mountHits = []string{}
	}
	syncHits := preflight.SyncCredentialHits
	if syncHits == nil {
		syncHits = []string{}
	}
	return WorkspaceFolderInspection{
		HostPath:            resolved,
		FolderName:          filepath.Base(resolved),
		Exists:              preflight.Exists,
		IsDir:               preflight.IsDir,
		SuggestedID:         workspace.SuggestID(resolved, taken),
		DefaultVM:           defaultVM,
		BlockedReason:       preflight.BlockedReason,
		MountCredentialHits: mountHits,
		SyncCredentialHits:  syncHits,
		ScanTruncated:       preflight.ScanTruncated,
		Matches:             outMatches,
	}, nil
}

// OpenWorkspaceTerminalAt opens `pvm workspace ssh <id>` rooted at hostDir
// (which must be ws.HostPath or a subdirectory inside it).
func (a *App) OpenWorkspaceTerminalAt(id, hostDir string) error {
	if err := a.native(); err != nil {
		return err
	}
	ws, err := a.loadWorkspace(id)
	if err != nil {
		return err
	}
	dir, _, err := resolveWorkspaceSubdir(ws, hostDir)
	if err != nil {
		return err
	}
	if _, err := workspaceVM(ws, "ssh", nil); err != nil {
		return err
	}
	return a.sys.openTerminal(dir, []string{"workspace", "ssh", ws.ID})
}

// OpenWorkspaceTerminalApp opens a terminal-based catalog program (such as an
// AI CLI) inside workspace id at hostDir.
func (a *App) OpenWorkspaceTerminalApp(id, hostDir, appID string) error {
	if err := a.native(); err != nil {
		return err
	}
	ws, err := a.loadWorkspace(id)
	if err != nil {
		return err
	}
	dir, _, err := resolveWorkspaceSubdir(ws, hostDir)
	if err != nil {
		return err
	}
	if _, err := workspaceVM(ws, "ssh", nil); err != nil {
		return err
	}
	entry, err := a.catalogApp(appID)
	if err != nil {
		return err
	}
	if entry.Window {
		return fmt.Errorf("%s opens in its own window; use RunWorkspaceCatalogApp", entry.Name)
	}
	argv := append([]string{"workspace", "ssh", "-t", ws.ID}, strings.Fields(entry.Start)...)
	return a.sys.openTerminal(dir, argv)
}

// RunWorkspaceCatalogApp opens a graphical catalog program in workspace id at
// hostDir.
func (a *App) RunWorkspaceCatalogApp(id, hostDir, appID string, start bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	ws, err := a.loadWorkspace(id)
	if err != nil {
		return Task{}, err
	}
	dir, _, err := resolveWorkspaceSubdir(ws, hostDir)
	if err != nil {
		return Task{}, err
	}
	vmArg, err := workspaceVM(ws, "app", appWords)
	if err != nil {
		return Task{}, err
	}
	entry, err := a.catalogApp(appID)
	if err != nil {
		return Task{}, err
	}
	if !entry.Window {
		return Task{}, fmt.Errorf("%s runs in a terminal; use OpenWorkspaceTerminalApp", entry.Name)
	}
	steps, err := a.upSteps(ws.VM, start && ws.VM != "")
	if err != nil {
		return Task{}, err
	}
	argv := append(append([]string{"app"}, vmArg...), append([]string{"--"}, strings.Fields(entry.Start)...)...)
	return a.runTask("Open "+entry.Name+" in workspace "+id, append(steps, step{argv: argv, dir: dir, display: commandLine(argv...)})), nil
}

// OpenWorkspaceFilesAt opens the guest file manager at the guest path matching
// hostDir inside workspace id.
func (a *App) OpenWorkspaceFilesAt(id, hostDir string, start bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	ws, err := a.loadWorkspace(id)
	if err != nil {
		return Task{}, err
	}
	dir, guestTarget, err := resolveWorkspaceSubdir(ws, hostDir)
	if err != nil {
		return Task{}, err
	}
	vmArg, err := workspaceVM(ws, "app", appWords)
	if err != nil {
		return Task{}, err
	}
	if guestTarget == "" {
		return Task{}, errors.New("workspace has no guest path")
	}
	steps, err := a.upSteps(ws.VM, start && ws.VM != "")
	if err != nil {
		return Task{}, err
	}
	argv := append(append([]string{"app"}, vmArg...), "--", "thunar", guestTarget)
	return a.runTask("Open files in workspace "+id, append(steps, step{argv: argv, dir: dir, display: commandLine(argv...)})), nil
}

// RunWorkspaceAppAt runs an arbitrary command or URL via `pvm app` rooted at
// hostDir inside workspace id.
func (a *App) RunWorkspaceAppAt(id, hostDir, target string, start bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	ws, err := a.loadWorkspace(id)
	if err != nil {
		return Task{}, err
	}
	dir, _, err := resolveWorkspaceSubdir(ws, hostDir)
	if err != nil {
		return Task{}, err
	}
	vmArg, err := workspaceVM(ws, "app", appWords)
	if err != nil {
		return Task{}, err
	}
	args, err := appTarget(target)
	if err != nil {
		return Task{}, err
	}
	steps, err := a.upSteps(ws.VM, start && ws.VM != "")
	if err != nil {
		return Task{}, err
	}
	argv := append(append([]string{"app"}, vmArg...), args...)
	return a.runTask("Open an app in workspace "+id, append(steps, step{argv: argv, dir: dir, display: commandLine(argv...)})), nil
}

package desktop

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/workspace"
)

func awaitTask(t *testing.T, f *fixture, id int64) Task {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		for _, ev := range f.events {
			m, ok := ev.(map[string]any)
			if !ok || m["event"] != "task" {
				continue
			}
			if tk, ok := m["data"].(Task); ok && tk.ID == id && tk.Done {
				f.mu.Unlock()
				return tk
			}
		}
		f.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("task %d did not finish in time", id)
	return Task{}
}

func TestInspectWorkspaceFolderAndPreflight(t *testing.T) {
	f := newFixture(t)
	f.daemon.set("/v1/vms", `[{"spec":{"name":"dev1","role":"user"},"running":true,"ready":true},{"spec":{"name":"dev2","role":"user"},"running":true,"ready":true}]`)

	base := t.TempDir()
	proj := filepath.Join(base, "my-project")
	sub := filepath.Join(proj, "packages", "web")
	unmapped := filepath.Join(base, "Fresh App")
	for _, d := range []string{sub, unmapped} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(unmapped, ".gitignore"), []byte(".env\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unmapped, ".env"), []byte("TOKEN=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	store := workspace.NewStore(f.app.p)
	for _, ws := range []*workspace.Workspace{
		{ID: "proj-dev1", VM: "dev1", Mode: workspace.ModeMount, HostPath: proj, GuestPath: "/workspace/proj-dev1"},
		{ID: "proj-dev2", VM: "dev2", Mode: workspace.ModeSync, HostPath: proj, GuestPath: "/workspace/proj-dev2"},
	} {
		if err := store.Save(ws); err != nil {
			t.Fatal(err)
		}
	}

	// Unmapped folder with ignored .env: blocked for mount, allowed for sync.
	info, err := f.app.InspectWorkspaceFolder(unmapped)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Exists || !info.IsDir || info.BlockedReason != "" {
		t.Fatalf("unexpected status: %+v", info)
	}
	if info.SuggestedID != "fresh-app" {
		t.Fatalf("SuggestedID = %q, want fresh-app", info.SuggestedID)
	}
	if info.DefaultVM != "dev1" {
		t.Fatalf("DefaultVM = %q, want dev1", info.DefaultVM)
	}
	if len(info.Matches) != 0 {
		t.Fatalf("expected no matches, got %+v", info.Matches)
	}
	if !slices.Equal(info.MountCredentialHits, []string{".env"}) || len(info.SyncCredentialHits) != 0 {
		t.Fatalf("credential hits mount=%v sync=%v; want [.env] and []", info.MountCredentialHits, info.SyncCredentialHits)
	}

	// Exact multi-VM matches.
	exact, err := f.app.InspectWorkspaceFolder(proj)
	if err != nil {
		t.Fatal(err)
	}
	if len(exact.Matches) != 2 || !exact.Matches[0].Exact || !exact.Matches[1].Exact {
		t.Fatalf("expected 2 exact matches, got %+v", exact.Matches)
	}

	// Subfolder match computes guest target path.
	nested, err := f.app.InspectWorkspaceFolder(sub)
	if err != nil {
		t.Fatal(err)
	}
	if len(nested.Matches) != 2 || nested.Matches[0].Exact || nested.Matches[0].RelPath != "packages/web" || nested.Matches[0].GuestTargetPath != "/workspace/proj-dev1/packages/web" {
		t.Fatalf("unexpected nested matches: %+v", nested.Matches)
	}

	// pvm home itself is hard-blocked.
	blocked, err := f.app.InspectWorkspaceFolder(f.app.p.Home)
	if err != nil {
		t.Fatal(err)
	}
	if blocked.BlockedReason == "" {
		t.Fatalf("expected pvm home to be blocked")
	}
}

func TestWorkspaceFolderOpenActions(t *testing.T) {
	f := newFixture(t)
	f.daemon.set("/v1/vms", `[{"spec":{"name":"dev1","role":"user"},"running":true,"ready":true}]`)
	f.daemon.set("/v1/apps/catalog", `[
		{"id":"firefox","name":"Firefox","window":true,"start":"firefox"},
		{"id":"codex","name":"Codex","window":false,"start":"codex"}
	]`)

	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	sub := filepath.Join(proj, "apps", "web")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{sub, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ws := &workspace.Workspace{ID: "web", VM: "dev1", Mode: workspace.ModeMount, HostPath: proj, GuestPath: "/workspace/web"}
	if err := workspace.NewStore(f.app.p).Save(ws); err != nil {
		t.Fatal(err)
	}

	var terms []struct {
		dir  string
		argv []string
	}
	f.app.sys.openTerminal = func(dir string, argv []string) error {
		terms = append(terms, struct {
			dir  string
			argv []string
		}{dir: dir, argv: argv})
		return nil
	}

	if err := f.app.OpenWorkspaceTerminalAt("web", sub); err != nil {
		t.Fatal(err)
	}
	if err := f.app.OpenWorkspaceTerminalApp("web", sub, "codex"); err != nil {
		t.Fatal(err)
	}
	if err := f.app.OpenWorkspaceTerminalApp("web", sub, "firefox"); err == nil {
		t.Fatal("expected graphical app to be refused by OpenWorkspaceTerminalApp")
	}
	if err := f.app.OpenWorkspaceTerminalAt("web", outside); err == nil {
		t.Fatal("expected outside directory to be refused")
	}
	if len(terms) != 2 || terms[0].dir != sub || !slices.Equal(terms[0].argv, []string{"workspace", "ssh", "web"}) {
		t.Fatalf("unexpected terminal call 0: %+v", terms)
	}
	if terms[1].dir != sub || !slices.Equal(terms[1].argv, []string{"workspace", "ssh", "-t", "web", "codex"}) {
		t.Fatalf("unexpected terminal call 1: %+v", terms)
	}

	if _, err := f.app.RunWorkspaceCatalogApp("web", sub, "codex", false); err == nil {
		t.Fatal("expected terminal app to be refused by RunWorkspaceCatalogApp")
	}
	tk, err := f.app.RunWorkspaceCatalogApp("web", sub, "firefox", false)
	if err != nil {
		t.Fatal(err)
	}
	if done := awaitTask(t, f, tk.ID); !done.OK {
		t.Fatalf("catalog task failed: %+v", done)
	}

	tk, err = f.app.OpenWorkspaceFilesAt("web", sub, false)
	if err != nil {
		t.Fatal(err)
	}
	if done := awaitTask(t, f, tk.ID); !done.OK {
		t.Fatalf("files task failed: %+v", done)
	}

	tk, err = f.app.RunWorkspaceAppAt("web", sub, "gedit README.md", false)
	if err != nil {
		t.Fatal(err)
	}
	if done := awaitTask(t, f, tk.ID); !done.OK {
		t.Fatalf("app task failed: %+v", done)
	}

	if len(f.runner.calls) != 3 {
		t.Fatalf("calls = %+v, want 3", f.runner.calls)
	}
	if f.runner.calls[0].dir != sub || !slices.Equal(f.runner.calls[0].argv, []string{"app", "dev1", "--", "firefox"}) {
		t.Fatalf("catalog call = %+v", f.runner.calls[0])
	}
	if f.runner.calls[1].dir != sub || !slices.Equal(f.runner.calls[1].argv, []string{"app", "dev1", "--", "thunar", "/workspace/web/apps/web"}) {
		t.Fatalf("files call = %+v", f.runner.calls[1])
	}
	if f.runner.calls[2].dir != sub || !slices.Equal(f.runner.calls[2].argv, []string{"app", "dev1", "--", "gedit", "README.md"}) {
		t.Fatalf("app call = %+v", f.runner.calls[2])
	}
}

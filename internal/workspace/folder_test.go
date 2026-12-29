package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestFindByHostDir(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	sub := filepath.Join(proj, "api")
	deep := filepath.Join(sub, "v1")
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}

	all := []*Workspace{
		{ID: "proj-b", VM: "dev2", HostPath: proj, GuestPath: "/workspace/proj-b"},
		{ID: "proj-a", VM: "dev1", HostPath: proj, GuestPath: "/workspace/proj-a"},
		{ID: "api-ws", VM: "dev1", HostPath: sub, GuestPath: "/workspace/api-ws"},
	}

	t.Run("exact and multi-vm same folder", func(t *testing.T) {
		got := FindByHostDir(all, proj)
		if len(got) != 2 {
			t.Fatalf("len = %d, want 2: %+v", len(got), got)
		}
		if got[0].Workspace.ID != "proj-a" || !got[0].Exact || got[0].RelPath != "" || got[0].GuestTargetPath != "/workspace/proj-a" {
			t.Fatalf("got[0] = %+v", got[0])
		}
		if got[1].Workspace.ID != "proj-b" || !got[1].Exact || got[1].GuestTargetPath != "/workspace/proj-b" {
			t.Fatalf("got[1] = %+v", got[1])
		}
	})

	t.Run("nested and subfolder sort order", func(t *testing.T) {
		got := FindByHostDir(all, sub)
		if len(got) != 3 {
			t.Fatalf("len = %d, want 3", len(got))
		}
		if got[0].Workspace.ID != "api-ws" || !got[0].Exact || got[0].GuestTargetPath != "/workspace/api-ws" {
			t.Fatalf("got[0] = %+v", got[0])
		}
		if got[1].Workspace.ID != "proj-a" || got[1].Exact || got[1].RelPath != "api" || got[1].GuestTargetPath != "/workspace/proj-a/api" {
			t.Fatalf("got[1] = %+v", got[1])
		}
		if got[2].Workspace.ID != "proj-b" || got[2].Exact || got[2].RelPath != "api" {
			t.Fatalf("got[2] = %+v", got[2])
		}
	})

	t.Run("explorer trailing dot", func(t *testing.T) {
		got := FindByHostDir(all, proj+string(filepath.Separator)+".")
		if len(got) != 2 || !got[0].Exact || got[0].RelPath != "" {
			t.Fatalf("trailing dot got = %+v", got)
		}
	})

	t.Run("no match returns non-nil empty slice", func(t *testing.T) {
		got := FindByHostDir(all, t.TempDir())
		if got == nil || len(got) != 0 {
			t.Fatalf("got = %#v, want non-nil empty slice", got)
		}
	})

	t.Run("case folding", func(t *testing.T) {
		if runtime.GOOS == "linux" {
			t.Skip("Linux paths are case-sensitive")
		}
		upperSub := filepath.Join(filepath.Dir(proj), strings.ToUpper(filepath.Base(proj)), "Api", "v1")
		got := FindByHostDir([]*Workspace{all[1]}, upperSub)
		if len(got) != 1 || got[0].RelPath != "Api/v1" || got[0].GuestTargetPath != "/workspace/proj-a/Api/v1" {
			t.Fatalf("case-folded got = %+v", got)
		}
	})
}

func TestSuggestID(t *testing.T) {
	t.Run("normal", func(t *testing.T) {
		if got := SuggestID("/tmp/my-app", nil); got != "my-app" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("spaces and punctuation", func(t *testing.T) {
		got := SuggestID("/tmp/My Cool_App (v2)!", nil)
		if got != "my-cool-app-v2" {
			t.Fatalf("got %q", got)
		}
		if err := ValidID(got); err != nil {
			t.Fatalf("invalid id: %v", err)
		}
	})
	t.Run("cjk only falls back to workspace", func(t *testing.T) {
		got := SuggestID("/tmp/测试项目", nil)
		if got != "workspace" {
			t.Fatalf("got %q", got)
		}
		got2 := SuggestID("/tmp/测试项目", []string{"workspace"})
		if got2 != "workspace-2" {
			t.Fatalf("got %q", got2)
		}
	})
	t.Run("63 char truncation and collision suffix", func(t *testing.T) {
		long := "/tmp/" + strings.Repeat("a", 80)
		got := SuggestID(long, nil)
		if len(got) != 58 {
			t.Fatalf("len = %d, want 58 (%q)", len(got), got)
		}
		if err := ValidID(got); err != nil {
			t.Fatalf("invalid id: %v", err)
		}
		got2 := SuggestID(long, []string{got})
		if got2 != got+"-2" {
			t.Fatalf("got %q, want %q", got2, got+"-2")
		}
		if err := ValidID(got2); err != nil {
			t.Fatalf("invalid id: %v", err)
		}
	})
}

func TestPreflightFolder(t *testing.T) {
	t.Run("home dir blocked", func(t *testing.T) {
		home := t.TempDir()
		got := PreflightFolder(home, []string{home}, "", 0)
		if !got.Exists || !got.IsDir || !strings.Contains(got.BlockedReason, "home") {
			t.Fatalf("got = %+v", got)
		}
	})

	t.Run("pvmHome blocked", func(t *testing.T) {
		pvmHome := t.TempDir()
		sub := filepath.Join(pvmHome, "nested")
		if err := os.MkdirAll(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		got := PreflightFolder(sub, nil, pvmHome, 0)
		if !strings.Contains(got.BlockedReason, "pvm's data directory") {
			t.Fatalf("got = %+v", got)
		}
	})

	t.Run("ignored env vs unignored claude", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".env\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("TOKEN=mock\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o700); err != nil {
			t.Fatal(err)
		}
		got := PreflightFolder(dir, nil, "", 0)
		if got.BlockedReason != "" {
			t.Fatalf("unexpected block: %q", got.BlockedReason)
		}
		if !slices.Contains(got.MountCredentialHits, ".env") || !slices.Contains(got.MountCredentialHits, ".claude") {
			t.Fatalf("MountCredentialHits = %v", got.MountCredentialHits)
		}
		if slices.Contains(got.SyncCredentialHits, ".env") {
			t.Fatalf("ignored .env should not be in SyncCredentialHits: %v", got.SyncCredentialHits)
		}
		if !slices.Contains(got.SyncCredentialHits, ".claude") {
			t.Fatalf("unignored .claude should be in SyncCredentialHits: %v", got.SyncCredentialHits)
		}
	})

	t.Run("top-level pem caught despite small maxEntries", func(t *testing.T) {
		dir := t.TempDir()
		big := filepath.Join(dir, "aaa-big")
		if err := os.MkdirAll(big, 0o700); err != nil {
			t.Fatal(err)
		}
		for i := range 20 {
			if err := os.WriteFile(filepath.Join(big, fmt.Sprintf("f%02d.txt", i)), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, "zzz-secret.pem"), []byte("mock"), 0o600); err != nil {
			t.Fatal(err)
		}
		got := PreflightFolder(dir, nil, "", 5)
		if !got.ScanTruncated {
			t.Fatalf("expected ScanTruncated = true: %+v", got)
		}
		if !slices.Contains(got.MountCredentialHits, "zzz-secret.pem") {
			t.Fatalf("expected zzz-secret.pem in MountCredentialHits: %v", got.MountCredentialHits)
		}
		if !slices.Contains(got.SyncCredentialHits, "zzz-secret.pem") {
			t.Fatalf("expected zzz-secret.pem in SyncCredentialHits: %v", got.SyncCredentialHits)
		}
	})
}

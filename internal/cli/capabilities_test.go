package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/workspace"
)

func TestResolveMountTransport(t *testing.T) {
	cases := []struct {
		goos       string
		requested  string
		mode       workspace.Mode
		supports9p bool
		want       string
		wantErr    bool
	}{
		{"windows", "", workspace.ModeMount, false, workspace.Transport9pStream, false},
		{"windows", "", workspace.ModeMount, true, workspace.Transport9pStream, false},
		{"windows", "9p-stream", workspace.ModeMount, true, workspace.Transport9pStream, false},
		{"windows", "9p", workspace.ModeMount, true, workspace.Transport9p, false},
		{"windows", "9p", workspace.ModeMount, false, "", true},
		{"windows", "sftp", workspace.ModeMount, true, "", true},
		{"windows", "9p", workspace.ModeSync, true, "", true},
		{"windows", "", workspace.ModeSync, true, "", false},
		{"linux", "", workspace.ModeMount, true, workspace.Transport9p, false},
		{"linux", "9p", workspace.ModeMount, true, workspace.Transport9p, false},
		{"linux", "9p-stream", workspace.ModeMount, true, "", true},
		{"darwin", "", workspace.ModeMount, true, workspace.Transport9p, false},
	}
	for _, tc := range cases {
		got, err := resolveMountTransport(tc.goos, tc.requested, tc.mode, tc.supports9p, "dev1")
		if (err != nil) != tc.wantErr {
			t.Errorf("resolveMountTransport(%q,%q,%q,%v) err = %v, wantErr %v", tc.goos, tc.requested, tc.mode, tc.supports9p, err, tc.wantErr)
		}
		if err == nil && got != tc.want {
			t.Errorf("resolveMountTransport(%q,%q,%q,%v) = %q, want %q", tc.goos, tc.requested, tc.mode, tc.supports9p, got, tc.want)
		}
	}
}

func TestCapabilitiesVirtio9pFromDefaultBuild(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-specific default build virtio9p capability check")
	}
	dir := t.TempDir()
	t.Setenv("PVM_HOME", dir)
	p, err := paths.Default()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{false, true} {
		st := &qemu.State{
			Schema:  1,
			Default: "11.2.0-pvm1",
			Builds: []qemu.Build{{
				BuildIdentity: qemu.BuildIdentity{ID: "11.2.0-pvm1", Source: qemu.SourceProject},
				System:        filepath.Join(dir, "qemu.exe"),
				Caps:          qemu.Caps{Virtio9p: want},
			}},
		}
		if err := st.Save(p); err != nil {
			t.Fatal(err)
		}
		rc, out := captureStdout(t, func() int { return CmdCapabilities(nil) })
		if rc != 0 {
			t.Fatalf("capabilities rc = %d", rc)
		}
		var doc struct {
			Features map[string]bool `json:"features"`
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("capabilities JSON: %v\n%s", err, out)
		}
		if doc.Features["virtio9p"] != want {
			t.Fatalf("features.virtio9p = %v, want %v", doc.Features["virtio9p"], want)
		}
	}
}

func TestVMSupportsVirtio9p(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-specific per-VM virtio-9p selection check")
	}
	dir := t.TempDir()
	t.Setenv("PVM_HOME", dir)
	p, err := paths.Default()
	if err != nil {
		t.Fatal(err)
	}
	st := &qemu.State{
		Schema:  1,
		Default: "official",
		Builds: []qemu.Build{
			{
				BuildIdentity: qemu.BuildIdentity{ID: "official", Source: qemu.SourceOfficial},
				System:        filepath.Join(dir, "official.exe"),
				Caps:          qemu.Caps{Virtio9p: false},
			},
			{
				BuildIdentity: qemu.BuildIdentity{ID: "11.2.0-pvm1", Source: qemu.SourceProject},
				System:        filepath.Join(dir, "pvm1.exe"),
				Caps:          qemu.Caps{Virtio9p: true},
			},
		},
	}
	if err := st.Save(p); err != nil {
		t.Fatal(err)
	}
	info := &vmInfoView{}
	if vmSupportsVirtio9p(p, info) {
		t.Fatal("default official build without virtio-9p must return false")
	}
	info.Spec.QEMUBuild = "11.2.0-pvm1"
	if !vmSupportsVirtio9p(p, info) {
		t.Fatal("stopped VM pinned to 11.2.0-pvm1 must return true")
	}
	info.Running = true
	info.RunningQEMU = &struct {
		ID      string `json:"id"`
		Source  string `json:"source"`
		Version string `json:"version"`
	}{ID: "official"}
	if vmSupportsVirtio9p(p, info) {
		t.Fatal("running VM started with official build must override spec pin and return false")
	}
}

func TestCapabilitiesIsOfflineAndValid(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "must-not-be-created")
	t.Setenv("PVM_HOME", dir)
	rc, out := captureStdout(t, func() int { return CmdCapabilities(nil) })
	if rc != 0 {
		t.Fatalf("capabilities rc = %d", rc)
	}
	var doc struct {
		Protocol     string         `json:"protocol"`
		JSONCommands []string       `json:"json_commands"`
		ExitCodes    map[string]int `json:"exit_codes"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("capabilities output is not JSON: %v\n%s", err, out)
	}
	if doc.Protocol != "pvm-agent/1" || len(doc.JSONCommands) == 0 || doc.ExitCodes["wait_timeout"] != 4 {
		t.Fatalf("unexpected capabilities: %+v", doc)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("capabilities must not create PVM_HOME: %v", err)
	}
}

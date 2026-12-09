package image

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestGPGCurlScriptInstallsMissingTools runs the script with stub tools:
// Debian's cloud images lack gpg, which the Xpra and VirtualGL scripts
// need right after it.
func TestGPGCurlScriptInstallsMissingTools(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is required")
	}
	for _, tc := range []struct {
		name    string
		present []string
		apt     bool
	}{
		{"both present", []string{"gpg", "curl"}, false},
		{"no gpg", []string{"curl"}, true},
		{"no curl", []string{"gpg"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin := t.TempDir()
			log := filepath.Join(t.TempDir(), "apt.log")
			stub := func(name, body string) {
				if err := os.WriteFile(filepath.Join(bin, name), []byte("#!"+bash+"\n"+body+"\n"), 0755); err != nil {
					t.Fatal(err)
				}
			}
			stub("apt-get", `echo "$*" >> "`+log+`"`)
			for _, p := range tc.present {
				stub(p, "exit 0")
			}
			cmd := exec.Command(bash, "-euo", "pipefail", "-c", gpgCurlScript)
			cmd.Env = []string{"PATH=" + bin}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("script failed: %v %s", err, out)
			}
			calls, _ := os.ReadFile(log)
			if !tc.apt {
				if len(calls) != 0 {
					t.Fatalf("apt-get ran although gpg and curl are there: %s", calls)
				}
				return
			}
			if !strings.Contains(string(calls), " update") || !strings.Contains(string(calls), "install -y --no-install-recommends gpg curl ca-certificates") {
				t.Fatalf("apt-get calls = %q", calls)
			}
		})
	}
	for name, s := range map[string]string{"XpraRepoScript": XpraRepoScript, "VirtualGLInstallScript": VirtualGLInstallScript} {
		if !strings.HasPrefix(s, gpgCurlScript) {
			t.Errorf("%s does not install gpg and curl first", name)
		}
	}
}

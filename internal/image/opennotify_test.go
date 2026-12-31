package image

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

func TestOpenNotifyScriptsParse(t *testing.T) {
	if bash, err := exec.LookPath("bash"); err == nil && runtime.GOOS != "windows" {
		for name, s := range map[string]string{
			"install":       OpenNotifyScript,
			"xdg-open":      xdgOpenGuard,
			"exo-open":      exoOpenGuard,
			"gio":           gioGuard,
		} {
			cmd := exec.Command(bash, "-n")
			cmd.Stdin = strings.NewReader(s)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("%s script: %v\n%s", name, err, out)
			}
		}
	}
	py := "python3"
	if runtime.GOOS == "windows" {
		py = "python"
	}
	if pyPath, err := exec.LookPath(py); err == nil {
		cmd := exec.Command(pyPath, "-c", "import sys; compile(sys.stdin.read(), 'open-notify', 'exec')")
		cmd.Stdin = strings.NewReader(openNotifyBin)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("open-notify python: %v\n%s", err, out)
		}
	}
	if !strings.Contains(xdgOpenGuard, `exec -a "$0" /usr/bin/xdg-open.real "$@"`) {
		t.Error("xdg-open guard must exec /usr/bin/xdg-open.real under its original name")
	}
	if !strings.Contains(OpenNotifyScript, "dpkg-divert --local --quiet --rename --divert /usr/bin/xdg-open.real --add /usr/bin/xdg-open") {
		t.Error("install script must divert /usr/bin/xdg-open to /usr/bin/xdg-open.real")
	}
	if !strings.Contains(gioGuard, `[ "${1:-}" = open ]`) {
		t.Error("gio wrapper must only notify when first arg is open")
	}
	if !strings.Contains(exoOpenGuard, `exec /usr/bin/exo-open "$@"`) {
		t.Error("exo-open wrapper must exec /usr/bin/exo-open")
	}
	if !strings.Contains(openNotifyBin, "SOCK_DGRAM") || !strings.Contains(openNotifyBin, "setblocking(False)") {
		t.Error("open-notify must use non-blocking AF_UNIX SOCK_DGRAM")
	}
}

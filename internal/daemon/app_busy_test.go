package daemon

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

func TestAppLaunchScriptsNotifyBusy(t *testing.T) {
	webRec := &appRecord{ID: "docs", Kind: "url", URL: "https://example.com"}
	web := webappLaunchScriptScaled(webRec, false, 96)
	for _, want := range []string{
		`pvm_sid="pvm-host-$$"`,
		`/usr/lib/pvm/open-notify new "$pvm_sid"`,
		`DESKTOP_STARTUP_ID="$pvm_sid" firefox --profile "$profile" --new-window`,
		`-E DESKTOP_STARTUP_ID="$pvm_sid"`,
		`/usr/lib/pvm/open-notify remove "$pvm_sid"`,
	} {
		if !strings.Contains(web, want) {
			t.Errorf("webappLaunchScriptScaled missing %q", want)
		}
	}
	if strings.Index(web, `open-notify remove "$pvm_sid"`) > strings.Index(web, "exit 1") {
		// Find exit 1 inside the no-window failure block specifically.
		if idx := strings.Index(web, `if [ -z "$win" ]; then`); idx < 0 || !strings.Contains(web[idx:], `open-notify remove "$pvm_sid"`) {
			t.Error("webappLaunchScriptScaled must call open-notify remove in failure branch before exit 1")
		}
	}

	appRec := &appRecord{ID: "gedit", Kind: "cmd", Argv: []string{"gedit"}}
	app := appLaunchScriptScaled(appRec, "", "", 2, "off", false, false, 1, 96)
	for _, want := range []string{
		`pvm_sid="pvm-host-$$"`,
		`/usr/lib/pvm/open-notify new "$pvm_sid"`,
		`[ -z "$chromium" ] && sid_env="-E DESKTOP_STARTUP_ID=$pvm_sid"`,
		`$sid_env`,
		`/usr/lib/pvm/open-notify remove "$pvm_sid"`,
	} {
		if !strings.Contains(app, want) {
			t.Errorf("appLaunchScriptScaled missing %q", want)
		}
	}
	if idx := strings.Index(app, `if [ -z "$win" ] && ! systemctl --user is-active`); idx < 0 || !strings.Contains(app[idx:], `open-notify remove "$pvm_sid"`) {
		t.Error("appLaunchScriptScaled must call open-notify remove in immediate failure branch before exit 1")
	}
	if n := len(appServerScript("skip", "off", true)); n >= 6144 {
		t.Errorf("appServerScript length %d exceeds 6 KB limit", n)
	}
}

func TestXpraBusyPython(t *testing.T) {
	py := "python3"
	if runtime.GOOS == "windows" {
		py = "python"
	}
	pyPath, err := exec.LookPath(py)
	if err != nil {
		t.Skipf("%s not found: %v", py, err)
	}
	if err := exec.Command(pyPath, "-c", "import sys").Run(); err != nil {
		t.Skipf("%s is not runnable: %v", pyPath, err)
	}
	cmd := exec.Command(pyPath, "-B", "test_xpra_busy.py")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("test_xpra_busy.py failed: %v\n%s", err, out)
	}
}

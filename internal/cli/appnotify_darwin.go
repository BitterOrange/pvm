//go:build darwin

package cli

import (
	"context"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"github.com/huangzheng2016/pvm/internal/paths"
)

func clientProcessAlive(pid int) bool {
	return pid > 0 && syscall.Kill(pid, 0) == nil
}

const jxaNotifyScript = `function run(argv) {
  const app = Application.currentApplication();
  app.includeStandardAdditions = true;
  app.displayNotification(argv[1] || "", { withTitle: argv[0] || "PVM" });
}`

const appleFocusClientScript = `on run argv
  set targetPid to (item 1 of argv) as integer
  set guestTitle to item 2 of argv
  tell application "System Events"
    set procs to (every process whose unix id is targetPid)
    if (count of procs) is 0 then return
    set p to item 1 of procs
    set frontmost of p to true
    if guestTitle is not "" then
      repeat with w in (windows of p)
        try
          if (name of w) contains guestTitle then
            perform action "AXRaise" of w
            exit repeat
          end if
        end try
      end repeat
    end if
  end tell
end run`

type hostNotifier struct {
	bridge *notifyBridge
}

func newHostNotifier(_ *paths.Paths, bridge *notifyBridge) *hostNotifier {
	return &hostNotifier{bridge: bridge}
}

func (n *hostNotifier) Show(item notifyItem) error {
	if tn, err := exec.LookPath("terminal-notifier"); err == nil && n.bridge != nil && item.ID > 0 {
		go func() {
			out, err := exec.Command(tn, "-title", item.Title, "-message", item.Body).CombinedOutput()
			if err == nil && len(out) >= 0 {
				if ev, ok := n.bridge.activate(item.ID, item.App); ok {
					focusDarwinClientWindow(n.bridge.clientPID, n.bridge.vmName, ev.Title, firstNonEmpty(ev.App, item.App))
				}
			}
		}()
		return nil
	}
	return exec.Command("/usr/bin/osascript", "-l", "JavaScript", "-e", jxaNotifyScript, item.Title, item.Body).Run()
}

func focusDarwinClientWindow(clientPID int, _ string, guestTitle, _ string) {
	if clientPID <= 0 {
		return
	}
	_ = exec.Command("/usr/bin/osascript", "-e", appleFocusClientScript, strconv.Itoa(clientPID), guestTitle).Run()
}

func (*hostNotifier) Close() {}

func cmdAppToastActivate(_ *paths.Paths, _ []string) int { return 0 }

// NotifyDesktopUpdateReady displays a best-effort macOS notification for a
// verified, downloaded PVM Desktop update.
func NotifyDesktopUpdateReady(_, title, body string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", jxaNotifyScript, title, body).Run()
}

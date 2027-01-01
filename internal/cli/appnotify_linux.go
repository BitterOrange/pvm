//go:build linux

package cli

import (
	"bytes"
	"context"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/huangzheng2016/pvm/internal/paths"
)

func clientProcessAlive(pid int) bool {
	return pid > 0 && syscall.Kill(pid, 0) == nil
}

type hostNotifier struct {
	bridge    *notifyBridge
	actionOK  bool
	checkOnce sync.Once
	sem       chan struct{}
}

func newHostNotifier(_ *paths.Paths, bridge *notifyBridge) *hostNotifier {
	return &hostNotifier{
		bridge: bridge,
		sem:    make(chan struct{}, 16),
	}
}

func (n *hostNotifier) supportsAction() bool {
	n.checkOnce.Do(func() {
		path, err := exec.LookPath("notify-send")
		if err != nil {
			return
		}
		out, err := exec.Command(path, "--help").CombinedOutput()
		if err == nil && bytes.Contains(out, []byte("--action")) {
			n.actionOK = true
		}
	})
	return n.actionOK
}

func (n *hostNotifier) Show(item notifyItem) error {
	if path, err := exec.LookPath("notify-send"); err == nil {
		if n.supportsAction() && n.bridge != nil && item.ID > 0 {
			select {
			case n.sem <- struct{}{}:
				go func() {
					defer func() { <-n.sem }()
					out, err := exec.Command(path, "--app-name=PVM", "--action=default=Open", "--", item.Title, item.Body).Output()
					if err == nil && strings.TrimSpace(string(out)) == "default" {
						if ev, ok := n.bridge.activate(item.ID, item.App); ok {
							focusLinuxClientWindow(n.bridge.clientPID, n.bridge.vmName, ev.Title, firstNonEmpty(ev.App, item.App))
						}
					}
				}()
				return nil
			default:
			}
		}
		return exec.Command(path, "--app-name=PVM", "--", item.Title, item.Body).Run()
	}
	return exec.Command(
		"gdbus", "call", "--session",
		"--dest", "org.freedesktop.Notifications",
		"--object-path", "/org/freedesktop/Notifications",
		"--method", "org.freedesktop.Notifications.Notify",
		"PVM", "0", "", item.Title, item.Body, "[]", "{}", "-1",
	).Run()
}

func focusLinuxClientWindow(clientPID int, vmName, guestTitle, appName string) {
	if clientPID <= 0 {
		return
	}
	wmctrlPath, err := exec.LookPath("wmctrl")
	if err != nil {
		return
	}
	out, err := exec.Command(wmctrlPath, "-lpx").Output()
	if err != nil {
		return
	}
	target := pickBestLinuxClientXID(string(out), clientPID, vmName, guestTitle, appName)
	if target == "" {
		return
	}
	_ = exec.Command(wmctrlPath, "-i", "-a", target).Run()
	if xdotoolPath, err := exec.LookPath("xdotool"); err == nil {
		_ = exec.Command(xdotoolPath, "windowactivate", target).Run()
	}
}

func pickBestLinuxClientXID(wmctrlOut string, clientPID int, vmName, guestTitle, appName string) string {
	wantExact := ""
	if guestTitle != "" {
		wantExact = strings.ToLower(guestTitle + " [" + vmName + "]")
	}
	wantGuest := strings.ToLower(guestTitle)
	wantApp := strings.ToLower(appName)
	suffix := strings.ToLower(" [" + vmName + "]")

	bestXID := ""
	bestScore := 0
	for _, line := range strings.Split(wmctrlOut, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		pid, err := strconv.Atoi(fields[2])
		if err != nil || pid != clientPID {
			continue
		}
		title := strings.Join(fields[5:], " ")
		tl := strings.ToLower(title)
		score := 20
		switch {
		case wantExact != "" && (tl == wantExact || tl == wantGuest):
			score = 100
		case wantGuest != "" && strings.Contains(tl, wantGuest):
			score = 80
		case wantApp != "" && strings.Contains(tl, wantApp):
			score = 60
		case strings.HasSuffix(tl, suffix):
			score = 40
		}
		if score > bestScore {
			bestScore = score
			bestXID = fields[0]
		}
	}
	return bestXID
}

func (*hostNotifier) Close() {}

func cmdAppToastActivate(_ *paths.Paths, _ []string) int { return 0 }

// NotifyDesktopUpdateReady displays a best-effort Linux desktop notification
// for a verified, downloaded PVM Desktop update when notify-send is available.
func NotifyDesktopUpdateReady(_, title, body string) {
	path, err := exec.LookPath("notify-send")
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, path, "--app-name=PVM Desktop", "--", title, body).Run()
}

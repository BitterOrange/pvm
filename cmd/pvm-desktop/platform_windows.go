//go:build desktop && windows

package main

import (
	"os"
	"path/filepath"

	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	"github.com/wailsapp/wails/v2/pkg/runtime"
	syswin "golang.org/x/sys/windows"

	"github.com/huangzheng2016/pvm/internal/cli"
	"github.com/huangzheng2016/pvm/internal/desktop"
	"github.com/huangzheng2016/pvm/internal/paths"
)

func fatal(err error) {
	// a windowed program has no console to print to
	text, _ := syswin.UTF16PtrFromString(err.Error())
	title, _ := syswin.UTF16PtrFromString("PVM Desktop")
	syswin.MessageBox(0, text, title, syswin.MB_ICONERROR)
	os.Exit(1)
}

func platformEarly(args []string) (int, bool) {
	if len(args) > 0 && args[0] == "--toast-activate" {
		return cli.RunToastActivator(), true
	}
	return 0, false
}

// before any window: the taskbar groups by it (aumid.go)
func platformInit() { _ = setAppID() }

var mainCard *card

func platformOnStartup(exe string) {
	if mainCard != nil {
		mainCard.ensureFrame()
	}
	go func() {
		stampShortcuts(exe)
		desktop.SyncExplorerMenu(exe)
	}()
}

func newLinks() desktop.LinkSystem { return links{} }

func newCard() desktop.CardWindow {
	mainCard = &card{
		width:  minWidth,
		height: minHeight,
		minSize: func(w, h int) {
			if ctx := window.Load(); ctx != nil {
				runtime.WindowSetMinSize(*ctx, w, h)
			}
		},
	}
	return mainCard
}

func configureWindow(opts *options.App, launch bool, p *paths.Paths) {
	if launch {
		opts.WindowStartState = options.Minimised
	}
	// the page draws the title bar: the app menu, the tasks and the
	// window buttons in one row, as the design has it
	opts.Frameless = true
	messages := windows.DefaultMessages()
	messages.DownloadPage = "PVM Desktop needs the Microsoft Edge WebView2 Runtime, which is not installed. Press OK to open Microsoft's download page. Minimum version: "
	// what wails.Run returns after that dialog; main shows it
	messages.FailedToInstall = "Install the WebView2 Runtime, then open PVM Desktop again."
	opts.Windows = &windows.Options{
		Messages:            messages,
		WebviewUserDataPath: filepath.Join(p.Home, "desktop", "webview"),
	}
}

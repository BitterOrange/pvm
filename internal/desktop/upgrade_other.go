//go:build !windows

package desktop

import "github.com/huangzheng2016/pvm/internal/cli"

func detectInstallerKind() string {
	return cli.DetectDesktopInstaller()
}

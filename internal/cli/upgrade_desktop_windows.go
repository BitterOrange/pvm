//go:build windows

package cli

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows/registry"
)

func readHKCUString(subkey, value string) string {
	k, err := registry.OpenKey(registry.CURRENT_USER, subkey, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, err := k.GetStringValue(value)
	if err != nil {
		return ""
	}
	return v
}

func detectDesktopInstaller() string {
	exe, _ := os.Executable()
	if exe != "" {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
	}
	msiPvmHome := readHKCUString(`Software\pvm\msi`, "PvmHome")
	nsisUninstall := readHKCUString(`Software\Microsoft\Windows\CurrentVersion\Uninstall\pvm`, "UninstallString")
	return resolveWindowsInstallerKind(exe, msiPvmHome, nsisUninstall, func(p string) bool {
		_, err := os.Stat(p)
		return err == nil
	})
}

//go:build windows

package desktop

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

func TestExplorerLine(t *testing.T) {
	if got, want := explorerLine(`C:\Windows\explorer.exe`, `C:\work\a,b`), `"C:\Windows\explorer.exe" "C:\work\a,b"`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestTerminalArgv(t *testing.T) {
	got := terminalArgv(`C:\wt.exe`, `C:\src\a;calc`, []string{`C:\pvm\pvm.exe`, "ssh", "dev1", "echo a;b"})
	want := []string{`C:\wt.exe`, "-d", `C:\src\a\;calc`, `C:\pvm\pvm.exe`, "ssh", "dev1", `echo a\;b`}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := terminalArgv("wt.exe", "", []string{"pvm", "ssh"}); !slices.Equal(got, []string{"wt.exe", "pvm", "ssh"}) {
		t.Fatalf("got %q", got)
	}
}

func TestCommandLine(t *testing.T) {
	if got, want := commandLine("app", "dev1", "--", "say", `a "b" c`, ""), `pvm app dev1 -- say "a \"b\" c" ""`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	if got, want := commandLine("app", "dev1", "https://example.com/?a=1&b=2"), `pvm app dev1 "https://example.com/?a=1&b=2"`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	if got, want := commandLine("workspace", "create", "proj", "dev1", "--path", `C:\R&D\proj`), `pvm workspace create proj dev1 --path "C:\R&D\proj"`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	// a backslash before the closing quote would make it a literal one
	if got, want := commandLine("workspace", "create", "w", "dev1", "--path", `C:\my dir\`, "-y"), `pvm workspace create w dev1 --path "C:\my dir\\" -y`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	if got, want := commandLine("x", `a\\"b c\`, `C:\dir\`), `pvm x "a\\\\\"b c\\" C:\dir\`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestExplorerMenuVerbForLangID(t *testing.T) {
	cases := []struct {
		langID uint16
		want   string
	}{
		{0x0409, "Create or Open PVM Workspace"},
		{0x0804, "新建或打开 PVM 工作区"},
		{0x1004, "新建或打开 PVM 工作区"},
		{0x0404, "新增或開啟 PVM 工作區"},
		{0x0C04, "新增或開啟 PVM 工作區"},
		{0x0411, "Create or Open PVM Workspace"},
	}
	for _, tc := range cases {
		if got := explorerMenuVerbForLangID(tc.langID); got != tc.want {
			t.Errorf("explorerMenuVerbForLangID(0x%04x) = %q, want %q", tc.langID, got, tc.want)
		}
	}
}

func TestSetExplorerMenuPersistsChoice(t *testing.T) {
	base := fmt.Sprintf(`Software\pvm-test-%d`, time.Now().UnixNano())
	prevPrefs := pvmPrefsKey
	prevKeys := explorerMenuKeys
	prevMuiCache := muiCacheRootKey
	pvmPrefsKey = base + `\prefs`
	muiCacheRootKey = base + `\MuiCache`
	explorerMenuKeys = []string{
		base + `\Directory\shell\pvm.workspace`,
		base + `\Background\shell\pvm.workspace`,
	}
	t.Cleanup(func() {
		for _, k := range explorerMenuKeys {
			_ = registry.DeleteKey(registry.CURRENT_USER, k+`\command`)
			_ = registry.DeleteKey(registry.CURRENT_USER, k)
		}
		_ = registry.DeleteKey(registry.CURRENT_USER, base+`\MuiCache\2d6\52C64B7E`)
		_ = registry.DeleteKey(registry.CURRENT_USER, base+`\MuiCache\2d6`)
		_ = registry.DeleteKey(registry.CURRENT_USER, base+`\MuiCache`)
		_ = registry.DeleteKey(registry.CURRENT_USER, base+`\Directory\shell`)
		_ = registry.DeleteKey(registry.CURRENT_USER, base+`\Directory`)
		_ = registry.DeleteKey(registry.CURRENT_USER, base+`\Background\shell`)
		_ = registry.DeleteKey(registry.CURRENT_USER, base+`\Background`)
		_ = registry.DeleteKey(registry.CURRENT_USER, pvmPrefsKey)
		_ = registry.DeleteKey(registry.CURRENT_USER, base)
		pvmPrefsKey = prevPrefs
		explorerMenuKeys = prevKeys
		muiCacheRootKey = prevMuiCache
	})

	// Disabled by default: SyncExplorerMenu must be a no-op.
	SyncExplorerMenu(`C:\does-not-exist\pvm-desktop.exe`)
	if on, err := explorerMenu(); err != nil || on {
		t.Fatalf("explorerMenu when disabled after SyncExplorerMenu = %v, %v", on, err)
	}

	if err := setExplorerMenu(true); err != nil {
		t.Fatalf("enable: %v", err)
	}
	if on, err := explorerMenu(); err != nil || !on {
		t.Fatalf("explorerMenu after enable = %v, %v", on, err)
	}
	wantVerb := currentExplorerMenuVerb()
	for _, keyPath := range explorerMenuKeys {
		mk, err := registry.OpenKey(registry.CURRENT_USER, keyPath, registry.QUERY_VALUE)
		if err != nil {
			t.Fatalf("open menu key %s: %v", keyPath, err)
		}
		def, _, err := mk.GetStringValue("")
		mui, _, muiErr := mk.GetStringValue("MUIVerb")
		mk.Close()
		if err != nil || def != wantVerb {
			t.Fatalf("%s (Default) = %q, %v; want %q", keyPath, def, err, wantVerb)
		}
		if muiErr != nil || mui == "" {
			t.Fatalf("%s MUIVerb = %q, %v; want non-empty", keyPath, mui, muiErr)
		}
	}

	// Simulate stale label and cached MuiCache entries, then verify SyncExplorerMenu refreshes/purges them.
	testExe := `C:\does-not-exist\pvm-desktop.exe`
	cacheSub := muiCacheRootKey + `\2d6\52C64B7E`
	ck, _, err := registry.CreateKey(registry.CURRENT_USER, cacheSub, registry.SET_VALUE)
	if err != nil {
		t.Fatalf("create test MuiCache key: %v", err)
	}
	_ = ck.SetStringValue(fmt.Sprintf(`@"%s",-101`, testExe), "Create or Open PVM Workspace")
	_ = ck.SetStringValue(fmt.Sprintf(`@"%s",-102`, testExe), "Create or Open PVM Workspace")
	_ = ck.SetStringValue(`@"C:\other\app.exe",-101`, "Keep Me")
	ck.Close()

	for _, keyPath := range explorerMenuKeys {
		mk, err := registry.OpenKey(registry.CURRENT_USER, keyPath, registry.SET_VALUE)
		if err != nil {
			t.Fatalf("open menu key for stale write %s: %v", keyPath, err)
		}
		_ = mk.SetStringValue("", "Create PVM workspace")
		_ = mk.SetStringValue("MUIVerb", "Create PVM workspace")
		mk.Close()
	}
	SyncExplorerMenu(testExe)
	for _, keyPath := range explorerMenuKeys {
		mk, err := registry.OpenKey(registry.CURRENT_USER, keyPath, registry.QUERY_VALUE)
		if err != nil {
			t.Fatalf("open menu key after sync %s: %v", keyPath, err)
		}
		def, _, err := mk.GetStringValue("")
		mui, _, muiErr := mk.GetStringValue("MUIVerb")
		mk.Close()
		if err != nil || def != wantVerb {
			t.Fatalf("%s (Default) after sync = %q, %v; want %q", keyPath, def, err, wantVerb)
		}
		if muiErr != nil || mui != wantVerb {
			t.Fatalf("%s MUIVerb after sync = %q, %v; want %q", keyPath, mui, muiErr, wantVerb)
		}
	}
	ck, err = registry.OpenKey(registry.CURRENT_USER, cacheSub, registry.QUERY_VALUE)
	if err != nil {
		t.Fatalf("open test MuiCache key: %v", err)
	}
	for _, stale := range []string{fmt.Sprintf(`@"%s",-101`, testExe), fmt.Sprintf(`@"%s",-102`, testExe)} {
		if _, _, err := ck.GetStringValue(stale); err == nil {
			t.Errorf("stale MuiCache value %s was not purged", stale)
		}
	}
	if got, _, err := ck.GetStringValue(`@"C:\other\app.exe",-101`); err != nil || got != "Keep Me" {
		t.Errorf("unrelated MuiCache value = %q, %v; want %q", got, err, "Keep Me")
	}
	ck.Close()

	k, err := registry.OpenKey(registry.CURRENT_USER, pvmPrefsKey, registry.QUERY_VALUE)
	if err != nil {
		t.Fatalf("open prefs key: %v", err)
	}
	got, _, err := k.GetStringValue(explorerMenuPrefValue)
	k.Close()
	if err != nil || got != "1" {
		t.Fatalf("pref after enable = %q, %v; want \"1\"", got, err)
	}

	if err := setExplorerMenu(false); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if on, err := explorerMenu(); err != nil || on {
		t.Fatalf("explorerMenu after disable = %v, %v", on, err)
	}
	k, err = registry.OpenKey(registry.CURRENT_USER, pvmPrefsKey, registry.QUERY_VALUE)
	if err != nil {
		t.Fatalf("open prefs key after disable: %v", err)
	}
	got, _, err = k.GetStringValue(explorerMenuPrefValue)
	k.Close()
	if err != nil || got != "0" {
		t.Fatalf("pref after disable = %q, %v; want \"0\"", got, err)
	}
}

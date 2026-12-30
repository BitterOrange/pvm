//go:build windows

package p9d

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWindowsJunctionAndReservedNames(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{root, outside} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "nonempty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "nonempty", "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	c, _ := startTestServer(t, root, Options{})
	c.version(MaxMSize, "9P2000.L")
	c.attach(1)

	// Junction creation and containment checks.
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(root, "junc"), outside).CombinedOutput(); err != nil {
		t.Skipf("mklink /J: %v: %s", err, out)
	}
	if n := c.walk(1, 2, "junc"); n != 1 {
		t.Fatalf("walk junc returned %d qids", n)
	}
	// Readlink hides junction target.
	var rlP [4]byte
	binary.LittleEndian.PutUint32(rlP[:], 2)
	if got := c.expectErr(msgTreadlink, rlP[:]); got != eAcces {
		t.Fatalf("readlink junction errno = %d, want %d", got, eAcces)
	}
	// Walking through junction to outside fails: partial walk from root returns
	// only 1 qid (for "junc") without binding fid 3; direct step returns Rlerror.
	if n := c.walk(1, 3, "junc", "secret.txt"); n != 1 {
		t.Fatalf("partial walk through junction returned %d qids, want 1", n)
	}
	var gaP [12]byte
	binary.LittleEndian.PutUint32(gaP[0:4], 3)
	if got := c.expectErr(msgTgetattr, gaP[:]); got != eBadF {
		t.Fatalf("getattr on unbound fid 3 errno = %d, want %d", got, eBadF)
	}
	c.expectErr(msgTwalk, encodeWalkReq(2, 3, "secret.txt"))
	// Creating through junction fails.
	var lcP []byte
	lcP = binary.LittleEndian.AppendUint32(lcP, 2)
	lcP = appendStr(lcP, "pwn.txt")
	lcP = binary.LittleEndian.AppendUint32(lcP, p9DotlRdwr)
	lcP = binary.LittleEndian.AppendUint32(lcP, 0o644)
	lcP = binary.LittleEndian.AppendUint32(lcP, 1000)
	c.expectErr(msgTlcreate, lcP)
	if _, err := os.Stat(filepath.Join(outside, "pwn.txt")); err == nil {
		t.Fatalf("file escaped through junction into outside")
	}

	// NTFS ADS and Win32 reserved device names blocked.
	for _, bad := range []string{"file:stream", "CON", "NUL.txt", "COM1", "LPT9.log", "trail.", "trail "} {
		var p []byte
		p = binary.LittleEndian.AppendUint32(p, 1)
		p = appendStr(p, bad)
		p = binary.LittleEndian.AppendUint32(p, p9DotlRdwr)
		p = binary.LittleEndian.AppendUint32(p, 0o644)
		p = binary.LittleEndian.AppendUint32(p, 1000)
		if got := c.expectErr(msgTlcreate, p); got != eAcces {
			t.Errorf("create %q errno = %d, want %d", bad, got, eAcces)
		}
	}

	// ERROR_DIR_NOT_EMPTY -> ENOTEMPTY.
	var ulP []byte
	ulP = binary.LittleEndian.AppendUint32(ulP, 1)
	ulP = appendStr(ulP, "nonempty")
	ulP = binary.LittleEndian.AppendUint32(ulP, atRemoveDir)
	if got := c.expectErr(msgTunlinkat, ulP); got != eNotEmpty {
		t.Errorf("unlinkat nonempty errno = %d, want %d", got, eNotEmpty)
	}

	// ERROR_ALREADY_EXISTS -> EEXIST.
	var mkP []byte
	mkP = binary.LittleEndian.AppendUint32(mkP, 1)
	mkP = appendStr(mkP, "nonempty")
	mkP = binary.LittleEndian.AppendUint32(mkP, 0o755)
	mkP = binary.LittleEndian.AppendUint32(mkP, 1000)
	if got := c.expectErr(msgTmkdir, mkP); got != eExist {
		t.Errorf("mkdir existing errno = %d, want %d", got, eExist)
	}
}

package p9d

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/workspace"
)

type testClient struct {
	t    *testing.T
	conn net.Conn
	tag  uint16
}

func startTestServer(t *testing.T, root string, opts Options) (*testClient, func()) {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, serverConn, root, opts)
	}()
	c := &testClient{t: t, conn: clientConn}
	cleanup := func() {
		_ = clientConn.Close()
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Serve returned error: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("Serve did not exit within 5s")
		}
	}
	t.Cleanup(cleanup)
	return c, cleanup
}

func (c *testClient) rpc(typ uint8, payload []byte) (uint8, []byte) {
	c.t.Helper()
	c.tag++
	tag := c.tag
	frame := buildFrame(typ, tag, payload)
	if _, err := c.conn.Write(frame); err != nil {
		c.t.Fatalf("write type=%d tag=%d: %v", typ, tag, err)
	}
	var hdr [headerSize]byte
	if _, err := io.ReadFull(c.conn, hdr[:]); err != nil {
		c.t.Fatalf("read header for type=%d tag=%d: %v", typ, tag, err)
	}
	size := binary.LittleEndian.Uint32(hdr[0:4])
	rtyp := hdr[4]
	rtag := binary.LittleEndian.Uint16(hdr[5:7])
	if rtag != tag {
		c.t.Fatalf("mismatched tag: got %d, want %d (type=%d)", rtag, tag, rtyp)
	}
	if size < headerSize {
		c.t.Fatalf("invalid reply size %d", size)
	}
	body := make([]byte, size-headerSize)
	if len(body) > 0 {
		if _, err := io.ReadFull(c.conn, body); err != nil {
			c.t.Fatalf("read body: %v", err)
		}
	}
	return rtyp, body
}

func (c *testClient) expectOK(typ uint8, payload []byte, wantTyp uint8) []byte {
	c.t.Helper()
	gotTyp, body := c.rpc(typ, payload)
	if gotTyp == msgRlerror && len(body) == 4 {
		c.t.Fatalf("op %d got Rlerror(%d), want %d", typ, binary.LittleEndian.Uint32(body), wantTyp)
	}
	if gotTyp != wantTyp {
		c.t.Fatalf("op %d got type %d, want %d", typ, gotTyp, wantTyp)
	}
	return body
}

func (c *testClient) expectErr(typ uint8, payload []byte) uint32 {
	c.t.Helper()
	gotTyp, body := c.rpc(typ, payload)
	if gotTyp != msgRlerror || len(body) != 4 {
		c.t.Fatalf("op %d got type %d len %d, want Rlerror", typ, gotTyp, len(body))
	}
	return binary.LittleEndian.Uint32(body)
}

func (c *testClient) version(msize uint32, ver string) (uint32, string) {
	var p []byte
	p = binary.LittleEndian.AppendUint32(p, msize)
	p = appendStr(p, ver)
	body := c.expectOK(msgTversion, p, msgRversion)
	d := newDec(body)
	return d.u32(), d.str()
}

func (c *testClient) attach(fid uint32) qid {
	var p []byte
	p = binary.LittleEndian.AppendUint32(p, fid)
	p = binary.LittleEndian.AppendUint32(p, 0xffffffff)
	p = appendStr(p, "root")
	p = appendStr(p, "")
	p = binary.LittleEndian.AppendUint32(p, 0)
	body := c.expectOK(msgTattach, p, msgRattach)
	if len(body) != 13 {
		c.t.Fatalf("Rattach len = %d, want 13", len(body))
	}
	return qid{typ: body[0], version: binary.LittleEndian.Uint32(body[1:5]), path: binary.LittleEndian.Uint64(body[5:13])}
}

func encodeWalkReq(fid, newfid uint32, names ...string) []byte {
	var p []byte
	p = binary.LittleEndian.AppendUint32(p, fid)
	p = binary.LittleEndian.AppendUint32(p, newfid)
	p = binary.LittleEndian.AppendUint16(p, uint16(len(names)))
	for _, n := range names {
		p = appendStr(p, n)
	}
	return p
}

func (c *testClient) walk(fid, newfid uint32, names ...string) int {
	body := c.expectOK(msgTwalk, encodeWalkReq(fid, newfid, names...), msgRwalk)
	return int(binary.LittleEndian.Uint16(body[0:2]))
}

func (c *testClient) lopen(fid, flags uint32) (qid, uint32) {
	var p []byte
	p = binary.LittleEndian.AppendUint32(p, fid)
	p = binary.LittleEndian.AppendUint32(p, flags)
	body := c.expectOK(msgTlopen, p, msgRlopen)
	return qid{typ: body[0], version: binary.LittleEndian.Uint32(body[1:5]), path: binary.LittleEndian.Uint64(body[5:13])},
		binary.LittleEndian.Uint32(body[13:17])
}

func (c *testClient) lcreate(dfid uint32, name string, flags, mode uint32) (qid, uint32) {
	var p []byte
	p = binary.LittleEndian.AppendUint32(p, dfid)
	p = appendStr(p, name)
	p = binary.LittleEndian.AppendUint32(p, flags)
	p = binary.LittleEndian.AppendUint32(p, mode)
	p = binary.LittleEndian.AppendUint32(p, 1000)
	body := c.expectOK(msgTlcreate, p, msgRlcreate)
	return qid{typ: body[0], version: binary.LittleEndian.Uint32(body[1:5]), path: binary.LittleEndian.Uint64(body[5:13])},
		binary.LittleEndian.Uint32(body[13:17])
}

func (c *testClient) read(fid uint32, off uint64, count uint32) []byte {
	var p []byte
	p = binary.LittleEndian.AppendUint32(p, fid)
	p = binary.LittleEndian.AppendUint64(p, off)
	p = binary.LittleEndian.AppendUint32(p, count)
	body := c.expectOK(msgTread, p, msgRread)
	n := binary.LittleEndian.Uint32(body[0:4])
	return body[4 : 4+n]
}

func (c *testClient) write(fid uint32, off uint64, data []byte) uint32 {
	var p []byte
	p = binary.LittleEndian.AppendUint32(p, fid)
	p = binary.LittleEndian.AppendUint64(p, off)
	p = binary.LittleEndian.AppendUint32(p, uint32(len(data)))
	p = append(p, data...)
	body := c.expectOK(msgTwrite, p, msgRwrite)
	return binary.LittleEndian.Uint32(body[0:4])
}

type getattrResp struct {
	valid   uint64
	qid     qid
	mode    uint32
	uid     uint32
	gid     uint32
	nlink   uint64
	size    uint64
	blksize uint64
	blocks  uint64
}

func (c *testClient) getattr(fid uint32) getattrResp {
	var p []byte
	p = binary.LittleEndian.AppendUint32(p, fid)
	p = binary.LittleEndian.AppendUint64(p, p9GetattrBasic)
	body := c.expectOK(msgTgetattr, p, msgRgetattr)
	if len(body) != 153 {
		c.t.Fatalf("Rgetattr body len = %d, want 153", len(body))
	}
	return getattrResp{
		valid:   binary.LittleEndian.Uint64(body[0:8]),
		qid:     qid{typ: body[8], version: binary.LittleEndian.Uint32(body[9:13]), path: binary.LittleEndian.Uint64(body[13:21])},
		mode:    binary.LittleEndian.Uint32(body[21:25]),
		uid:     binary.LittleEndian.Uint32(body[25:29]),
		gid:     binary.LittleEndian.Uint32(body[29:33]),
		nlink:   binary.LittleEndian.Uint64(body[33:41]),
		size:    binary.LittleEndian.Uint64(body[49:57]),
		blksize: binary.LittleEndian.Uint64(body[57:65]),
		blocks:  binary.LittleEndian.Uint64(body[65:73]),
	}
}

func (c *testClient) setattr(fid, valid, mode uint32, size uint64, atimeSec, mtimeSec uint64) {
	var p []byte
	p = binary.LittleEndian.AppendUint32(p, fid)
	p = binary.LittleEndian.AppendUint32(p, valid)
	p = binary.LittleEndian.AppendUint32(p, mode)
	p = binary.LittleEndian.AppendUint32(p, 1000)
	p = binary.LittleEndian.AppendUint32(p, 1000)
	p = binary.LittleEndian.AppendUint64(p, size)
	p = binary.LittleEndian.AppendUint64(p, atimeSec)
	p = binary.LittleEndian.AppendUint64(p, 0)
	p = binary.LittleEndian.AppendUint64(p, mtimeSec)
	p = binary.LittleEndian.AppendUint64(p, 0)
	c.expectOK(msgTsetattr, p, msgRsetattr)
}

func (c *testClient) clunk(fid uint32) {
	var p [4]byte
	binary.LittleEndian.PutUint32(p[:], fid)
	c.expectOK(msgTclunk, p[:], msgRclunk)
}

func (c *testClient) readdirAll(fid uint32) []string {
	var names []string
	var off uint64
	for {
		var p []byte
		p = binary.LittleEndian.AppendUint32(p, fid)
		p = binary.LittleEndian.AppendUint64(p, off)
		p = binary.LittleEndian.AppendUint32(p, 64) // small count to exercise pagination
		body := c.expectOK(msgTreaddir, p, msgRreaddir)
		cnt := int(binary.LittleEndian.Uint32(body[0:4]))
		if cnt == 0 {
			break
		}
		d := newDec(body[4 : 4+cnt])
		for d.off < len(d.b) {
			_ = d.bytes(13) // qid
			nextOff := d.u64()
			_ = d.u8() // dtype
			name := d.str()
			if d.err != nil {
				c.t.Fatalf("decode dirent: %v", d.err)
			}
			names = append(names, name)
			off = nextOff
		}
	}
	return names
}

func TestIsDaemonMount(t *testing.T) {
	cases := []struct {
		ws   *workspace.Workspace
		want bool
	}{
		{nil, false},
		{&workspace.Workspace{Mode: workspace.ModeSync, Transport: workspace.Transport9pStream}, false},
		{&workspace.Workspace{Mode: workspace.ModeMount, Transport: workspace.Transport9p}, false},
		{&workspace.Workspace{Mode: workspace.ModeMount, Transport: workspace.Transport9pStream}, true},
		{&workspace.Workspace{Mode: workspace.ModeMount, Transport: workspace.TransportSFTP}, true},
	}
	for _, tc := range cases {
		if got := workspace.IsDaemonMount(tc.ws); got != tc.want {
			t.Errorf("IsDaemonMount(%+v) = %v, want %v", tc.ws, got, tc.want)
		}
	}
}

func TestVersionAndCoreOpcodes(t *testing.T) {
	root := t.TempDir()
	var attached atomic.Int32
	derive := true
	c, _ := startTestServer(t, root, Options{
		DeriveModes: &derive,
		OnAttached:  func() { attached.Add(1) },
	})

	// Negotiation clamps msize.
	if ms, ver := c.version(1<<20, "9P2000.L"); ms != MaxMSize || ver != "9P2000.L" {
		t.Fatalf("version high = (%d, %q)", ms, ver)
	}
	if ms, ver := c.version(1024, "9P2000.u"); ms != minMSize || ver != "unknown" {
		t.Fatalf("version low/unknown = (%d, %q)", ms, ver)
	}
	c.version(MaxMSize, "9P2000.L")

	// Tauth unsupported.
	var authP []byte
	authP = binary.LittleEndian.AppendUint32(authP, 99)
	authP = appendStr(authP, "root")
	authP = appendStr(authP, "")
	authP = binary.LittleEndian.AppendUint32(authP, 0)
	if got := c.expectErr(msgTauth, authP); got != eOpNotSupp {
		t.Fatalf("Tauth errno = %d, want %d", got, eOpNotSupp)
	}

	// Tattach calls OnAttached once.
	q := c.attach(1)
	if q.typ != qtDir || q.path != 1 {
		t.Fatalf("root qid = %+v", q)
	}
	c.attach(2)
	if attached.Load() != 1 {
		t.Fatalf("OnAttached called %d times, want 1", attached.Load())
	}

	// Walk clone + mkdir + create + write (explicit offset even with O_APPEND) + read.
	if n := c.walk(1, 3); n != 0 {
		t.Fatalf("clone walk returned %d qids", n)
	}
	var mkP []byte
	mkP = binary.LittleEndian.AppendUint32(mkP, 3)
	mkP = appendStr(mkP, "dir")
	mkP = binary.LittleEndian.AppendUint32(mkP, 0o755)
	mkP = binary.LittleEndian.AppendUint32(mkP, 1000)
	c.expectOK(msgTmkdir, mkP, msgRmkdir)

	// Partial walk: step 0 error -> Rlerror; step 1 error -> Rwalk(1).
	if got := c.expectErr(msgTwalk, encodeWalkReq(1, 4, "missing")); got != eNoEnt {
		t.Fatalf("walk missing errno = %d, want %d", got, eNoEnt)
	}
	if n := c.walk(1, 4, "dir", "missing"); n != 1 {
		t.Fatalf("partial walk returned %d qids, want 1", n)
	}
	// fid 4 must NOT be bound after partial walk.
	var gaP [12]byte
	binary.LittleEndian.PutUint32(gaP[0:4], 4)
	if got := c.expectErr(msgTgetattr, gaP[:]); got != eBadF {
		t.Fatalf("getattr on unbound fid errno = %d, want %d", got, eBadF)
	}

	// Walk ".." clamped at root.
	if n := c.walk(1, 5, "dir", "..", ".."); n != 3 {
		t.Fatalf("walk .. returned %d qids, want 3", n)
	}
	if got := c.getattr(5); got.qid.path != 1 {
		t.Fatalf(".. escaped root: qid = %+v", got.qid)
	}

	// Tlcreate + write with O_APPEND flag (must still write at explicit offset).
	c.walk(1, 6, "dir")
	c.lcreate(6, "hello.txt", p9DotlRdwr|p9DotlAppend, 0o644)
	if n := c.write(6, 0, []byte("hello world")); n != 11 {
		t.Fatalf("write returned %d", n)
	}
	if n := c.write(6, 6, []byte("9p200")); n != 5 {
		t.Fatalf("write at offset 6 returned %d", n)
	}
	if got := string(c.read(6, 0, 64)); got != "hello 9p200" {
		t.Fatalf("read back = %q, want %q", got, "hello 9p200")
	}
	if got := c.read(6, 100, 64); len(got) != 0 {
		t.Fatalf("read past EOF = %q", got)
	}

	// Tfsync
	var fsP [4]byte
	binary.LittleEndian.PutUint32(fsP[:], 6)
	c.expectOK(msgTfsync, fsP[:], msgRfsync)

	// Tsetattr truncate + mtime + uid/gid silent accept.
	ts := uint64(time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC).Unix())
	c.setattr(6, p9AttrSize|p9AttrAtime|p9AttrAtimeSet|p9AttrMtime|p9AttrMtimeSet|p9AttrUID|p9AttrGID, 0, 5, ts, ts)
	ga := c.getattr(6)
	if ga.size != 5 || ga.uid != 1000 || ga.gid != 1000 || ga.valid != p9GetattrBasic {
		t.Fatalf("getattr after setattr = %+v", ga)
	}

	// Treaddir pagination.
	c.walk(1, 7, "dir")
	c.lopen(7, p9DotlRdonly|p9DotlDirectory)
	names := c.readdirAll(7)
	for _, want := range []string{".", "..", "hello.txt"} {
		if !slices.Contains(names, want) {
			t.Fatalf("readdir = %v, missing %q", names, want)
		}
	}

	// Trename updates live FID 6.
	var rnP []byte
	rnP = binary.LittleEndian.AppendUint32(rnP, 6)
	rnP = binary.LittleEndian.AppendUint32(rnP, 1)
	rnP = appendStr(rnP, "renamed.txt")
	c.expectOK(msgTrename, rnP, msgRrename)
	if got := string(c.read(6, 0, 64)); got != "hello" {
		t.Fatalf("read after rename = %q", got)
	}
	if ga := c.getattr(6); ga.size != 5 {
		t.Fatalf("getattr after rename = %+v", ga)
	}

	// Trenameat.
	var rnaP []byte
	rnaP = binary.LittleEndian.AppendUint32(rnaP, 1)
	rnaP = appendStr(rnaP, "renamed.txt")
	rnaP = binary.LittleEndian.AppendUint32(rnaP, 1)
	rnaP = appendStr(rnaP, "moved.txt")
	c.expectOK(msgTrenameat, rnaP, msgRrenameat)
	if _, err := os.Stat(filepath.Join(root, "moved.txt")); err != nil {
		t.Fatalf("moved.txt missing on host: %v", err)
	}
	c.clunk(6)

	// Tunlinkat wrong flag checks.
	var ulP []byte
	ulP = binary.LittleEndian.AppendUint32(ulP, 1)
	ulP = appendStr(ulP, "dir")
	ulP = binary.LittleEndian.AppendUint32(ulP, 0)
	if got := c.expectErr(msgTunlinkat, ulP); got != eIsDir {
		t.Fatalf("unlinkat dir without AT_REMOVEDIR = %d, want %d", got, eIsDir)
	}
	ulP = nil
	ulP = binary.LittleEndian.AppendUint32(ulP, 1)
	ulP = appendStr(ulP, "moved.txt")
	ulP = binary.LittleEndian.AppendUint32(ulP, atRemoveDir)
	if got := c.expectErr(msgTunlinkat, ulP); got != eNotDir {
		t.Fatalf("unlinkat file with AT_REMOVEDIR = %d, want %d", got, eNotDir)
	}

	// Tremove on file.
	c.walk(1, 8, "moved.txt")
	var rmP [4]byte
	binary.LittleEndian.PutUint32(rmP[:], 8)
	c.expectOK(msgTremove, rmP[:], msgRremove)
	if _, err := os.Stat(filepath.Join(root, "moved.txt")); !os.IsNotExist(err) {
		t.Fatalf("moved.txt still exists after Tremove")
	}

	// Tlock & Tgetlock.
	var lkP []byte
	lkP = binary.LittleEndian.AppendUint32(lkP, 1)
	lkP = append(lkP, 0)
	lkP = binary.LittleEndian.AppendUint32(lkP, 0)
	lkP = binary.LittleEndian.AppendUint64(lkP, 0)
	lkP = binary.LittleEndian.AppendUint64(lkP, 10)
	lkP = binary.LittleEndian.AppendUint32(lkP, 42)
	lkP = appendStr(lkP, "guest")
	if got := c.expectOK(msgTlock, lkP, msgRlock); len(got) != 1 || got[0] != p9LockSuccess {
		t.Fatalf("Rlock = %v", got)
	}
	var glP []byte
	glP = binary.LittleEndian.AppendUint32(glP, 1)
	glP = append(glP, 0)
	glP = binary.LittleEndian.AppendUint64(glP, 0)
	glP = binary.LittleEndian.AppendUint64(glP, 10)
	glP = binary.LittleEndian.AppendUint32(glP, 42)
	glP = appendStr(glP, "guest")
	if got := c.expectOK(msgTgetlock, glP, msgRgetlock); len(got) < 1 || got[0] != p9LockTypeUnlck {
		t.Fatalf("Rgetlock = %v", got)
	}

	// Tmknod / Txattrwalk / Txattrcreate.
	var mnP []byte
	mnP = binary.LittleEndian.AppendUint32(mnP, 1)
	mnP = appendStr(mnP, "dev")
	mnP = binary.LittleEndian.AppendUint32(mnP, 0o600)
	mnP = binary.LittleEndian.AppendUint32(mnP, 1)
	mnP = binary.LittleEndian.AppendUint32(mnP, 3)
	mnP = binary.LittleEndian.AppendUint32(mnP, 0)
	if got := c.expectErr(msgTmknod, mnP); got != ePerm {
		t.Fatalf("Tmknod errno = %d, want %d", got, ePerm)
	}
	var xwP []byte
	xwP = binary.LittleEndian.AppendUint32(xwP, 1)
	xwP = binary.LittleEndian.AppendUint32(xwP, 9)
	xwP = appendStr(xwP, "user.test")
	if got := c.expectErr(msgTxattrwalk, xwP); got != eOpNotSupp {
		t.Fatalf("Txattrwalk errno = %d, want %d", got, eOpNotSupp)
	}
	var xcP []byte
	xcP = binary.LittleEndian.AppendUint32(xcP, 1)
	xcP = appendStr(xcP, "user.test")
	xcP = binary.LittleEndian.AppendUint64(xcP, 4)
	xcP = binary.LittleEndian.AppendUint32(xcP, 0)
	if got := c.expectErr(msgTxattrcreate, xcP); got != eOpNotSupp {
		t.Fatalf("Txattrcreate errno = %d, want %d", got, eOpNotSupp)
	}

	// Tstatfs.
	var sfP [4]byte
	binary.LittleEndian.PutUint32(sfP[:], 1)
	sfBody := c.expectOK(msgTstatfs, sfP[:], msgRstatfs)
	if len(sfBody) != 60 || binary.LittleEndian.Uint32(sfBody[0:4]) != p9StatfsType || binary.LittleEndian.Uint32(sfBody[56:60]) != 255 {
		t.Fatalf("Rstatfs unexpected body len=%d type=%x namelen=%d", len(sfBody), binary.LittleEndian.Uint32(sfBody[0:4]), binary.LittleEndian.Uint32(sfBody[56:60]))
	}

	// Tflush for non-existent tag.
	var flP [2]byte
	binary.LittleEndian.PutUint16(flP[:], 9999)
	c.expectOK(msgTflush, flP[:], msgRflush)
}

func TestReadOnlyAndVCSMetaBlocked(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "config"), []byte("[core]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Writable server blocks .git/hooks and .git/config writes.
	c, _ := startTestServer(t, root, Options{})
	c.version(MaxMSize, "9P2000.L")
	c.attach(1)

	c.walk(1, 2, ".git", "hooks")
	var lcP []byte
	lcP = binary.LittleEndian.AppendUint32(lcP, 2)
	lcP = appendStr(lcP, "post-checkout")
	lcP = binary.LittleEndian.AppendUint32(lcP, p9DotlRdwr)
	lcP = binary.LittleEndian.AppendUint32(lcP, 0o755)
	lcP = binary.LittleEndian.AppendUint32(lcP, 1000)
	if got := c.expectErr(msgTlcreate, lcP); got != eAcces {
		t.Fatalf("create .git/hooks/post-checkout errno = %d, want %d", got, eAcces)
	}

	c.walk(1, 3, ".git", "config")
	var opP []byte
	opP = binary.LittleEndian.AppendUint32(opP, 3)
	opP = binary.LittleEndian.AppendUint32(opP, p9DotlWronly)
	if got := c.expectErr(msgTlopen, opP); got != eAcces {
		t.Fatalf("open .git/config W_ONLY errno = %d, want %d", got, eAcces)
	}
	// Reading .git/config is allowed.
	c.lopen(3, p9DotlRdonly)
	if got := string(c.read(3, 0, 64)); got != "[core]\n" {
		t.Fatalf("read .git/config = %q", got)
	}

	// Read-only server rejects writes with EROFS.
	rc, _ := startTestServer(t, root, Options{ReadOnly: true})
	rc.version(MaxMSize, "9P2000.L")
	rc.attach(1)
	rc.walk(1, 2, "file.txt")
	opP = nil
	opP = binary.LittleEndian.AppendUint32(opP, 2)
	opP = binary.LittleEndian.AppendUint32(opP, p9DotlRdwr)
	if got := rc.expectErr(msgTlopen, opP); got != eRofs {
		t.Fatalf("readonly Tlopen errno = %d, want %d", got, eRofs)
	}
}

func TestDeriveModesAndExecCacheInvalidation(t *testing.T) {
	root := t.TempDir()
	derive := true
	c, _ := startTestServer(t, root, Options{DeriveModes: &derive})
	c.version(MaxMSize, "9P2000.L")
	c.attach(1)

	// Start as plain text (0644).
	c.walk(1, 2)
	c.lcreate(2, "tool", p9DotlRdwr, 0o644)
	c.write(2, 0, []byte("plain"))
	if ga := c.getattr(2); ga.mode&0o777 != 0o644 {
		t.Fatalf("plain mode = %o, want 0644", ga.mode&0o777)
	}

	// Overwrite with shebang -> live cache invalidation flips to 0755.
	c.write(2, 0, []byte("#!/bin/sh\necho hi\n"))
	if ga := c.getattr(2); ga.mode&0o777 != 0o755 {
		t.Fatalf("shebang mode = %o, want 0755", ga.mode&0o777)
	}

	// Overwrite with ELF header -> 0755.
	c.write(2, 0, []byte("\x7fELF\x02\x01\x01\x00"))
	if ga := c.getattr(2); ga.mode&0o777 != 0o755 {
		t.Fatalf("ELF mode = %o, want 0755", ga.mode&0o777)
	}

	// Known non-executable extension with shebang stays 0644.
	c.walk(1, 3)
	c.lcreate(3, "notes.txt", p9DotlRdwr, 0o644)
	c.write(3, 0, []byte("#!/bin/sh\n"))
	if ga := c.getattr(3); ga.mode&0o777 != 0o644 {
		t.Fatalf("notes.txt mode = %o, want 0644", ga.mode&0o777)
	}
}

func TestSymlinkAndEscapeMove(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "target.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	c, _ := startTestServer(t, root, Options{})
	c.version(MaxMSize, "9P2000.L")
	c.attach(1)

	// Reject absolute or escaping symlinks.
	for _, tgt := range []string{"/etc/passwd", "../outside", "sub/../../outside"} {
		var p []byte
		p = binary.LittleEndian.AppendUint32(p, 1)
		p = appendStr(p, "badlink")
		p = appendStr(p, tgt)
		p = binary.LittleEndian.AppendUint32(p, 1000)
		if got := c.expectErr(msgTsymlink, p); got != eAcces {
			t.Fatalf("symlink %q errno = %d, want %d", tgt, got, eAcces)
		}
	}

	// Create valid relative symlink sub/ok -> ../target.txt.
	c.walk(1, 2, "sub")
	var slP []byte
	slP = binary.LittleEndian.AppendUint32(slP, 2)
	slP = appendStr(slP, "ok")
	slP = appendStr(slP, "../target.txt")
	slP = binary.LittleEndian.AppendUint32(slP, 1000)
	typ, body := c.rpc(msgTsymlink, slP)
	if typ == msgRlerror {
		t.Skipf("symlinks unavailable on this host: errno=%d", binary.LittleEndian.Uint32(body))
	}
	if typ != msgRsymlink {
		t.Fatalf("symlink reply type = %d, want %d", typ, msgRsymlink)
	}

	// Treadlink returns normalized relative target.
	c.walk(2, 3, "ok")
	var rlP [4]byte
	binary.LittleEndian.PutUint32(rlP[:], 3)
	rlBody := c.expectOK(msgTreadlink, rlP[:], msgRreadlink)
	if got := newDec(rlBody).str(); got != "../target.txt" {
		t.Fatalf("readlink = %q, want ../target.txt", got)
	}

	// O_NOFOLLOW fails with ELOOP.
	var opP []byte
	opP = binary.LittleEndian.AppendUint32(opP, 3)
	opP = binary.LittleEndian.AppendUint32(opP, p9DotlRdonly|p9DotlNofollow)
	if got := c.expectErr(msgTlopen, opP); got != eLoop {
		t.Fatalf("open symlink with O_NOFOLLOW errno = %d, want %d", got, eLoop)
	}

	// Moving sub/ok to root would make ../target.txt escape -> blocked.
	var rnP []byte
	rnP = binary.LittleEndian.AppendUint32(rnP, 3)
	rnP = binary.LittleEndian.AppendUint32(rnP, 1)
	rnP = appendStr(rnP, "escaped")
	if got := c.expectErr(msgTrename, rnP); got != eAcces {
		t.Fatalf("escape rename errno = %d, want %d", got, eAcces)
	}
}

func TestGetattrSeesUnflushedWriteSize(t *testing.T) {
	root := t.TempDir()
	c, _ := startTestServer(t, root, Options{})
	c.version(MaxMSize, "9P2000.L")
	c.attach(1)

	c.walk(1, 2)
	c.lcreate(2, "mmap.bin", p9DotlRdwr, 0o644)
	if n := c.write(2, 0, []byte("0123456789abcdef")); n != 16 {
		t.Fatalf("write = %d, want 16", n)
	}
	// Check both the open FID and a freshly walked FID without Tfsync or Tclunk.
	if ga := c.getattr(2); ga.size != 16 {
		t.Fatalf("open fid getattr size = %d, want 16", ga.size)
	}
	c.walk(1, 3, "mmap.bin")
	if ga := c.getattr(3); ga.size != 16 {
		t.Fatalf("walked fid getattr size = %d, want 16", ga.size)
	}
}

type closeWriteConn struct {
	net.Conn
}

func (c closeWriteConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return c.Conn.Close()
}

type countingFrameConn struct {
	net.Conn
	frames atomic.Int64
	buf    []byte
}

func (c *countingFrameConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.buf = append(c.buf, p[:n]...)
		for len(c.buf) >= headerSize {
			sz := int(binary.LittleEndian.Uint32(c.buf[0:4]))
			if sz < headerSize || len(c.buf) < sz {
				break
			}
			c.frames.Add(1)
			c.buf = c.buf[sz:]
		}
	}
	return n, err
}

func startProxiedTestServer(t *testing.T, root string, opts Options, ttl time.Duration) (*testClient, *atomic.Int64) {
	t.Helper()
	clientConn, kernelConn := net.Pipe()
	proxy := NewGuestProxy(closeWriteConn{kernelConn}, ttl)
	hostClient, hostServer := net.Pipe()
	counted := &countingFrameConn{Conn: hostServer}

	ctx, cancel := context.WithCancel(context.Background())
	srvDone := make(chan error, 1)
	go func() {
		srvDone <- Serve(ctx, counted, root, opts)
	}()

	pumpDone := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(hostClient, proxy)
		_ = hostClient.Close()
		pumpDone <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(proxy, hostClient)
		_ = proxy.CloseWrite()
		pumpDone <- struct{}{}
	}()

	t.Cleanup(func() {
		_ = clientConn.Close()
		_ = proxy.Close()
		_ = hostClient.Close()
		cancel()
		select {
		case err := <-srvDone:
			if err != nil {
				t.Errorf("Serve returned error: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("Serve did not exit within 5s")
		}
		<-pumpDone
		<-pumpDone
	})

	return &testClient{t: t, conn: clientConn}, &counted.frames
}

func TestGuestProxySmallFileRPCReduction(t *testing.T) {
	root := t.TempDir()
	derive := true
	c, frames := startProxiedTestServer(t, root, Options{DeriveModes: &derive}, 1500*time.Millisecond)
	c.version(MaxMSize, "9P2000.L")
	c.attach(1)

	const n = 40
	// Create 40 files.
	for i := range n {
		name := fmt.Sprintf("f%03d.txt", i)
		c.walk(1, 2)
		c.lcreate(2, name, p9DotlRdwr, 0o644)
		c.write(2, 0, []byte("hello world"))
		c.clunk(2)
	}
	createFrames := frames.Load()

	// Readdir populates attributes via Treaddirplus.
	c.walk(1, 10)
	c.lopen(10, p9DotlRdonly|p9DotlDirectory)
	names := c.readdirAll(10)
	c.clunk(10)
	if len(names) < n+2 {
		t.Fatalf("readdir returned %d entries, want >= %d", len(names), n+2)
	}
	// Let the async clunk(10) frame settle before measuring stat phase.
	time.Sleep(10 * time.Millisecond)

	// Stat phase: walk + getattr + clunk for all 40 files must emit ZERO remote frames.
	beforeStat := frames.Load()
	for i := range n {
		name := fmt.Sprintf("f%03d.txt", i)
		c.walk(1, 3, name)
		ga := c.getattr(3)
		if ga.size != 11 {
			t.Fatalf("%s size = %d, want 11", name, ga.size)
		}
		c.clunk(3)
	}
	statFrames := frames.Load() - beforeStat
	if statFrames != 0 {
		t.Fatalf("stat phase emitted %d remote frames; want 0", statFrames)
	}

	// Read phase: walk + clone + lopen + getattr + read + clunk.
	beforeRead := frames.Load()
	for i := range n {
		name := fmt.Sprintf("f%03d.txt", i)
		c.walk(1, 4, name)
		c.walk(4, 5)
		c.lopen(5, p9DotlRdonly)
		_ = c.getattr(5)
		if got := string(c.read(5, 0, 64)); got != "hello world" {
			t.Fatalf("%s read = %q, want %q", name, got, "hello world")
		}
		c.clunk(5)
		c.clunk(4)
	}
	readFrames := frames.Load() - beforeRead

	// Unlink phase.
	beforeUnlink := frames.Load()
	for i := range n {
		name := fmt.Sprintf("f%03d.txt", i)
		var ulP []byte
		ulP = binary.LittleEndian.AppendUint32(ulP, 1)
		ulP = appendStr(ulP, name)
		ulP = binary.LittleEndian.AppendUint32(ulP, 0)
		c.expectOK(msgTunlinkat, ulP, msgRunlinkat)
	}
	unlinkFrames := frames.Load() - beforeUnlink

	totalFrames := frames.Load()
	// Without proxy: ~20 frames/file * 40 = ~800 frames.
	// With Treaddirplus + Tlopenread inline small-file read + incremental dirs:
	// read uses 3 pipelined frames/file (matWalk+Tlopenread+Tclunk, zero Tread)
	// and total is ~347 frames vs ~800 without proxy.
	if readFrames > 125 {
		t.Fatalf("read phase emitted %d remote frames; want <= 125 (inline read should eliminate Tread)", readFrames)
	}
	if totalFrames >= 360 {
		t.Fatalf("total remote frames = %d (create=%d, stat=%d, read=%d, unlink=%d); want < 360 for %d files", totalFrames, createFrames, statFrames, readFrames, unlinkFrames, n)
	}
	t.Logf("proxied %d small files: create=%d, stat=%d, read=%d, unlink=%d, total=%d remote frames", n, createFrames, statFrames, readFrames, unlinkFrames, totalFrames)
}

func TestGuestProxyCoherenceAndHostDelete(t *testing.T) {
	root := t.TempDir()
	const ttl = 60 * time.Millisecond
	c, _ := startProxiedTestServer(t, root, Options{}, ttl)
	c.version(MaxMSize, "9P2000.L")
	c.attach(1)

	// Guest mutation is visible immediately (0 ms).
	c.walk(1, 2)
	c.lcreate(2, "coh.txt", p9DotlRdwr, 0o644)
	c.write(2, 0, []byte("v1"))
	c.clunk(2)

	c.walk(1, 3, "coh.txt")
	if ga := c.getattr(3); ga.size != 2 {
		t.Fatalf("initial getattr size = %d, want 2", ga.size)
	}
	c.clunk(3)

	// Host edit becomes visible after TTL expires.
	if err := os.WriteFile(filepath.Join(root, "coh.txt"), []byte("updated-by-host"), 0o644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(ttl + 30*time.Millisecond)
	c.walk(1, 4, "coh.txt")
	if ga := c.getattr(4); ga.size != 15 {
		t.Fatalf("getattr after host edit + TTL = %d, want 15", ga.size)
	}
	c.lopen(4, p9DotlRdonly)
	if got := string(c.read(4, 0, 64)); got != "updated-by-host" {
		t.Fatalf("read after host edit = %q, want %q", got, "updated-by-host")
	}
	c.clunk(4)

	// Host delete BEFORE TTL expires: walk hits cache, lopen materializes and
	// must cleanly return ENOENT (not EBADF) and purge the stale cache entry.
	if err := os.Remove(filepath.Join(root, "coh.txt")); err != nil {
		t.Fatal(err)
	}
	c.walk(1, 5, "coh.txt")
	var opP []byte
	opP = binary.LittleEndian.AppendUint32(opP, 5)
	opP = binary.LittleEndian.AppendUint32(opP, p9DotlRdonly)
	if got := c.expectErr(msgTlopen, opP); got != eNoEnt {
		t.Fatalf("lopen host-deleted file errno = %d, want %d (ENOENT)", got, eNoEnt)
	}
	c.clunk(5)

	// Subsequent walk must also see ENOENT immediately.
	if got := c.expectErr(msgTwalk, encodeWalkReq(1, 6, "coh.txt")); got != eNoEnt {
		t.Fatalf("walk after purged host-deleted file errno = %d, want %d", got, eNoEnt)
	}
}

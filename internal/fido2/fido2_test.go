package fido2

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCBORCanonicalRoundTripAndMalformed(t *testing.T) {
	in := []cborMapEntry{
		{key: "bb", val: true},
		{key: "a", val: int64(-7)},
		{key: int64(2), val: []byte{0x01, 0x02}},
		{key: int64(1), val: []string{"FIDO_2_0"}},
	}
	b, err := encodeCBOR(in)
	if err != nil {
		t.Fatalf("encodeCBOR: %v", err)
	}
	got, err := decodeCBOR(b)
	if err != nil {
		t.Fatalf("decodeCBOR: %v", err)
	}
	m, ok := asCBORMap(got)
	if !ok || len(m) != 4 {
		t.Fatalf("decoded map = %#v", got)
	}
	if v, _ := asCBORInt64(m["a"]); v != -7 {
		t.Fatalf("a = %v, want -7", v)
	}
	if v, _ := asCBORBool(m["bb"]); !v {
		t.Fatalf("bb = %v, want true", v)
	}
	// Trailing garbage must fail.
	if _, err := decodeCBOR(append(b, 0x00)); err == nil {
		t.Fatal("trailing bytes accepted")
	}
	// Indefinite-length map must fail.
	if _, err := decodeCBOR([]byte{0xbf, 0xff}); err == nil {
		t.Fatal("indefinite-length cbor accepted")
	}
}

func TestVaultEncryptionAADAndCorruptRefusal(t *testing.T) {
	dir := t.TempDir()
	v, err := LoadOrCreateVault(dir, "dev1")
	if err != nil {
		t.Fatalf("LoadOrCreateVault: %v", err)
	}
	cred := Credential{
		ID:           bytes.Repeat([]byte{0x11}, 32),
		RPID:         "example.com",
		UserID:       []byte("user-1"),
		UserName:     "alice@example.com",
		PrivKeyD:     bytes.Repeat([]byte{0x22}, 32),
		Discoverable: true,
		CreatedAt:    time.Now().UTC(),
	}
	if err := v.Put(cred); err != nil {
		t.Fatalf("Put: %v", err)
	}

	// Reload with same VM name succeeds.
	v2, err := LoadOrCreateVault(dir, "dev1")
	if err != nil {
		t.Fatalf("reload vault: %v", err)
	}
	got, ok := v2.FindByID("example.com", cred.ID)
	if !ok || got.UserName != "alice@example.com" {
		t.Fatalf("FindByID = %+v, %v", got, ok)
	}

	// Different VM name (AAD mismatch) must fail closed.
	if _, err := LoadOrCreateVault(dir, "dev2"); err == nil {
		t.Fatal("AAD mismatch should fail decryption")
	}

	// Corrupt vault file must error and must NOT be overwritten.
	encPath := filepath.Join(dir, vaultFileName)
	orig, err := os.ReadFile(encPath)
	if err != nil {
		t.Fatal(err)
	}
	corrupt := append([]byte(nil), orig...)
	corrupt[len(corrupt)-1] ^= 0xff
	if err := os.WriteFile(encPath, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateVault(dir, "dev1"); err == nil {
		t.Fatal("corrupt vault should fail")
	}
	after, _ := os.ReadFile(encPath)
	if !bytes.Equal(after, corrupt) {
		t.Fatal("corrupt vault file was overwritten")
	}

	// Corrupt secret must error and must NOT be rotated.
	secPath := filepath.Join(dir, secretFileName)
	if err := os.WriteFile(secPath, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateVault(dir, "dev1"); err == nil {
		t.Fatal("corrupt secret should fail")
	}
	secAfter, _ := os.ReadFile(secPath)
	if string(secAfter) != "short" {
		t.Fatal("corrupt secret was overwritten")
	}
}

func makeCredRequest(t *testing.T, rpID, userName string, userID []byte, rk bool, exclude [][]byte) []byte {
	t.Helper()
	cdh := sha256.Sum256([]byte("client-data-create-" + userName))
	entries := []cborMapEntry{
		{key: int64(1), val: cdh[:]},
		{key: int64(2), val: []cborMapEntry{{key: "id", val: rpID}}},
		{key: int64(3), val: []cborMapEntry{{key: "id", val: userID}, {key: "name", val: userName}}},
		{key: int64(4), val: []any{[]cborMapEntry{{key: "alg", val: int64(-7)}, {key: "type", val: "public-key"}}}},
		{key: int64(6), val: []cborMapEntry{{key: "credProps", val: true}}},
		{key: int64(7), val: []cborMapEntry{{key: "rk", val: rk}, {key: "uv", val: true}}},
	}
	if len(exclude) > 0 {
		ex := make([]any, 0, len(exclude))
		for _, id := range exclude {
			ex = append(ex, []cborMapEntry{{key: "id", val: id}, {key: "type", val: "public-key"}})
		}
		entries = append(entries, cborMapEntry{key: int64(5), val: ex})
	}
	b, err := encodeCBOR(entries)
	if err != nil {
		t.Fatal(err)
	}
	return append([]byte{ctapCmdMakeCredential}, b...)
}

func getAssertionRequest(t *testing.T, rpID string, allow [][]byte) ([]byte, [32]byte) {
	t.Helper()
	cdh := sha256.Sum256([]byte("client-data-get-" + rpID))
	entries := []cborMapEntry{
		{key: int64(1), val: rpID},
		{key: int64(2), val: cdh[:]},
		{key: int64(5), val: []cborMapEntry{{key: "up", val: true}, {key: "uv", val: true}}},
	}
	if len(allow) > 0 {
		al := make([]any, 0, len(allow))
		for _, id := range allow {
			al = append(al, []cborMapEntry{{key: "id", val: id}, {key: "type", val: "public-key"}})
		}
		entries = append(entries, cborMapEntry{key: int64(3), val: al})
	}
	b, err := encodeCBOR(entries)
	if err != nil {
		t.Fatal(err)
	}
	return append([]byte{ctapCmdGetAssertion}, b...), cdh
}

func TestAuthenticatorLifecycle(t *testing.T) {
	v, err := LoadOrCreateVault(t.TempDir(), "dev1")
	if err != nil {
		t.Fatal(err)
	}
	allow := true
	var seen []VerifyRequest
	auth := &Authenticator{
		VM:    "dev1",
		Vault: v,
		Verify: func(_ context.Context, req VerifyRequest) (bool, error) {
			seen = append(seen, req)
			return allow, nil
		},
	}

	// GetInfo advertises FIDO_2_0 with rk/up/uv.
	infoResp := auth.HandleCBOR(context.Background(), []byte{ctapCmdGetInfo})
	if len(infoResp) < 2 || infoResp[0] != ctapOK {
		t.Fatalf("GetInfo status = %x", infoResp)
	}

	// Denied verification returns CTAP2_ERR_OPERATION_DENIED.
	allow = false
	denied := auth.HandleCBOR(context.Background(), makeCredRequest(t, "example.com", "alice@example.com", []byte("u1"), true, nil))
	if len(denied) != 1 || denied[0] != ctapErrOperationDenied {
		t.Fatalf("denied MakeCredential = %x, want 0x27", denied)
	}

	// Allowed MakeCredential creates two discoverable passkeys.
	allow = true
	resp1 := auth.HandleCBOR(context.Background(), makeCredRequest(t, "example.com", "alice@example.com", []byte("u1"), true, nil))
	if len(resp1) < 2 || resp1[0] != ctapOK {
		t.Fatalf("MakeCredential 1 failed: %x", resp1)
	}
	m1, err := decodeCBOR(resp1[1:])
	if err != nil {
		t.Fatalf("decode MakeCredential 1: %v", err)
	}
	authData1, _ := asCBORBytes(m1.(map[any]any)[int64(2)])
	credIDLen := int(binary.BigEndian.Uint16(authData1[53:55]))
	credID1 := authData1[55 : 55+credIDLen]

	// excludeList with credID1 returns CTAP2_ERR_CREDENTIAL_EXCLUDED.
	exResp := auth.HandleCBOR(context.Background(), makeCredRequest(t, "example.com", "alice@example.com", []byte("u1"), true, [][]byte{credID1}))
	if len(exResp) != 1 || exResp[0] != ctapErrCredentialExcluded {
		t.Fatalf("excluded MakeCredential = %x, want 0x19", exResp)
	}

	time.Sleep(5 * time.Millisecond)
	resp2 := auth.HandleCBOR(context.Background(), makeCredRequest(t, "example.com", "bob@example.com", []byte("u2"), true, nil))
	if len(resp2) < 2 || resp2[0] != ctapOK {
		t.Fatalf("MakeCredential 2 failed: %x", resp2)
	}

	// Discoverable GetAssertion returns newest first (bob) + numberOfCredentials=2, then GetNextAssertion returns alice.
	getReq, cdh := getAssertionRequest(t, "example.com", nil)
	a1 := auth.HandleCBOR(context.Background(), getReq)
	if len(a1) < 2 || a1[0] != ctapOK {
		t.Fatalf("GetAssertion 1 failed: %x", a1)
	}
	am1 := a1[1:]
	dm1, err := decodeCBOR(am1)
	if err != nil {
		t.Fatal(err)
	}
	map1 := dm1.(map[any]any)
	if n, _ := asCBORInt64(map1[int64(5)]); n != 2 {
		t.Fatalf("numberOfCredentials = %d, want 2", n)
	}
	// Verify ECDSA signature on assertion 1.
	a1Data, _ := asCBORBytes(map1[int64(2)])
	a1Sig, _ := asCBORBytes(map1[int64(3)])
	a1CredID, _ := asCBORBytes(map1[int64(1)].(map[any]any)["id"])
	stored, ok := v.FindByID("example.com", a1CredID)
	if !ok {
		t.Fatal("assertion credential missing from vault")
	}
	if stored.SignCount != 1 {
		t.Fatalf("SignCount = %d, want 1", stored.SignCount)
	}
	priv, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), stored.PrivKeyD)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	h.Write(a1Data)
	h.Write(cdh[:])
	if !ecdsa.VerifyASN1(&priv.PublicKey, h.Sum(nil), a1Sig) {
		t.Fatal("assertion signature did not verify")
	}

	a2 := auth.HandleCBOR(context.Background(), []byte{ctapCmdGetNextAssertion})
	if len(a2) < 2 || a2[0] != ctapOK {
		t.Fatalf("GetNextAssertion failed: %x", a2)
	}
	// Third GetNextAssertion returns CTAP2_ERR_NOT_ALLOWED.
	a3 := auth.HandleCBOR(context.Background(), []byte{ctapCmdGetNextAssertion})
	if len(a3) != 1 || a3[0] != ctapErrNotAllowed {
		t.Fatalf("exhausted GetNextAssertion = %x, want 0x30", a3)
	}
}

func TestSilentPreflightNoMatchAndOptions(t *testing.T) {
	v, err := LoadOrCreateVault(t.TempDir(), "dev1")
	if err != nil {
		t.Fatal(err)
	}
	verifyCalls := 0
	auth := &Authenticator{
		VM:    "dev1",
		Vault: v,
		Verify: func(_ context.Context, _ VerifyRequest) (bool, error) {
			verifyCalls++
			return true, nil
		},
	}

	// Register one discoverable credential.
	resp := auth.HandleCBOR(context.Background(), makeCredRequest(t, "accounts.google.com", "alice@example.com", []byte("uid-alice"), true, nil))
	if len(resp) < 2 || resp[0] != ctapOK {
		t.Fatalf("MakeCredential failed: %x", resp)
	}
	m, err := decodeCBOR(resp[1:])
	if err != nil {
		t.Fatal(err)
	}
	authData, _ := asCBORBytes(m.(map[any]any)[int64(2)])
	credIDLen := int(binary.BigEndian.Uint16(authData[53:55]))
	credID := authData[55 : 55+credIDLen]
	verifyCalls = 0

	// Helper to build GetAssertion with arbitrary options and allowList.
	buildGet := func(rpID string, allow [][]byte, up, uv bool, extraOpts []cborMapEntry) ([]byte, [32]byte) {
		cdh := sha256.Sum256([]byte("cdh-" + rpID))
		opts := []cborMapEntry{{key: "up", val: up}, {key: "uv", val: uv}}
		opts = append(opts, extraOpts...)
		entries := []cborMapEntry{
			{key: int64(1), val: rpID},
			{key: int64(2), val: cdh[:]},
			{key: int64(5), val: opts},
		}
		if len(allow) > 0 {
			al := make([]any, 0, len(allow))
			for _, id := range allow {
				al = append(al, []cborMapEntry{{key: "id", val: id}, {key: "type", val: "public-key"}})
			}
			entries = append(entries, cborMapEntry{key: int64(3), val: al})
		}
		b, err := encodeCBOR(entries)
		if err != nil {
			t.Fatal(err)
		}
		return append([]byte{ctapCmdGetAssertion}, b...), cdh
	}

	// 1. Silent up=false with empty allowList returns CTAP2_ERR_NO_CREDENTIALS.
	req, _ := buildGet("accounts.google.com", nil, false, false, nil)
	if r := auth.HandleCBOR(context.Background(), req); len(r) != 1 || r[0] != ctapErrNoCredentials {
		t.Fatalf("silent empty allowList = %x, want 0x2e", r)
	}

	// 2. Silent up=false with non-matching allowList returns CTAP2_ERR_NO_CREDENTIALS.
	req, _ = buildGet("accounts.google.com", [][]byte{bytes.Repeat([]byte{0x99}, 32)}, false, false, nil)
	if r := auth.HandleCBOR(context.Background(), req); len(r) != 1 || r[0] != ctapErrNoCredentials {
		t.Fatalf("silent non-match allowList = %x, want 0x2e", r)
	}

	// 3. Silent up=false with matching allowList returns 0x00, flags=0, no user map,
	// valid ECDSA signature, no verifier call, and no SignCount increment.
	req, cdh := buildGet("accounts.google.com", [][]byte{credID}, false, false, nil)
	r := auth.HandleCBOR(context.Background(), req)
	if len(r) < 2 || r[0] != ctapOK {
		t.Fatalf("silent match allowList = %x, want 0x00", r)
	}
	dm, err := decodeCBOR(r[1:])
	if err != nil {
		t.Fatal(err)
	}
	rmap := dm.(map[any]any)
	if _, hasUser := rmap[int64(4)]; hasUser {
		t.Fatal("silent pre-flight must not include user map")
	}
	pData, _ := asCBORBytes(rmap[int64(2)])
	pSig, _ := asCBORBytes(rmap[int64(3)])
	if pData[32] != 0x00 {
		t.Fatalf("silent flags = 0x%02x, want 0x00", pData[32])
	}
	if sc := binary.BigEndian.Uint32(pData[33:37]); sc != 0 {
		t.Fatalf("silent signCount = %d, want 0", sc)
	}
	stored, ok := v.FindByID("accounts.google.com", credID)
	if !ok || stored.SignCount != 0 {
		t.Fatalf("stored signCount = %d (ok=%v), want 0", stored.SignCount, ok)
	}
	priv, err := stored.PrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	h.Write(pData)
	h.Write(cdh[:])
	if !ecdsa.VerifyASN1(&priv.PublicKey, h.Sum(nil), pSig) {
		t.Fatal("silent pre-flight signature failed verification")
	}
	if verifyCalls != 0 {
		t.Fatalf("silent pre-flight called verifier %d times, want 0", verifyCalls)
	}

	// 4. Interactive up=true with no matching credential returns 0x2e without calling Verify.
	req, _ = buildGet("unknown.example.com", [][]byte{credID}, true, true, nil)
	if r := auth.HandleCBOR(context.Background(), req); len(r) != 1 || r[0] != ctapErrNoCredentials {
		t.Fatalf("up=true no match = %x, want 0x2e", r)
	}
	if verifyCalls != 0 {
		t.Fatalf("no-match GetAssertion called verifier %d times, want 0", verifyCalls)
	}

	// 5. Interactive up=true with matching allowList verifies once, increments SignCount,
	// sets UP|UV flags, and includes user map (userHandle) for discoverable credentials.
	req, _ = buildGet("accounts.google.com", [][]byte{credID}, true, true, nil)
	r = auth.HandleCBOR(context.Background(), req)
	if len(r) < 2 || r[0] != ctapOK {
		t.Fatalf("up=true match = %x, want 0x00", r)
	}
	if verifyCalls != 1 {
		t.Fatalf("verifyCalls = %d, want 1", verifyCalls)
	}
	dm, err = decodeCBOR(r[1:])
	if err != nil {
		t.Fatal(err)
	}
	rmap = dm.(map[any]any)
	aData, _ := asCBORBytes(rmap[int64(2)])
	if aData[32] != (authFlagUP | authFlagUV) {
		t.Fatalf("assertion flags = 0x%02x, want 0x%02x", aData[32], authFlagUP|authFlagUV)
	}
	if sc := binary.BigEndian.Uint32(aData[33:37]); sc != 1 {
		t.Fatalf("assertion signCount = %d, want 1", sc)
	}
	um, ok := asCBORMap(rmap[int64(4)])
	if !ok {
		t.Fatal("discoverable assertion with allowList missing user map")
	}
	if uid, _ := asCBORBytes(um["id"]); !bytes.Equal(uid, []byte("uid-alice")) {
		t.Fatalf("userHandle = %q, want uid-alice", uid)
	}

	// 6. Unknown false option ignored; unknown true option returns 0x2b.
	req, _ = buildGet("accounts.google.com", [][]byte{credID}, true, true, []cborMapEntry{{key: "futureOpt", val: false}})
	if r := auth.HandleCBOR(context.Background(), req); len(r) < 2 || r[0] != ctapOK {
		t.Fatalf("unknown false option = %x, want 0x00", r)
	}
	req, _ = buildGet("accounts.google.com", [][]byte{credID}, true, true, []cborMapEntry{{key: "futureOpt", val: true}})
	if r := auth.HandleCBOR(context.Background(), req); len(r) != 1 || r[0] != ctapErrUnsupportedOption {
		t.Fatalf("unknown true option = %x, want 0x2b", r)
	}

	// 7. Non-public-key descriptor skipped and large allowList (80 items) succeeds.
	al := make([]any, 0, 81)
	al = append(al, []cborMapEntry{{key: "id", val: credID}, {key: "type", val: "other-type"}})
	for i := 0; i < 79; i++ {
		id := make([]byte, 32)
		binary.BigEndian.PutUint32(id, uint32(i+1))
		al = append(al, []cborMapEntry{{key: "id", val: id}, {key: "type", val: "public-key"}})
	}
	al = append(al, []cborMapEntry{{key: "id", val: credID}, {key: "type", val: "public-key"}})
	cdhLarge := sha256.Sum256([]byte("large"))
	largeBody, err := encodeCBOR([]cborMapEntry{
		{key: int64(1), val: "accounts.google.com"},
		{key: int64(2), val: cdhLarge[:]},
		{key: int64(3), val: al},
		{key: int64(5), val: []cborMapEntry{{key: "up", val: false}, {key: "uv", val: false}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if r := auth.HandleCBOR(context.Background(), append([]byte{ctapCmdGetAssertion}, largeBody...)); len(r) < 2 || r[0] != ctapOK {
		t.Fatalf("large allowList silent probe = %x, want 0x00", r)
	}
}

type pipePair struct {
	r *io.PipeReader
	w *io.PipeWriter
}

func (p pipePair) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p pipePair) Write(b []byte) (int, error) { return p.w.Write(b) }

func writeHIDMessage(t *testing.T, w io.Writer, cid uint32, cmd byte, payload []byte) {
	t.Helper()
	var pkt [hidPacketSize]byte
	binary.BigEndian.PutUint32(pkt[0:4], cid)
	pkt[4] = cmd
	binary.BigEndian.PutUint16(pkt[5:7], uint16(len(payload)))
	n := copy(pkt[7:], payload)
	if _, err := w.Write(pkt[:]); err != nil {
		t.Fatal(err)
	}
	rem := payload[n:]
	var seq byte
	for len(rem) > 0 {
		clear(pkt[:])
		binary.BigEndian.PutUint32(pkt[0:4], cid)
		pkt[4] = seq
		k := copy(pkt[5:], rem)
		if _, err := w.Write(pkt[:]); err != nil {
			t.Fatal(err)
		}
		rem = rem[k:]
		seq++
	}
}

func readHIDMessage(t *testing.T, r io.Reader) (uint32, byte, []byte) {
	t.Helper()
	var pkt [hidPacketSize]byte
	if _, err := io.ReadFull(r, pkt[:]); err != nil {
		t.Fatal(err)
	}
	cid := binary.BigEndian.Uint32(pkt[0:4])
	cmd := pkt[4]
	total := int(binary.BigEndian.Uint16(pkt[5:7]))
	buf := make([]byte, 0, total)
	take := len(pkt) - 7
	if take > total {
		take = total
	}
	buf = append(buf, pkt[7:7+take]...)
	var seq byte
	for len(buf) < total {
		if _, err := io.ReadFull(r, pkt[:]); err != nil {
			t.Fatal(err)
		}
		if pkt[4] != seq {
			t.Fatalf("got seq %d, want %d", pkt[4], seq)
		}
		seq++
		need := total - len(buf)
		k := len(pkt) - 5
		if k > need {
			k = need
		}
		buf = append(buf, pkt[5:5+k]...)
	}
	return cid, cmd, buf
}

func TestServeHIDKeepaliveAndCancel(t *testing.T) {
	v, err := LoadOrCreateVault(t.TempDir(), "dev1")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 2)
	auth := &Authenticator{
		VM:    "dev1",
		Vault: v,
		Verify: func(ctx context.Context, req VerifyRequest) (bool, error) {
			started <- struct{}{}
			if req.RPID == "cancel.example.com" {
				<-ctx.Done()
				return false, ctx.Err()
			}
			select {
			case <-time.After(450 * time.Millisecond):
				return true, nil
			case <-ctx.Done():
				return false, ctx.Err()
			}
		},
	}

	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		c2sW.Close()
		s2cR.Close()
	}()
	go func() {
		_ = ServeHID(ctx, pipePair{r: c2sR, w: s2cW}, auth)
	}()

	// CTAPHID_INIT
	nonce := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	writeHIDMessage(t, c2sW, hidBroadcastCID, hidCmdInit, nonce)
	_, cmd, resp := readHIDMessage(t, s2cR)
	if cmd != hidCmdInit || len(resp) != 17 || !bytes.Equal(resp[0:8], nonce) {
		t.Fatalf("INIT resp = cmd %x len %d", cmd, len(resp))
	}
	cid := binary.BigEndian.Uint32(resp[8:12])

	// Multi-packet MakeCredential with slow verifier emits KEEPALIVE before CBOR response.
	writeHIDMessage(t, c2sW, cid, hidCmdCBOR, makeCredRequest(t, "example.com", "alice@example.com", []byte("u1"), true, nil))
	<-started
	keepalives := 0
	for {
		_, c, payload := readHIDMessage(t, s2cR)
		if c == hidCmdKeepalive {
			keepalives++
			continue
		}
		if c != hidCmdCBOR || len(payload) < 2 || payload[0] != ctapOK {
			t.Fatalf("CBOR resp = cmd %x payload %x", c, payload)
		}
		break
	}
	if keepalives == 0 {
		t.Fatal("expected at least one CTAPHID_KEEPALIVE packet while waiting on verifier")
	}

	// CTAPHID_CANCEL aborts an in-flight prompt.
	writeHIDMessage(t, c2sW, cid, hidCmdCBOR, makeCredRequest(t, "cancel.example.com", "bob@example.com", []byte("u2"), true, nil))
	<-started
	writeHIDMessage(t, c2sW, cid, hidCmdCancel, nil)
	for {
		_, c, payload := readHIDMessage(t, s2cR)
		if c == hidCmdKeepalive {
			continue
		}
		if c != hidCmdCBOR || len(payload) != 1 || payload[0] != ctapErrKeepaliveCancel {
			t.Fatalf("canceled CBOR resp = cmd %x payload %x, want 0x2d", c, payload)
		}
		break
	}
}

func TestGetInfoAndSelfAttestationCompliance(t *testing.T) {
	v, err := LoadOrCreateVault(t.TempDir(), "dev1")
	if err != nil {
		t.Fatal(err)
	}
	auth := &Authenticator{
		VM:    "dev1",
		Vault: v,
		Verify: func(_ context.Context, _ VerifyRequest) (bool, error) {
			return true, nil
		},
	}

	// GetInfo: zero AAGUID, no extensions (key 2), maxMsgSize=7609, maxCredentialCountInList=16, maxCredentialIdLength=128.
	infoResp := auth.HandleCBOR(context.Background(), []byte{ctapCmdGetInfo})
	if len(infoResp) < 2 || infoResp[0] != ctapOK {
		t.Fatalf("GetInfo status = %x", infoResp)
	}
	rawInfo, err := decodeCBOR(infoResp[1:])
	if err != nil {
		t.Fatalf("decode GetInfo: %v", err)
	}
	im := rawInfo.(map[any]any)
	if _, hasExt := im[int64(2)]; hasExt {
		t.Fatalf("GetInfo must not advertise client-only extensions (key 2): %#v", im[int64(2)])
	}
	aaguid, _ := asCBORBytes(im[int64(3)])
	if len(aaguid) != 16 || !bytes.Equal(aaguid, make([]byte, 16)) {
		t.Fatalf("GetInfo AAGUID = %x, want 16 zero bytes", aaguid)
	}
	if n, _ := asCBORInt64(im[int64(5)]); n != 7609 {
		t.Fatalf("maxMsgSize = %d, want 7609", n)
	}
	if n, _ := asCBORInt64(im[int64(7)]); n != 16 {
		t.Fatalf("maxCredentialCountInList = %d, want 16", n)
	}
	if n, _ := asCBORInt64(im[int64(8)]); n != 128 {
		t.Fatalf("maxCredentialIdLength = %d, want 128", n)
	}

	// MakeCredential with credProps=true must NOT set ED flag or append extension bytes.
	req := makeCredRequest(t, "accounts.google.com", "alice@example.com", []byte("u1"), true, nil)
	cdh := sha256.Sum256([]byte("client-data-create-alice@example.com"))
	resp := auth.HandleCBOR(context.Background(), req)
	if len(resp) < 2 || resp[0] != ctapOK {
		t.Fatalf("MakeCredential failed: %x", resp)
	}
	rawResp, err := decodeCBOR(resp[1:])
	if err != nil {
		t.Fatalf("decode MakeCredential: %v", err)
	}
	rm := rawResp.(map[any]any)
	authData, _ := asCBORBytes(rm[int64(2)])
	if authData[32] != (authFlagUP | authFlagUV | authFlagAT) {
		t.Fatalf("authData flags = 0x%02x, want 0x%02x (no ED bit)", authData[32], authFlagUP|authFlagUV|authFlagAT)
	}
	if !bytes.Equal(authData[37:53], make([]byte, 16)) {
		t.Fatalf("authData AAGUID = %x, want 16 zero bytes", authData[37:53])
	}
	credIDLen := int(binary.BigEndian.Uint16(authData[53:55]))
	credID := authData[55 : 55+credIDLen]
	coseTail := authData[55+credIDLen:]
	if _, err := decodeCBOR(coseTail); err != nil {
		t.Fatalf("authData tail after credID must be exact single COSE key with no trailing extension bytes: %v", err)
	}
	attStmt := rm[int64(3)].(map[any]any)
	sig, _ := asCBORBytes(attStmt["sig"])
	stored, ok := v.FindByID("accounts.google.com", credID)
	if !ok {
		t.Fatal("created credential missing from vault")
	}
	priv, err := stored.PrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	h.Write(authData)
	h.Write(cdh[:])
	if !ecdsa.VerifyASN1(&priv.PublicKey, h.Sum(nil), sig) {
		t.Fatal("self-attestation signature failed verification")
	}
}

func TestLargeCTAPHIDMessageFraming(t *testing.T) {
	v, err := LoadOrCreateVault(t.TempDir(), "dev1")
	if err != nil {
		t.Fatal(err)
	}
	auth := &Authenticator{
		VM:    "dev1",
		Vault: v,
		Verify: func(_ context.Context, _ VerifyRequest) (bool, error) {
			return true, nil
		},
	}
	resp := auth.HandleCBOR(context.Background(), makeCredRequest(t, "accounts.google.com", "alice@example.com", []byte("u1"), true, nil))
	if len(resp) < 2 || resp[0] != ctapOK {
		t.Fatalf("MakeCredential failed: %x", resp)
	}
	rawResp, _ := decodeCBOR(resp[1:])
	authData, _ := asCBORBytes(rawResp.(map[any]any)[int64(2)])
	credIDLen := int(binary.BigEndian.Uint16(authData[53:55]))
	credID := authData[55 : 55+credIDLen]

	// Build a >4096 byte GetAssertion (up=false) with 32 x 128-byte descriptors (~4870 bytes).
	al := make([]any, 0, 32)
	for i := 0; i < 31; i++ {
		id := make([]byte, 128)
		binary.BigEndian.PutUint32(id, uint32(i+1))
		al = append(al, []cborMapEntry{{key: "id", val: id}, {key: "type", val: "public-key"}})
	}
	al = append(al, []cborMapEntry{{key: "id", val: credID}, {key: "type", val: "public-key"}})
	cdh := sha256.Sum256([]byte("large-hid"))
	body, err := encodeCBOR([]cborMapEntry{
		{key: int64(1), val: "accounts.google.com"},
		{key: int64(2), val: cdh[:]},
		{key: int64(3), val: al},
		{key: int64(5), val: []cborMapEntry{{key: "up", val: false}, {key: "uv", val: false}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	msg := append([]byte{ctapCmdGetAssertion}, body...)
	if len(msg) <= 4096 || len(msg) > maxCTAPMsg {
		t.Fatalf("expected msg length in (4096, %d], got %d", maxCTAPMsg, len(msg))
	}

	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		c2sW.Close()
		s2cR.Close()
	}()
	go func() {
		_ = ServeHID(ctx, pipePair{r: c2sR, w: s2cW}, auth)
	}()

	writeHIDMessage(t, c2sW, hidBroadcastCID, hidCmdInit, []byte{9, 8, 7, 6, 5, 4, 3, 2})
	_, cmd, initResp := readHIDMessage(t, s2cR)
	if cmd != hidCmdInit {
		t.Fatalf("INIT cmd = %x", cmd)
	}
	cid := binary.BigEndian.Uint32(initResp[8:12])

	writeHIDMessage(t, c2sW, cid, hidCmdCBOR, msg)
	_, c, payload := readHIDMessage(t, s2cR)
	if c != hidCmdCBOR || len(payload) < 2 || payload[0] != ctapOK {
		t.Fatalf("large HID GetAssertion = cmd %x payload %x, want 0x00", c, payload)
	}
}

func TestSilentPreflightMultiMatch(t *testing.T) {
	v, err := LoadOrCreateVault(t.TempDir(), "dev1")
	if err != nil {
		t.Fatal(err)
	}
	verifyCalls := 0
	auth := &Authenticator{
		VM:    "dev1",
		Vault: v,
		Verify: func(_ context.Context, _ VerifyRequest) (bool, error) {
			verifyCalls++
			return true, nil
		},
	}

	makeAndID := func(user, uid string) []byte {
		r := auth.HandleCBOR(context.Background(), makeCredRequest(t, "google.com", user, []byte(uid), true, nil))
		if len(r) < 2 || r[0] != ctapOK {
			t.Fatalf("MakeCredential %s failed: %x", user, r)
		}
		m, _ := decodeCBOR(r[1:])
		ad, _ := asCBORBytes(m.(map[any]any)[int64(2)])
		l := int(binary.BigEndian.Uint16(ad[53:55]))
		return ad[55 : 55+l]
	}
	id1 := makeAndID("alice@example.com", "u1")
	id2 := makeAndID("bob@example.com", "u2")
	verifyCalls = 0

	cdh := sha256.Sum256([]byte("silent-multi"))
	body, err := encodeCBOR([]cborMapEntry{
		{key: int64(1), val: "google.com"},
		{key: int64(2), val: cdh[:]},
		{key: int64(3), val: []any{
			[]cborMapEntry{{key: "id", val: id1}, {key: "type", val: "public-key"}},
			[]cborMapEntry{{key: "id", val: id2}, {key: "type", val: "public-key"}},
		}},
		{key: int64(5), val: []cborMapEntry{{key: "up", val: false}, {key: "uv", val: false}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	r1 := auth.HandleCBOR(context.Background(), append([]byte{ctapCmdGetAssertion}, body...))
	if len(r1) < 2 || r1[0] != ctapOK {
		t.Fatalf("silent multi GetAssertion failed: %x", r1)
	}
	dm1, _ := decodeCBOR(r1[1:])
	m1 := dm1.(map[any]any)
	if n, _ := asCBORInt64(m1[int64(5)]); n != 2 {
		t.Fatalf("numberOfCredentials = %d, want 2", n)
	}
	if _, hasUser := m1[int64(4)]; hasUser {
		t.Fatal("silent multi response 1 must omit user map")
	}
	ad1, _ := asCBORBytes(m1[int64(2)])
	if ad1[32] != 0x00 || binary.BigEndian.Uint32(ad1[33:37]) != 0 {
		t.Fatalf("silent multi response 1 flags=0x%02x signCount=%d, want 0/0", ad1[32], binary.BigEndian.Uint32(ad1[33:37]))
	}

	r2 := auth.HandleCBOR(context.Background(), []byte{ctapCmdGetNextAssertion})
	if len(r2) < 2 || r2[0] != ctapOK {
		t.Fatalf("silent multi GetNextAssertion failed: %x", r2)
	}
	dm2, _ := decodeCBOR(r2[1:])
	m2 := dm2.(map[any]any)
	if _, hasUser := m2[int64(4)]; hasUser {
		t.Fatal("silent multi response 2 must omit user map")
	}
	ad2, _ := asCBORBytes(m2[int64(2)])
	if ad2[32] != 0x00 || binary.BigEndian.Uint32(ad2[33:37]) != 0 {
		t.Fatalf("silent multi response 2 flags=0x%02x signCount=%d, want 0/0", ad2[32], binary.BigEndian.Uint32(ad2[33:37]))
	}
	if verifyCalls != 0 {
		t.Fatalf("silent multi called verifier %d times, want 0", verifyCalls)
	}
	c1, _ := v.FindByID("google.com", id1)
	c2, _ := v.FindByID("google.com", id2)
	if c1.SignCount != 0 || c2.SignCount != 0 {
		t.Fatalf("SignCounts mutated during silent preflight: %d, %d", c1.SignCount, c2.SignCount)
	}
}

func TestServeHIDCancelSuppressesTrailingKeepalive(t *testing.T) {
	v, err := LoadOrCreateVault(t.TempDir(), "dev1")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	auth := &Authenticator{
		VM:    "dev1",
		Vault: v,
		Verify: func(ctx context.Context, _ VerifyRequest) (bool, error) {
			started <- struct{}{}
			<-ctx.Done()
			// Simulate Windows powershell.exe teardown latency exceeding keepalive interval.
			time.Sleep(250 * time.Millisecond)
			return false, ctx.Err()
		},
	}

	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		c2sW.Close()
		s2cR.Close()
	}()
	go func() {
		_ = ServeHID(ctx, pipePair{r: c2sR, w: s2cW}, auth)
	}()

	writeHIDMessage(t, c2sW, hidBroadcastCID, hidCmdInit, []byte{1, 1, 2, 2, 3, 3, 4, 4})
	_, cmd, initResp := readHIDMessage(t, s2cR)
	if cmd != hidCmdInit {
		t.Fatalf("INIT cmd = %x", cmd)
	}
	cid := binary.BigEndian.Uint32(initResp[8:12])

	writeHIDMessage(t, c2sW, cid, hidCmdCBOR, makeCredRequest(t, "cancel.example.com", "alice@example.com", []byte("u1"), true, nil))
	<-started
	// Wait for the first keepalive before canceling.
	_, c, _ := readHIDMessage(t, s2cR)
	if c != hidCmdKeepalive {
		t.Fatalf("expected initial KEEPALIVE, got cmd %x", c)
	}
	writeHIDMessage(t, c2sW, cid, hidCmdCancel, nil)
	// Firefox performs a single read expecting CBOR [0x2D] with no trailing keepalive.
	_, nextCmd, nextPayload := readHIDMessage(t, s2cR)
	if nextCmd != hidCmdCBOR || len(nextPayload) != 1 || nextPayload[0] != ctapErrKeepaliveCancel {
		t.Fatalf("immediately after cancel got cmd=%x payload=%x, want CBOR [0x2d]", nextCmd, nextPayload)
	}
}

func TestOnNoCredentialsCallbackSemantics(t *testing.T) {
	v, err := LoadOrCreateVault(t.TempDir(), "dev1")
	if err != nil {
		t.Fatal(err)
	}
	var misses []string
	auth := &Authenticator{
		VM:    "dev1",
		Vault: v,
		OnNoCredentials: func(rpID string) {
			misses = append(misses, rpID)
		},
	}

	// 1. Silent up=false miss must NOT invoke OnNoCredentials.
	cdh := sha256.Sum256([]byte("miss"))
	silentBody, _ := encodeCBOR([]cborMapEntry{
		{key: int64(1), val: "google.com"},
		{key: int64(2), val: cdh[:]},
		{key: int64(3), val: []any{[]cborMapEntry{{key: "id", val: bytes.Repeat([]byte{0x42}, 32)}, {key: "type", val: "public-key"}}}},
		{key: int64(5), val: []cborMapEntry{{key: "up", val: false}, {key: "uv", val: false}}},
	})
	if r := auth.HandleCBOR(context.Background(), append([]byte{ctapCmdGetAssertion}, silentBody...)); len(r) != 1 || r[0] != ctapErrNoCredentials {
		t.Fatalf("silent miss = %x, want 0x2e", r)
	}
	if len(misses) != 0 {
		t.Fatalf("silent miss unexpectedly called OnNoCredentials: %v", misses)
	}

	// 2. Interactive up=true miss MUST invoke OnNoCredentials.
	interReq, _ := getAssertionRequest(t, "google.com", nil)
	if r := auth.HandleCBOR(context.Background(), interReq); len(r) != 1 || r[0] != ctapErrNoCredentials {
		t.Fatalf("interactive miss = %x, want 0x2e", r)
	}
	if len(misses) != 1 || misses[0] != "google.com" {
		t.Fatalf("after interactive miss OnNoCredentials = %v, want [google.com]", misses)
	}

	// 3. Firefox dummy make.me.blink with pinAuth MUST invoke OnNoCredentials.
	blinkBody, _ := encodeCBOR([]cborMapEntry{
		{key: int64(1), val: cdh[:]},
		{key: int64(2), val: []cborMapEntry{{key: "id", val: "make.me.blink"}}},
		{key: int64(3), val: []cborMapEntry{{key: "id", val: []byte("dummy")}}},
		{key: int64(4), val: []any{[]cborMapEntry{{key: "alg", val: int64(-7)}, {key: "type", val: "public-key"}}}},
		{key: int64(8), val: []byte{}},
	})
	if r := auth.HandleCBOR(context.Background(), append([]byte{ctapCmdMakeCredential}, blinkBody...)); len(r) != 1 || r[0] != ctapErrPINNotSet {
		t.Fatalf("dummy blink = %x, want 0x35", r)
	}
	if len(misses) != 2 || misses[1] != "make.me.blink" {
		t.Fatalf("after blink OnNoCredentials = %v, want [google.com make.me.blink]", misses)
	}
}

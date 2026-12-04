package daemon

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/config"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

func newPinTestServer(t *testing.T, accel qemu.Accel, declares map[string]bool) (*Server, *vm.Spec) {
	t.Helper()
	base, spec, _ := newMountTestServer(t)
	p := base.P
	tc := &qemu.Toolchain{
		System:   "/fake/qemu-system",
		Build:    &qemu.BuildIdentity{ID: "11.1.3-pvm1", Source: qemu.SourceProject, Version: "11.1.3", SystemSHA256: "aa"},
		Declares: declares,
	}
	if err := qemu.UpdateState(p, func(st *qemu.State) error {
		st.Put(qemu.Build{BuildIdentity: *tc.Build, System: tc.System})
		st.Default = tc.Build.ID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s := NewServer(p, &config.Config{}, tc, accel, nil)
	s.vms[spec.Name] = spec
	return s, spec
}

func postVMQEMU(s *Server, body string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	s.handler().ServeHTTP(rr, httptest.NewRequest("POST", "/v1/vms/dev1/qemu", bytes.NewBufferString(body)))
	return rr
}

func TestVMQEMUPin(t *testing.T) {
	s, spec := newPinTestServer(t, qemu.AccelWHPX, map[string]bool{qemu.DeclareWHPXAVX: true})
	saved := func() *vm.Spec {
		t.Helper()
		got, err := vm.Load(s.P, spec.Name)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for body, want := range map[string]string{
		`{}`:                      "nothing to change",
		`{"build":"latest"}`:      "invalid QEMU build",
		`{"build":"../x"}`:        "invalid QEMU build",
		`{"build":"11.1.4-pvm1"}`: "removed meanwhile",
	} {
		rr := postVMQEMU(s, body)
		if rr.Code < 400 || !strings.Contains(rr.Body.String(), want) {
			t.Errorf("%s: %d %s, want an error with %q", body, rr.Code, rr.Body.String(), want)
		}
	}
	if got := saved(); got.QEMUBuild != "" || got.WHPXAVX {
		t.Fatalf("a refused request changed the spec: %+v", got)
	}

	rr := postVMQEMU(s, `{"build":"11.1.3-pvm1","whpx_avx":true}`)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"avx_active":true`) || !strings.Contains(rr.Body.String(), qemu.KernelArgsAVX) {
		t.Fatalf("pin with AVX: %d %s", rr.Code, rr.Body.String())
	}
	if got := saved(); got.QEMUBuild != "11.1.3-pvm1" || !got.WHPXAVX {
		t.Fatalf("after pin: %+v", got)
	}
	if cached, _ := s.getSpec(spec.Name); cached.QEMUBuild != "11.1.3-pvm1" {
		t.Fatalf("the daemon would start the vm with %+v", cached)
	}

	// an unconsumed snapshot holds the CPU arguments it was taken with
	manifest := filepath.Join(s.P.VMDir(spec.Name), "snapshot.json")
	if err := os.WriteFile(manifest, []byte(`{"name":"dev1","consumed":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if rr := postVMQEMU(s, `{"whpx_avx":false}`); rr.Code != 409 || !strings.Contains(rr.Body.String(), "pvm snapshot rm dev1") {
		t.Errorf("AVX off with a snapshot: %d %s", rr.Code, rr.Body.String())
	}
	// and the build that wrote it
	if err := os.WriteFile(manifest, []byte(`{"name":"dev1","consumed":false,"qemu_build":{"id":"official","source":"official","version":"11.1.3","system_sha256":"bb"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if rr := postVMQEMU(s, `{"build":"default"}`); rr.Code != 409 || !strings.Contains(rr.Body.String(), "restores only into that build") {
		t.Errorf("rebuild with a snapshot of another build: %d %s", rr.Code, rr.Body.String())
	}
	if err := os.Remove(manifest); err != nil {
		t.Fatal(err)
	}

	if rr := postVMQEMU(s, `{"build":"default","whpx_avx":false}`); rr.Code != 200 || !strings.Contains(rr.Body.String(), `"want_kernel_args":"noxsave"`) {
		t.Fatalf("back to default: %d %s", rr.Code, rr.Body.String())
	}
	if got := saved(); got.QEMUBuild != "" || got.WHPXAVX {
		t.Fatalf("after default: %+v", got)
	}
}

func TestVMQEMURefusesAVXItCannotGive(t *testing.T) {
	s, _ := newPinTestServer(t, qemu.AccelWHPX, nil)
	if rr := postVMQEMU(s, `{"whpx_avx":true}`); rr.Code != 409 || !strings.Contains(rr.Body.String(), "not validated") {
		t.Errorf("AVX on an unvalidated build: %d %s", rr.Code, rr.Body.String())
	}
	s, _ = newPinTestServer(t, qemu.AccelKVM, map[string]bool{qemu.DeclareWHPXAVX: true})
	if rr := postVMQEMU(s, `{"whpx_avx":true}`); rr.Code != 409 || !strings.Contains(rr.Body.String(), "WHPX only") {
		t.Errorf("AVX on KVM: %d %s", rr.Code, rr.Body.String())
	}
}

func TestStatusListsPinnedBuilds(t *testing.T) {
	s, spec := newPinTestServer(t, qemu.AccelWHPX, nil)
	spec.QEMUBuild = "11.1.3-pvm1"
	if err := spec.Save(s.P); err != nil {
		t.Fatal(err)
	}
	s.cacheSpec(spec)
	rr := httptest.NewRecorder()
	s.handler().ServeHTTP(rr, httptest.NewRequest("GET", "/v1/status", nil))
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"qemu_builds":[{`) || !strings.Contains(rr.Body.String(), `"vms":["dev1"]`) {
		t.Fatalf("status: %d %s", rr.Code, rr.Body.String())
	}
}

func TestAVXByDefault(t *testing.T) {
	ok := map[string]bool{qemu.DeclareWHPXAVX: true}
	for _, c := range []struct {
		name     string
		accel    qemu.Accel
		declares map[string]bool
		config   string
		want     bool
	}{
		{"whpx, validated build", qemu.AccelWHPX, ok, "", true},
		{"whpx, auto", qemu.AccelWHPX, ok, "whpx_avx: auto\n", true},
		{"kill switch", qemu.AccelWHPX, ok, "whpx_avx: off\n", false},
		{"build not validated", qemu.AccelWHPX, nil, "", false},
		{"kvm", qemu.AccelKVM, ok, "", false},
	} {
		s, _ := newPinTestServer(t, c.accel, c.declares)
		if c.config != "" {
			if err := os.WriteFile(s.P.ConfigFile(), []byte(c.config), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		got, err := s.avxByDefault(s.TC, c.accel)
		if err != nil || got != c.want {
			t.Errorf("%s: avxByDefault = %v, %v; want %v", c.name, got, err, c.want)
		}
	}
}

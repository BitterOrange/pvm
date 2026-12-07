package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"

	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

// vmQEMURequest changes the build a VM runs on, its AVX setting and its
// virgl GPU. Build is a pvm-qemu tag, "official", or "default" to
// follow the default build; empty keeps the current pin. A nil WHPXAVX or
// Virgl keeps the setting.
type vmQEMURequest struct {
	Build   string `json:"build,omitempty"`
	WHPXAVX *bool  `json:"whpx_avx,omitempty"`
	Virgl   *bool  `json:"virgl,omitempty"`
}

// handleVMQEMU pins a stopped VM to a build, or back to the default, and
// sets its AVX profile and virgl GPU. The new kernel args are applied at
// its next start.
// vm.json is written under qemu.lock, so pvm qemu rm never removes a build
// that a VM was just pinned to.
func (s *Server) handleVMQEMU(w http.ResponseWriter, r *http.Request) {
	spec, err := s.getSpec(r.PathValue("name"))
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	var req vmQEMURequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	if req.Build == "" && req.WHPXAVX == nil && req.Virgl == nil {
		writeErr(w, 400, fmt.Errorf("nothing to change: give a build (a tag, official or default), --avx/--no-avx or --virgl/--no-virgl"))
		return
	}
	if req.Build != "" && req.Build != "default" && !validBuildID(req.Build) {
		writeErr(w, 400, fmt.Errorf("invalid QEMU build %q (want a pvm-qemu tag, official or default)", req.Build))
		return
	}
	lock := qemu.LockVM(spec.Name)
	lock.Lock()
	defer lock.Unlock()
	spec, err = vm.Load(s.P, spec.Name)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if st, err := s.instance(spec).Running(); err != nil {
		writeErr(w, 500, err)
		return
	} else if st != nil {
		writeErr(w, 409, fmt.Errorf("vm %s is running; stop it first (`pvm stop %s`)", spec.Name, spec.Name))
		return
	}
	next := *spec
	switch req.Build {
	case "":
	case "default":
		next.QEMUBuild = ""
	default:
		next.QEMUBuild = req.Build
	}
	if req.WHPXAVX != nil {
		next.WHPXAVX = *req.WHPXAVX
	}
	if req.Virgl != nil {
		next.Virgl = *req.Virgl
	}
	if next.WHPXAVX && next.Role == "gateway" {
		writeErr(w, 409, fmt.Errorf("gateway %s runs without AVX; it only forwards traffic", spec.Name))
		return
	}
	if next.Virgl && next.Role == "gateway" {
		writeErr(w, 409, fmt.Errorf("gateway %s has no display; it only forwards traffic", spec.Name))
		return
	}
	tc, accel, err := s.qemuFor(&next)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	if err := checkAVXRequest(next.WHPXAVX, accel, tc); err != nil {
		if req.WHPXAVX == nil {
			err = fmt.Errorf("%w; or keep the safe profile: add --no-avx", err)
		}
		writeErr(w, 409, err)
		return
	}
	if err := checkVirglRequest(next.Virgl, tc); err != nil {
		if req.Virgl == nil {
			err = fmt.Errorf("%w; or add --no-virgl", err)
		}
		writeErr(w, 409, err)
		return
	}
	if err := s.checkSnapshotPin(spec, &next, tc); err != nil {
		writeErr(w, 409, err)
		return
	}
	prof, err := s.cpuProfile(&next, tc, accel)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if err := qemu.LockState(s.P, func() error {
		if next.QEMUBuild != "" {
			st, err := qemu.LoadState(s.P)
			if err != nil {
				return err
			}
			if st.Find(next.QEMUBuild) == nil {
				return fmt.Errorf("QEMU build %s was removed meanwhile; see pvm qemu ls", next.QEMUBuild)
			}
		}
		return next.Save(s.P)
	}); err != nil {
		writeErr(w, 500, fmt.Errorf("save %s spec: %w", spec.Name, err))
		return
	}
	s.cacheSpec(&next)
	log.Printf("vm %s: QEMU build %s, AVX %v, virgl %v", spec.Name, buildLabel(next.QEMUBuild), next.WHPXAVX, next.Virgl)
	// A gateway pinned to a failing build blocks its cluster; moving it
	// to a usable build unblocks it without waiting for qemu.json to change.
	if next.Role == "gateway" && s.hasBlockedClusters() {
		go s.recoverClusters()
	}
	writeJSON(w, 200, map[string]any{
		"vm":               next.Name,
		"qemu_build":       next.QEMUBuild,
		"build":            buildString(tc),
		"whpx_avx":         next.WHPXAVX,
		"virgl":            next.Virgl,
		"avx_active":       prof.AVX,
		"kernel_args":      next.KernelArgs,
		"want_kernel_args": prof.KernelArgs(),
	})
}

// checkSnapshotPin refuses a change while an unconsumed RAM snapshot
// would no longer restore: it restores only into the build and CPU
// arguments that wrote it.
func (s *Server) checkSnapshotPin(cur, next *vm.Spec, tc *qemu.Toolchain) error {
	m, err := qemu.LoadManifest(s.P.VMDir(cur.Name))
	if errors.Is(err, qemu.ErrNoSnapshot) {
		return nil
	}
	if err != nil {
		return err
	}
	if m.Consumed {
		return nil
	}
	if m.QEMUBuild != nil && tc.Build != nil && !m.QEMUBuild.Same(tc.Build) {
		return fmt.Errorf("vm %s has a RAM snapshot taken with %s, which restores only into that build; restore it first (pvm start %s) or drop it (pvm snapshot rm %s)", cur.Name, m.QEMUBuild, cur.Name, cur.Name)
	}
	if next.Virgl && !cur.Virgl {
		return fmt.Errorf("vm %s has a RAM snapshot, and a VM with a virgl GPU has none (QEMU cannot save its GPU state); restore it first (pvm start %s) or drop it (pvm snapshot rm %s)", cur.Name, cur.Name, cur.Name)
	}
	if next.WHPXAVX != cur.WHPXAVX {
		return fmt.Errorf("vm %s has a RAM snapshot, which restores only with the CPU arguments it was taken with; restore it first (pvm start %s) or drop it (pvm snapshot rm %s)", cur.Name, cur.Name, cur.Name)
	}
	return nil
}

func buildString(tc *qemu.Toolchain) string {
	if tc.Build == nil {
		return tc.System
	}
	return tc.Build.String()
}

func buildLabel(id string) string {
	if id == "" {
		return "default"
	}
	return id
}

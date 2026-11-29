package daemon

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

// wantKernelArgs returns the guest kernel args the VM's CPU profile needs.
// ok is false while the VM runs on another accelerator than its build's
// own (a TCG fallback), when its args must be left as they are.
func (s *Server) wantKernelArgs(spec *vm.Spec, st *qemu.RunState) (want string, ok bool, err error) {
	tc, accel, err := s.qemuFor(spec)
	if err != nil {
		return "", false, err
	}
	if st != nil && st.Accel != "" && st.Accel != accel {
		return "", false, nil
	}
	prof, err := s.cpuProfile(spec, tc, accel)
	if err != nil {
		return "", false, err
	}
	return prof.KernelArgs(), true, nil
}

// kernelArgsCheck is a guest shell test that grub.cfg carries every arg of
// want and no other arg pvm manages.
func kernelArgsCheck(want string) string {
	check := "sync"
	for _, a := range qemu.ManagedKernelArgs {
		grep := "sudo grep -qwF -- " + shellQuote(a) + " /boot/grub/grub.cfg"
		if slices.Contains(strings.Fields(want), a) {
			check += " && " + grep
		} else {
			check += " && ! " + grep
		}
	}
	return check
}

// installKernelArgs makes the guest's grub boot with want: it writes or
// deletes the pvm drop-in, runs update-grub and checks grub.cfg. A guest
// whose grub.cfg already matches is left alone.
func (s *Server) installKernelArgs(ctx context.Context, spec *vm.Spec, want string) error {
	if err := vm.ValidateKernelArgs(want); err != nil {
		return err
	}
	check := kernelArgsCheck(want)
	if _, err := s.sshRunCtx(ctx, spec, check); err == nil {
		return nil
	}
	write := "sudo rm -f " + vm.GrubKernelArgsPath
	if want != "" {
		write = "printf %s " + shellQuote(vm.GrubKernelArgsContent(want)) + " | sudo tee " + vm.GrubKernelArgsPath + " >/dev/null"
	}
	if out, err := s.sshRunCtx(ctx, spec, write+" && sudo update-grub 2>&1"); err != nil {
		return fmt.Errorf("set guest kernel args %q: update-grub: %v%s", want, err, indentOutput(out))
	}
	if out, err := s.sshRunCtx(ctx, spec, check); err != nil {
		return fmt.Errorf("guest grub does not carry kernel args %q after update-grub: %v%s", want, err, indentOutput(out))
	}
	return nil
}

// cmdlineMatches reports whether a booted kernel's cmdline has every arg
// of want and no other arg pvm manages.
func cmdlineMatches(cmdline, want string) bool {
	have := strings.Fields(cmdline)
	for _, a := range qemu.ManagedKernelArgs {
		if slices.Contains(have, a) != slices.Contains(strings.Fields(want), a) {
			return false
		}
	}
	return true
}

// reconcileKernelArgs brings a user VM's guest kernel args to what its CPU
// profile needs, in either direction: after the first boot of a base
// image, after `pvm qemu use --vm ... --avx|--no-avx`, and after
// whpx_avx: off. It records the new args, cold-boots (a -no-reboot guest
// cannot restart itself) and checks /proc/cmdline. On a mismatch the VM
// is stopped and marked pending, so its next boot runs on the CPU model
// that is safe without the args. spec is updated in place.
func (s *Server) reconcileKernelArgs(ctx context.Context, spec *vm.Spec, seq uint64) error {
	st, err := s.instance(spec).Running()
	if err != nil {
		return err
	}
	want, ok, err := s.wantKernelArgs(spec, st)
	if err != nil {
		// The build cannot be resolved now; the VM's next start reports
		// why. Pending args are still those recorded for its build.
		if !spec.KernelArgsPending {
			log.Printf("vm %s: kernel args left as they are: %v", spec.Name, err)
			return nil
		}
		want, ok = spec.KernelArgs, true
	}
	if !ok || (!spec.KernelArgsPending && want == spec.KernelArgs) {
		return nil
	}
	if err := s.installKernelArgs(ctx, spec, want); err != nil {
		return err
	}
	s.stageIfCurrent(spec.Name, seq, "provision", "cold boot to apply kernel args "+kernelArgsLabel(want))
	err = s.withInstallVM(ctx, spec, seq, func(fresh *vm.Spec) error {
		if err := s.recordKernelArgs(fresh, want); err != nil {
			return err
		}
		log.Printf("vm %s: cold boot to apply guest kernel args %s", fresh.Name, kernelArgsLabel(want))
		if err := s.instance(fresh).Stop(); err != nil {
			return fmt.Errorf("stop for kernel args: %w", err)
		}
		s.invalidateAgent(fresh.Name)
		if _, _, err := s.startVM(ctx, fresh); err != nil {
			return fmt.Errorf("restart for kernel args: %w; run `pvm start %s`", err, fresh.Name)
		}
		return nil
	})
	if err != nil {
		return err
	}
	spec.KernelArgs, spec.KernelArgsPending = want, false
	if err := s.waitSSHCtx(ctx, spec, 6*time.Minute); err != nil {
		return fmt.Errorf("after kernel-args cold boot: %w", err)
	}
	cmdline, err := s.sshRunCtx(ctx, spec, "cat /proc/cmdline")
	if err != nil {
		return fmt.Errorf("read guest kernel cmdline: %w", err)
	}
	if !cmdlineMatches(cmdline, want) {
		bootErr := fmt.Errorf("booted without kernel args %s (cmdline: %s)", kernelArgsLabel(want), strings.TrimSpace(cmdline))
		pendingErr := s.setKernelArgsPending(spec, true)
		stopErr := s.instance(spec).Stop()
		if pendingErr == nil && stopErr == nil {
			return fmt.Errorf("%w; vm stopped and safe boot state restored", bootErr)
		}
		return errors.Join(bootErr, pendingErr, stopErr)
	}
	return nil
}

// recordKernelArgs stores the args grub now carries, so the next boot
// gets the CPU model they make safe. The caller holds the VM lock and
// cold-boots afterwards.
func (s *Server) recordKernelArgs(spec *vm.Spec, args string) error {
	prevArgs, prevPending := spec.KernelArgs, spec.KernelArgsPending
	spec.KernelArgs, spec.KernelArgsPending = args, false
	if err := spec.Save(s.P); err != nil {
		spec.KernelArgs, spec.KernelArgsPending = prevArgs, prevPending
		return fmt.Errorf("save %s spec: %w", spec.Name, err)
	}
	s.cacheSpec(spec)
	return nil
}

func kernelArgsLabel(args string) string {
	if args == "" {
		return "(none)"
	}
	return fmt.Sprintf("%q", args)
}

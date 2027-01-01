package qemu

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildArgsWithoutVirtio9p(t *testing.T) {
	tc := &Toolchain{System: "qemu-test", FirmwareDir: "/fw", Build: &BuildIdentity{ID: "t"}, Caps: Caps{Virtio9p: false}}
	cfg := testCfg(AccelTCG)
	if _, err := BuildArgs(tc, cfg); err == nil || !strings.Contains(err.Error(), "--share none") {
		t.Fatalf("default share must fail explicitly without 9p: %v", err)
	}
	cfg.NoShare = true
	cfg.ExtraMounts = nil
	if _, err := BuildArgs(tc, cfg); err != nil {
		t.Fatalf("no-share VM should build without 9p: %v", err)
	}
	cfg.ExtraMounts = []Mount{{Tag: "pvm0", HostPath: "/d/mounts/slot1"}}
	if _, err := BuildArgs(tc, cfg); err == nil {
		t.Fatal("extra mount must fail without 9p")
	}
}

func TestBuildArgsWithVirtio9pDynamicSlots(t *testing.T) {
	tc := &Toolchain{System: "qemu-test", FirmwareDir: "/fw", Build: &BuildIdentity{ID: "t"}, Caps: Caps{Virtio9p: true}}
	cfg := testCfg(AccelWHPX)
	cfg.ExtraMounts = []Mount{{Tag: "pvm2", HostPath: "/d/mounts/slot3"}}
	args, err := BuildArgs(tc, cfg)
	if err != nil {
		t.Fatal(err)
	}
	j := joined(args)
	for _, want := range []string{
		"local,id=fs0,path=/share,security_model=none",
		"virtio-9p-pci-non-transitional,id=fs0,fsdev=fs0,mount_tag=pvmshare,bus=rp0",
		"local,id=fs1,path=" + filepath.Join("/d", "mounts", "slot1") + ",security_model=none",
		"local,id=fs13,path=" + filepath.Join("/d", "mounts", "slot13") + ",security_model=none",
		"virtio-9p-pci-non-transitional,id=fs3,fsdev=fs3,mount_tag=pvm2,bus=rp3",
	} {
		if !strings.Contains(j, want) {
			t.Errorf("args missing %q\nargs: %s", want, j)
		}
	}
	if strings.Contains(j, "mount_tag=pvm0") || strings.Contains(j, "mount_tag=pvm1") {
		t.Errorf("inactive slots must not have front-end devices: %s", j)
	}
}

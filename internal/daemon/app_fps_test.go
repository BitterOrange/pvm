package daemon

import (
	"os/exec"
	"runtime"
	"testing"
)

func TestXpraFpsPython(t *testing.T) {
	py := "python3"
	if runtime.GOOS == "windows" {
		py = "python"
	}
	pyPath, err := exec.LookPath(py)
	if err != nil {
		t.Skipf("%s not found: %v", py, err)
	}
	if err := exec.Command(pyPath, "-c", "import sys").Run(); err != nil {
		t.Skipf("%s is not runnable: %v", pyPath, err)
	}
	cmd := exec.Command(pyPath, "-B", "test_xpra_fps.py")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("test_xpra_fps.py failed: %v\n%s", err, out)
	}
}

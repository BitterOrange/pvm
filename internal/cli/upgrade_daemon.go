package cli

import "fmt"

func prepareDaemonForRuntimeChange(goos string, daemonRunning, noRestart bool, stop func() int) error {
	if goos != "windows" || !daemonRunning || noRestart {
		return nil
	}
	if stop() != 0 {
		return fmt.Errorf("could not stop the daemon before replacing pvm; retry the command or restore with `pvm upgrade --rollback -y`")
	}
	return nil
}

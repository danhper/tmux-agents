package termfocus

import "golang.org/x/sys/unix"

func readProcess(pid int) (Process, int, bool) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || int(info.Proc.P_pid) != pid {
		return Process{}, 0, false
	}
	return Process{
		PID:  pid,
		Name: unix.ByteSliceToString(info.Proc.P_comm[:]),
	}, int(info.Eproc.Ppid), true
}

func executable(pid int) string {
	buf, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return ""
	}
	execPath, _ := parseProcArgs2(buf)
	return execPath
}

func readProcessEnv(pid int) map[string]string {
	buf, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return nil
	}
	_, env := parseProcArgs2(buf)
	return env
}

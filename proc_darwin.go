//go:build darwin

package main

import "golang.org/x/sys/unix"

// parentInfo returns a process's parent and its command name.
func parentInfo(pid int) (ppid int, comm string, ok bool) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || kp.Proc.P_pid == 0 {
		return 0, "", false
	}
	b := make([]byte, 0, len(kp.Proc.P_comm))
	for _, c := range kp.Proc.P_comm {
		if c == 0 {
			break
		}
		b = append(b, byte(c))
	}
	return int(kp.Eproc.Ppid), string(b), true
}

package store

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// Process names a process. The start time tells it from a later process that got the same pid.
type Process struct {
	PID       int   // 0 if there is none
	StartedAt int64 // Unix microseconds
}

// ThisProcess returns the calling process.
func ThisProcess() (Process, error) {
	return processOf(os.Getpid())
}

// Running says whether the process still exists.
func (p Process) Running() bool {
	now, err := processOf(p.PID)
	return err == nil && now == p
}

func processOf(pid int) (Process, error) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return Process{}, fmt.Errorf("find process %d: %w", pid, err)
	}
	return Process{PID: pid, StartedAt: info.Proc.P_starttime.Nano() / 1000}, nil
}

package store

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// Process names a process. The start time tells it from a later process that got the same pid.
type Process struct {
	PID       int   // 0 if there is none
	StartedAt int64 // Unix microseconds
}

// kinfoProc is replaced in tests.
var kinfoProc = unix.SysctlKinfoProc

// ThisProcess returns the calling process.
func ThisProcess() (Process, error) {
	return processOf(os.Getpid())
}

// Running says whether the process may still exist. It is false only if that is sure: there is no
// process with this pid, or it started at another time. After a failed look it is true, because the
// work of a process that is wrongly taken for dead would be given to a second one.
func (p Process) Running() bool {
	if p.PID <= 0 { // for kill these are groups of processes
		return false
	}
	now, err := processOf(p.PID)
	if err != nil {
		return !errors.Is(unix.Kill(p.PID, 0), unix.ESRCH)
	}
	return now == p
}

// Terminate asks the process to end. It returns an error and does nothing if it is not sure that the pid
// still belongs to this process.
func (p Process) Terminate() error {
	if p.PID <= 0 {
		return errors.New("no process")
	}
	now, err := processOf(p.PID)
	if err != nil {
		return err
	}
	if now != p {
		return fmt.Errorf("process %d is another one now", p.PID)
	}
	if err := unix.Kill(p.PID, unix.SIGTERM); err != nil {
		return fmt.Errorf("stop process %d: %w", p.PID, err)
	}
	return nil
}

// processOf looks up a process. The error does not say whether the process exists: for a missing
// one it is EIO, as for other short answers of the system.
func processOf(pid int) (Process, error) {
	for {
		info, err := kinfoProc("kern.proc.pid", pid)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return Process{}, fmt.Errorf("find process %d: %w", pid, err)
		}
		return Process{PID: pid, StartedAt: info.Proc.P_starttime.Nano() / 1000}, nil
	}
}

package script

import "golang.org/x/sys/unix"

// parentPIDs maps every running process to its parent, read from the kernel's process table.
func parentPIDs() map[int]int {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil
	}
	parents := make(map[int]int, len(procs))
	for _, p := range procs {
		parents[int(p.Proc.P_pid)] = int(p.Eproc.Ppid)
	}
	return parents
}

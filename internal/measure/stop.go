package measure

import (
	"os"
	"strconv"
	"syscall"
)

// Running tells whether the process pid exists and has not ended: a zombie has.
func Running(pid int) bool {
	_, state, err := stat(pid)
	return err == nil && state != 'Z' && state != 'X'
}

// WriteStderr appends msg to the error output of the process pid, so that it is read with what the command has
// already written. It never waits: what a full pipe cannot take is lost.
func WriteStderr(pid int, msg string) error {
	// Plain system calls: os.File would wait for a full pipe to be read.
	fd, err := syscall.Open("/proc/"+strconv.Itoa(pid)+"/fd/2",
		syscall.O_WRONLY|syscall.O_APPEND|syscall.O_NONBLOCK|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	_, err = syscall.Write(fd, []byte(msg))
	return err
}

// KillShell kills the shell pid with its descendants and, when it leads its session, the processes of that session.
// It is what stops a command that has no process group of its own: a process that has left the session and whose
// parent has ended escapes it.
func KillShell(pid int) {
	if pid <= 1 {
		return
	}
	// Frozen first, then killed: a parent killed at once would leave its children out of reach, and a running one
	// could start more while the list is read.
	frozen := map[int]bool{}
	for found := true; found; {
		found = false
		for _, p := range family(pid) {
			if !frozen[p] {
				syscall.Kill(p, syscall.SIGSTOP)
				frozen[p], found = true, true
			}
		}
	}
	for p := range frozen {
		syscall.Kill(p, syscall.SIGKILL)
	}
}

// family lists the shell pid, the processes of the session it leads and all their descendants. Newton and init are
// never part of it.
func family(pid int) []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return []int{pid}
	}
	children := map[int][]int{}
	members := []int{pid}
	leader := false
	var session []int
	for _, e := range entries {
		p, err := strconv.Atoi(e.Name())
		if err != nil || p <= 1 || p == os.Getpid() {
			continue
		}
		f, err := statFields(p)
		if err != nil {
			continue
		}
		parent, _ := strconv.Atoi(f[1])
		children[parent] = append(children[parent], p)
		if sid, _ := strconv.Atoi(f[3]); sid == pid {
			if p == pid {
				leader = true
			} else {
				session = append(session, p)
			}
		}
	}
	if leader {
		members = append(members, session...)
	}
	seen := map[int]bool{}
	var out []int
	for len(members) > 0 {
		p := members[0]
		members = members[1:]
		if seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
		members = append(members, children[p]...)
	}
	return out
}

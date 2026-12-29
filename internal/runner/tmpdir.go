package runner

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// tmpScript runs as sh in a new user and mount namespace: $1 is the directory to mount on /tmp, the rest is the
// command to run. The capabilities needed to mount are dropped before the command, and no step changes the pid.
//
// In such a namespace the files of root seem to belong to nobody, and ssh refuses a configuration like that: it is
// given a copy, made on a tmpfs that only this namespace sees.
const tmpScript = `set -e
dir=$1
shift
if [ -d /etc/ssh/ssh_config.d ]; then
	mount -t tmpfs tmpfs /tmp
	cp -RL /etc/ssh/ssh_config.d /tmp/ssh
	mount --bind /tmp/ssh /etc/ssh/ssh_config.d
	umount /tmp
fi
mount --bind "$dir" /tmp
exec setpriv --ambient-caps=-all --inh-caps=-all -- "$@"`

// tmpPrefix is the command prefix that gives what follows it dir as its /tmp. unshare, sh and setpriv all exec the
// next program: the pid is the one of the command.
func tmpPrefix(dir string) []string {
	return []string{"unshare", "--user", "--map-current-user", "--keep-caps", "--mount", "--propagation", "slave",
		"sh", "-c", tmpScript, "sh", dir}
}

// PrepareTmp creates the directory of a private /tmp, with the permissions of /tmp.
func PrepareTmp(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o777|os.ModeSticky)
}

// ProbeTmp reports why dir cannot be mounted as a private /tmp on this machine (namespaces refused, tool
// missing), or nil when it can.
func ProbeTmp(dir string) error {
	argv := append(tmpPrefix(dir), "true")
	out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w : %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// killTmpWait bounds KillTmp: a process stuck in the kernel dies only when it leaves it.
const killTmpWait = 5 * time.Second

// errMachineTmp protects the machine: every process of the user has that /tmp.
var errMachineTmp = errors.New("ce dossier est le /tmp de la machine")

// KillTmp stops every process of the user whose /tmp is dir: what an agent launched, even out of its process group,
// without its marker or in another systemd group, like Chrome. A process cannot shed this mark. It starts over until
// it sees none left, for 5 s at most, and returns the number of processes stopped. A missing dir has none.
func KillTmp(dir string) (int, error) {
	want, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if machine, err := os.Stat("/tmp"); err != nil || os.SameFile(want, machine) {
		return 0, errors.Join(errMachineTmp, err)
	}
	killed := map[int]bool{}
	for begin := time.Now(); ; time.Sleep(10 * time.Millisecond) {
		entries, err := os.ReadDir("/proc")
		if err != nil {
			return len(killed), nil // no /proc: nothing to do
		}
		left := 0
		for _, e := range entries {
			pid, err := strconv.Atoi(e.Name())
			if err != nil || pid == os.Getpid() {
				continue
			}
			// Fails for the process of another user, and for one that has ended.
			got, err := os.Stat("/proc/" + e.Name() + "/root/tmp")
			if err != nil || !os.SameFile(want, got) {
				continue
			}
			left++
			if syscall.Kill(pid, syscall.SIGKILL) == nil {
				killed[pid] = true
			}
		}
		if left == 0 {
			return len(killed), nil
		}
		if time.Since(begin) > killTmpWait {
			return len(killed), fmt.Errorf("%d processus tournent encore avec %s comme /tmp", left, dir)
		}
	}
}

// RemoveTmp stops the processes whose /tmp is dir, then deletes it with RemoveTree.
func RemoveTmp(dir string) error {
	_, killErr := KillTmp(dir)
	if errors.Is(killErr, errMachineTmp) {
		return killErr
	}
	if err := RemoveTree(dir); err != nil {
		return errors.Join(killErr, err)
	}
	return killErr
}

// RemoveTree deletes dir and all it holds, without following any link. Read-only directories, like those of the Go
// module cache, are made writable for a second try. A missing dir is not an error.
func RemoveTree(dir string) error {
	if os.RemoveAll(dir) == nil {
		return nil
	}
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			if info, err := d.Info(); err == nil {
				os.Chmod(path, info.Mode()|0o700)
			}
		}
		return nil // what cannot be fixed makes the second removal fail
	})
	return os.RemoveAll(dir)
}

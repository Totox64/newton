package runner

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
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

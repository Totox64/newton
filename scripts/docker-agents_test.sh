#!/bin/sh
# Test du script d'installation du Docker réservé, à blanc : aucun appel à systemd ni à Docker.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
script=$here/docker-agents.sh
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
fail() { printf 'ÉCHEC : %s\n' "$*" >&2; exit 1; }

# Outils réels nécessaires au script, plus de faux newuidmap, newgidmap et slirp4netns.
mkdir -p "$tmp/bin" "$tmp/bin-sans-uidmap"
for tool in sh mkdir cat grep id rm printf; do
	path=$(command -v "$tool" || true)
	[ -n "$path" ] && [ -x "$path" ] || continue
	ln -s "$path" "$tmp/bin/$tool"
	ln -s "$path" "$tmp/bin-sans-uidmap/$tool"
done
for tool in newuidmap newgidmap slirp4netns; do
	printf '#!/bin/sh\nexit 0\n' > "$tmp/bin/$tool"
	chmod +x "$tmp/bin/$tool"
done
for tool in newgidmap slirp4netns; do cp "$tmp/bin/$tool" "$tmp/bin-sans-uidmap/$tool"; done
user=$(id -un)
printf '%s:100000:65536\n' "$user" > "$tmp/subuid"
cp "$tmp/subuid" "$tmp/subgid"

run() {
	env -i HOME="$tmp/home" XDG_RUNTIME_DIR="$tmp/run" PATH="$1" NEWTON_DOCKER_DRY=1 \
		NEWTON_DOCKER_SUBUID="$tmp/subuid" NEWTON_DOCKER_SUBGID="$tmp/subgid" "$tmp/bin/sh" "$script" "$2"
}

unit=$tmp/home/.config/systemd/user/newton-docker.service
daemon=$tmp/home/.config/newton-docker/daemon.json

run "$tmp/bin" install >/dev/null || fail "installation à blanc"
[ -f "$unit" ] || fail "service non écrit"
for want in \
	'ExecStart=/usr/bin/dockerd-rootless.sh --host=unix://%t/newton-docker.sock --data-root=%h/.local/share/newton-docker --exec-root=%t/newton-docker-exec --pidfile=%t/newton-docker.pid --config-file=%h/.config/newton-docker/daemon.json' \
	'Environment=DOCKERD_ROOTLESS_ROOTLESSKIT_STATE_DIR=%t/newton-docker-rootlesskit' \
	'Environment=DOCKERD_ROOTLESS_ROOTLESSKIT_NET=slirp4netns' \
	'Type=notify' 'NotifyAccess=all' 'Delegate=yes' 'KillMode=mixed' 'Restart=on-failure' 'WantedBy=default.target'; do
	grep -qxF "$want" "$unit" || fail "ligne absente du service : $want"
done
[ "$(cat "$daemon")" = '{}' ] || fail "daemon.json inattendu"

cp "$unit" "$tmp/avant"
run "$tmp/bin" install >/dev/null || fail "seconde installation"
cmp -s "$unit" "$tmp/avant" 2>/dev/null || [ "$(cat "$unit")" = "$(cat "$tmp/avant")" ] || fail "la seconde installation change le service"

run "$tmp/bin" uninstall >/dev/null || fail "désinstallation"
[ ! -e "$unit" ] && [ ! -e "$daemon" ] || fail "fichiers restés après la désinstallation"

if out=$(run "$tmp/bin-sans-uidmap" install 2>&1); then fail "installation acceptée sans newuidmap"; fi
printf '%s' "$out" | grep -q 'sudo apt install uidmap slirp4netns' || fail "message sans la commande apt : $out"

: > "$tmp/subuid"
if out=$(run "$tmp/bin" install 2>&1); then fail "installation acceptée sans plage subuid"; fi
printf '%s' "$out" | grep -q 'subuid' || fail "message sans subuid : $out"

echo "docker-agents : tests réussis"

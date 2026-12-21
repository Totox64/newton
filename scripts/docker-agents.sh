#!/bin/sh
# Docker réservé aux agents de Newton : un démon Docker sans droits administrateur, lancé par un service
# systemd de l'utilisateur, avec son propre socket et ses propres données. Il ne touche jamais au Docker
# du système, au contexte `docker` de l'utilisateur, à /var/run/docker.sock ni à ~/.docker.
#
#   scripts/docker-agents.sh install            installe et démarre le service
#   scripts/docker-agents.sh status             dit si le service tourne et si le socket répond
#   scripts/docker-agents.sh uninstall [--purge] arrête et retire le service ; --purge supprime aussi les images
#
# Prérequis : sudo apt install uidmap slirp4netns (et Docker, qui fournit dockerd-rootless.sh).
set -eu

dry=${NEWTON_DOCKER_DRY:-}
subuid=${NEWTON_DOCKER_SUBUID:-/etc/subuid}
subgid=${NEWTON_DOCKER_SUBGID:-/etc/subgid}
runtime=${XDG_RUNTIME_DIR:-/run/user/$(id -u)}
unit_dir=$HOME/.config/systemd/user
unit=$unit_dir/newton-docker.service
conf_dir=$HOME/.config/newton-docker
daemon_json=$conf_dir/daemon.json
data=$HOME/.local/share/newton-docker
sock=$runtime/newton-docker.sock

say() { printf '%s\n' "$*"; }
die() { printf 'docker-agents : %s\n' "$*" >&2; exit 1; }

check_prereqs() {
	for tool in newuidmap newgidmap slirp4netns; do
		command -v "$tool" >/dev/null 2>&1 ||
			die "$tool est introuvable. Installe-le d'abord : sudo apt install uidmap slirp4netns"
	done
	if [ -z "$dry" ]; then
		[ -x /usr/bin/dockerd-rootless.sh ] ||
			die "/usr/bin/dockerd-rootless.sh est introuvable : installe Docker (paquet docker-ce-rootless-extras)."
	fi
	user=$(id -un)
	for f in "$subuid" "$subgid"; do
		grep -q "^$user:" "$f" 2>/dev/null ||
			die "aucune plage pour $user dans $f (subuid/subgid) : sudo usermod --add-subuids 100000-165535 --add-subgids 100000-165535 $user"
	done
}

write_unit() {
	mkdir -p "$unit_dir" "$conf_dir"
	cat > "$unit" <<'EOF'
[Unit]
Description=Docker réservé aux agents de Newton (sans droits administrateur)
Documentation=https://docs.docker.com/engine/security/rootless/

[Service]
Environment=PATH=/usr/bin:/sbin:/usr/sbin:/bin
Environment=DOCKERD_ROOTLESS_ROOTLESSKIT_STATE_DIR=%t/newton-docker-rootlesskit
Environment=DOCKERD_ROOTLESS_ROOTLESSKIT_NET=slirp4netns
ExecStart=/usr/bin/dockerd-rootless.sh --host=unix://%t/newton-docker.sock --data-root=%h/.local/share/newton-docker --exec-root=%t/newton-docker-exec --pidfile=%t/newton-docker.pid --config-file=%h/.config/newton-docker/daemon.json
ExecReload=/bin/kill -s HUP $MAINPID
TimeoutSec=0
RestartSec=2
Restart=on-failure
StartLimitBurst=3
LimitNOFILE=infinity
LimitNPROC=infinity
LimitCORE=infinity
TasksMax=infinity
Delegate=yes
Type=notify
NotifyAccess=all
KillMode=mixed

[Install]
WantedBy=default.target
EOF
	[ -f "$daemon_json" ] || printf '{}\n' > "$daemon_json"
}

wait_ready() {
	i=0
	while [ $i -lt 60 ]; do
		if DOCKER_HOST=unix://$sock DOCKER_CONFIG=$conf_dir docker info >/dev/null 2>&1; then
			return 0
		fi
		i=$((i + 1))
		sleep 1
	done
	die "le Docker réservé ne répond pas après 60 s : journalctl --user -u newton-docker"
}

install() {
	check_prereqs
	write_unit
	say "Service écrit : $unit"
	[ -n "$dry" ] && return 0
	systemctl --user daemon-reload
	systemctl --user enable --now newton-docker.service
	wait_ready
	say "Docker réservé aux agents prêt : DOCKER_HOST=unix://$sock"
	say "Ton Docker et ton contexte docker ne sont pas modifiés."
}

status() {
	if systemctl --user is-active --quiet newton-docker.service 2>/dev/null; then
		say "service newton-docker : actif"
	else
		say "service newton-docker : arrêté ou absent"
	fi
	if DOCKER_HOST=unix://$sock DOCKER_CONFIG=$conf_dir docker info >/dev/null 2>&1; then
		say "socket $sock : répond"
	else
		say "socket $sock : ne répond pas"
		return 1
	fi
}

uninstall() {
	if [ -z "$dry" ]; then
		systemctl --user disable --now newton-docker.service 2>/dev/null || true
	fi
	rm -f "$unit" "$daemon_json"
	[ -z "$dry" ] && systemctl --user daemon-reload
	say "Service retiré."
	if [ "${1:-}" = "--purge" ]; then
		if [ -z "$dry" ] && command -v rootlesskit >/dev/null 2>&1; then
			# Les images appartiennent aux identifiants de l'espace de noms : rootlesskit les supprime sans sudo.
			rootlesskit rm -rf "$data"
		else
			rm -rf "$data"
		fi
		say "Images et conteneurs supprimés ($data)."
	else
		say "Images gardées dans $data (--purge pour les supprimer)."
	fi
}

case "${1:-}" in
install) install ;;
status) status ;;
uninstall) shift; uninstall "${1:-}" ;;
*) die "usage : $0 install | status | uninstall [--purge]" ;;
esac

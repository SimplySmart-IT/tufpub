#!/usr/bin/env bash
# Runs tufpub in a container that brings everything it calls (keepassxc-cli included), so that
# neither Go nor KeePassXC's command line has to be installed. Needs Docker only.
#
#   scripts/docker.sh [tufpub arguments]     e.g. scripts/docker.sh            (the menu)
#                                                 scripts/docker.sh status
#   scripts/docker.sh --install [dir]        put a "tufpub" command into <dir> (default ~/.local/bin)
#                                            that calls this script
#   scripts/docker.sh --build                build the image again, after an update of the sources
#
# Paths are the same inside the container as outside: the current directory, the directory of the
# KeePassXC database ($TUFPUB_KEEPASS_DB) and the keys directory ($TUFPUB_KEYS) are mounted at their
# own paths, and so are the repositories the menu has opened before, with their keys directory and
# database. A directory the menu should reach for the first time has to be listed in
# $TUFPUB_DOCKER_MOUNTS (several separated by ":"), or start tufpub in it once. The container runs as you, without network
# restrictions (it has to reach the Forgejo server), and is removed when the command ends.
set -euo pipefail

ROOT="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/.." && pwd)"
IMAGE="${TUFPUB_DOCKER_IMAGE:-tufpub:local}"

build() {
	echo "==> building $IMAGE" >&2
	docker build -q -t "$IMAGE" --build-arg "VERSION=$(git -C "$ROOT" describe --tags --always --dirty 2>/dev/null || echo dev)" "$ROOT" >/dev/null
}

case "${1:-}" in
--install)
	dir="${2:-$HOME/.local/bin}"
	mkdir -p "$dir"
	ln -sf "$ROOT/scripts/docker.sh" "$dir/tufpub"
	echo "installed $dir/tufpub -> $ROOT/scripts/docker.sh"
	case ":$PATH:" in *":$dir:"*) ;; *) echo "note: $dir is not in PATH" >&2 ;; esac
	exit 0
	;;
--build)
	build
	exit 0
	;;
esac

docker image inspect "$IMAGE" >/dev/null 2>&1 || build

config="${XDG_CONFIG_HOME:-$HOME/.config}/tufpub"
mkdir -p "$config"

# every directory once, at its own path
declare -A seen=()
mounts=()
mount() {
	local dir
	dir="$(readlink -f "$1" 2>/dev/null || true)"
	[ -n "$dir" ] && [ -d "$dir" ] || return 0
	[ -z "${seen[$dir]:-}" ] || return 0
	seen[$dir]=1
	mounts+=(-v "$dir:$dir")
}
mount "$PWD"
[ -z "${TUFPUB_KEEPASS_DB:-}" ] || mount "$(dirname "$TUFPUB_KEEPASS_DB")"
[ -z "${TUFPUB_KEYS:-}" ] || mount "$TUFPUB_KEYS"
IFS=':' read -r -a extra <<<"${TUFPUB_DOCKER_MOUNTS:-}"
for dir in "${extra[@]}"; do mount "$dir"; done
# what the menu remembers: repositories opened before, with their keys directory and database
if [ -f "$config/repositories.json" ]; then
	while IFS= read -r line; do
		case "$line" in
		keepass_db=*) mount "$(dirname "${line#*=}")" ;;
		*) mount "${line#*=}" ;;
		esac
	done < <(sed -n 's/^ *"\(dir\|keys\|keepass_db\)": "\(.*\)",\{0,1\}$/\1=\2/p' "$config/repositories.json")
fi

# ssh, used by "tufpub deploy", insists on an account for the user it runs as and looks for
# ~/.ssh in the home directory of that account. Both are given at their own paths, read-only.
passwd="$config/passwd"
printf 'root:x:0:0:root:/root:/bin/sh\n%s:x:%s:%s::%s:/bin/sh\n' "$(id -un)" "$(id -u)" "$(id -g)" "$HOME" >"$passwd"
ssh=(-v "$passwd:/etc/passwd:ro")
[ ! -d "$HOME/.ssh" ] || ssh+=(-v "$HOME/.ssh:$HOME/.ssh:ro")
if [ -S "${SSH_AUTH_SOCK:-}" ]; then
	ssh+=(-v "$SSH_AUTH_SOCK:$SSH_AUTH_SOCK" -e SSH_AUTH_SOCK)
fi

# further options for "docker run", e.g. "--network name" for an update host that is a container
read -r -a more <<<"${TUFPUB_DOCKER_ARGS:-}"

tty=()
[ -t 0 ] && [ -t 1 ] && tty=(-it)

# The environment is handed on by name only ("-e NAME"), so no value appears in a command line.
exec docker run --rm "${tty[@]}" \
	--user "$(id -u):$(id -g)" \
	-e HOME=/tmp/home -e XDG_CONFIG_HOME=/tmp/home/.config \
	-v "$config:/tmp/home/.config/tufpub" \
	"${mounts[@]}" "${ssh[@]}" "${more[@]}" -w "$PWD" \
	-e FORGEJO_TOKEN -e TUFPUB_KEYS -e TUFPUB_KEEPASS_DB -e TUFPUB_KEEPASS_ENTRY \
	-e TUFPUB_KEEPASS_TOKEN_ENTRY -e TUFPUB_KEEPASS_DEPLOY_ENTRY -e TUFPUB_KEEPASS_OPTIONS -e TUFPUB_THEME \
	-e DEPLOY_TARGET -e DEPLOY_METHOD -e DEPLOY_SSH -e FORGEJO_HOST \
	"$IMAGE" "$@"

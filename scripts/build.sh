#!/usr/bin/env bash
# Builds the tufpub binary into bin/tufpub-<os>-<arch>.
# Uses a local Go if there is one, else the golang image (no Go needed on the host).
# Usage: scripts/build.sh [--all]   --all: linux and darwin, amd64 and arm64
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GO_IMAGE="${TUFPUB_GO_IMAGE:-golang:1.27}"
VERSION="$(git -C "$ROOT" describe --tags --always --dirty 2>/dev/null || echo dev)"

host_os="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$(uname -m)" in
	x86_64|amd64) host_arch=amd64 ;;
	arm64|aarch64) host_arch=arm64 ;;
	*) echo "build.sh: unsupported CPU $(uname -m)" >&2; exit 1 ;;
esac

targets="$host_os/$host_arch"
if [ "${1:-}" = "--all" ]; then
	targets="linux/amd64 linux/arm64 darwin/amd64 darwin/arm64"
elif [ $# -gt 0 ]; then
	echo "Usage: scripts/build.sh [--all]" >&2
	exit 2
fi

mkdir -p "$ROOT/bin"

for target in $targets; do
	goos="${target%/*}" goarch="${target#*/}"
	out="bin/tufpub-$goos-$goarch"
	echo "==> $out ($VERSION)"
	build=(go build -trimpath -ldflags "-s -w -X main.Version=$VERSION" -o "$out" ./cmd/tufpub)

	if command -v go >/dev/null 2>&1; then
		(cd "$ROOT" && CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" "${build[@]}")
	else
		# Module and build cache in named volumes, so rebuilds do not download again;
		# built as root, then handed to the host user
		docker run --rm -v "$ROOT":/src -w /src \
			-v tufpub-gomod:/go/pkg/mod -v tufpub-gocache-build:/root/.cache/go-build \
			-e CGO_ENABLED=0 -e GOOS="$goos" -e GOARCH="$goarch" \
			-e OWNER="$(id -u):$(id -g)" -e OUT="$out" \
			"$GO_IMAGE" sh -c '"$@" && chown "$OWNER" "$OUT"' build "${build[@]}"
	fi
done

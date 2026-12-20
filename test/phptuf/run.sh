#!/usr/bin/env bash
# End-to-end test: build tufpub, create a repository through the command line
# (releases, timestamp refresh, root rotation with two signers, pruning) and
# verify it with php-tuf 1.0.3 as a client that only knows root version 1.
# Needs Docker. Usage: test/phptuf/run.sh
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
work=$(mktemp -d "$here/work.XXXXXX")
go_image=golang:1.27-alpine
php_image=php:8.3-cli-alpine

docker run --rm -v "$root:/src" -v tufpub-gomod:/go/pkg/mod -w /src -e CGO_ENABLED=0 "$go_image" \
    go build -o "/src/test/phptuf/$(basename "$work")/tufpub" ./cmd/tufpub

t() { docker run --rm -i -v "$work:/w" -w /w "$go_image" ./tufpub "$@"; }

mkdir -p "$work/keys" "$work/repo" "$work/targets/pkg_demo"
for role in root targets snapshot timestamp; do t keygen -plain "keys/$role" >/dev/null; done
t init -repo repo -root keys/root.pub -targets keys/targets.pub -snapshot keys/snapshot.pub \
    -timestamp keys/timestamp.pub -sign keys/root.key

release() { # release <version>
    printf 'PK demo %s\n' "$1" > "$work/targets/pkg_demo/pkg_demo-$1.zip"
    printf '<updates><update><element>pkg_demo</element><version>%s</version></update></updates>\n' "$1" \
        > "$work/targets/pkg_demo/updates.xml"
    # the targets key comes from standard input, as it would from a password manager
    t targets -repo repo -key - \
        -add "pkg_demo/pkg_demo-$1.zip=targets/pkg_demo/pkg_demo-$1.zip" \
        -add "pkg_demo/updates.xml=targets/pkg_demo/updates.xml" \
        -custom "pkg_demo/pkg_demo-$1.zip={\"type\":\"package\",\"element\":\"pkg_demo\",\"version\":\"$1\",\"joomla\":[\"5\",\"6\"]}" \
        ${2:-} \
        < "$work/keys/targets.key"
    t snapshot -repo repo -key keys/snapshot.key
    t timestamp -repo repo -key "keys/$ts.key"
}
ts=timestamp
release 1.0.0
release 1.0.1
t timestamp -repo repo -key keys/timestamp.key   # daily refresh

# Root rotation: new root key and new timestamp key. The new root needs the
# signature of the old and of the new root key; they arrive in two steps.
t keygen -plain keys/root2 >/dev/null
t keygen -plain keys/timestamp2 >/dev/null
t root -repo repo -root keys/root2.pub -timestamp keys/timestamp2.pub -sign keys/root2.key
if t status -repo repo >/dev/null; then echo "status must fail while root is incomplete"; exit 1; fi
t root-sign -repo repo -key - < "$work/keys/root.key"
ts=timestamp2
if t timestamp -repo repo -key keys/timestamp.key 2>/dev/null; then echo "old timestamp key must be refused"; exit 1; fi

release 1.1.0 "-retention archive"
t targets -repo repo -key keys/targets.key -retention prune   # switch the mode without a release
t snapshot -repo repo -key keys/snapshot.key
t timestamp -repo repo -key keys/timestamp2.key
t list -repo repo
t status -repo repo -warn-days 3

if [ ! -d "$here/vendor" ]; then
    docker run --rm -v "$here:/app" -w /app composer:2 composer install --no-interaction --ignore-platform-reqs --quiet
fi
docker run --rm -v "$here:/t:ro" -v "$work:/w:ro" "$php_image" \
    php /t/verify.php /w/repo /w/targets pkg_demo/pkg_demo-1.1.0.zip pkg_demo/updates.xml
echo "work directory: $work"

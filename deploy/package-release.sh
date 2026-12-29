#!/bin/sh
set -eu

if [ "$#" -ne 2 ]; then
    echo "usage: sh deploy/package-release.sh VERSION OUTPUT_DIRECTORY" >&2
    exit 2
fi

version=$1
case "$version" in
    ""|*[!a-zA-Z0-9._-]*|[-.]*)
        echo "invalid release version: $version" >&2
        exit 2
        ;;
esac

mkdir -p "$2"
output=$(CDPATH= cd -- "$2" && pwd)
CDPATH= cd -- "$(dirname "$0")/.."

expected=$(awk '$1 == "go" { sub(/\r$/, "", $2); print "go" $2; exit }' go.mod)
actual=$(go env GOVERSION)
if [ "$actual" != "$expected" ]; then
    printf 'release build requires %s (found %s)\n' "$expected" "$actual" >&2
    exit 1
fi

stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
trap 'exit 1' HUP INT TERM
cp LICENSE "$stage/"
chmod 644 "$stage/LICENSE"

for arch in amd64 arm64; do
    name="parallax-runtime-$version-linux-$arch.tar.gz"
    CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -mod=readonly \
        -trimpath -buildvcs=false \
        -ldflags="-s -w -X github.com/Voyrox/Parallax/src/cli.version=$version" \
        -o "$stage/parallax-runtime" .
    chmod 755 "$stage/parallax-runtime"
    tar --format=ustar --mtime=@0 --owner=0 --group=0 --numeric-owner \
        -cf "$stage/runtime.tar" -C "$stage" parallax-runtime LICENSE
    gzip -n -c "$stage/runtime.tar" > "$stage/$name"
    mv "$stage/$name" "$output/$name"
done

cd "$output"
sha256sum "parallax-runtime-$version-linux-amd64.tar.gz" \
    "parallax-runtime-$version-linux-arm64.tar.gz" > SHA256SUMS

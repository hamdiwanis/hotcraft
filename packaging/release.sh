#!/bin/bash
set -euo pipefail

# Add linux/arm64 here once hcc supports it, and to homebrew/hotcraft.rb.
platforms="linux/amd64 darwin/arm64"

version=${1:-}
out=${2:-dist}
if ! [[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
	echo "usage: $0 VERSION [FOLDER], with a version such as 0.1.0" >&2
	exit 2
fi

mkdir -p "$out"
out=$(cd "$out" && pwd)
if [ -n "$(ls -A "$out")" ]; then
	echo "$out is not empty; delete it or name another folder" >&2
	exit 1
fi
cd "$(dirname "$0")/.."

root=(--owner=0 --group=0)
if [[ $(tar --version) == bsdtar* ]]; then root=(--uid 0 --gid 0 --no-mac-metadata --no-xattrs); fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cp LICENSE README.md "$work"
cp packaging/homebrew/hotcraft.rb "$out"
sed -i.bak "s/VERSION/$version/" "$out/hotcraft.rb"
for platform in $platforms; do
	name=${platform/\//-}
	CGO_ENABLED=0 GOOS=${platform%/*} GOARCH=${platform#*/} \
		go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$work/hcc" ./cmd/hcc
	tar -czf "$out/hcc-$name.tar.gz" "${root[@]}" -C "$work" hcc LICENSE README.md
	sum=$(shasum -a 256 "$out/hcc-$name.tar.gz" | cut -d ' ' -f 1)
	sed -i.bak "s/SHA256-$name/$sum/" "$out/hotcraft.rb"
done
rm "$out/hotcraft.rb.bak"
if grep -n 'VERSION\|SHA256-' "$out/hotcraft.rb"; then
	echo "the formula names a platform that wasn't built" >&2
	exit 1
fi
(cd "$out" && shasum -a 256 -- *.tar.gz > SHA256SUMS && cat SHA256SUMS)

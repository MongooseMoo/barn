#!/usr/bin/env bash
# Build Barn's release archives into dist/.
#
#   scripts/release-dist.sh v1.0.0
#
# Each archive holds barn, moo, moo_client and barn_logs for one platform,
# with LICENSE, README.md and THIRD_PARTY_LICENSES.txt: the license text of
# the Go toolchain and of every module those commands link, plus the vendored
# argon2 code and the embedded wasm-tools component. A linked module with no
# license file stops the build, so no archive ships without its notices.
set -euo pipefail

version="${1:?usage: scripts/release-dist.sh vMAJOR.MINOR.PATCH}"
case "$version" in
v[0-9]*.[0-9]*.[0-9]*) ;;
*) echo "release-dist: version must look like v1.2.3, got $version" >&2; exit 2 ;;
esac

root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root"
commands=(./cmd/barn ./cmd/moo ./cmd/moo_client ./cmd/barn_logs)
platforms=(linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64)
ldflags="-s -w -X github.com/MongooseMoo/barn/internal/buildinfo.Release=$version"

rm -rf dist
mkdir -p dist/stage

notices=dist/stage/THIRD_PARTY_LICENSES.txt
{
	echo "Barn $version links the following third-party code. Each license follows its name."
	echo
	echo "==== Go toolchain and standard library"
	cat "$(go env GOROOT)/LICENSE"
	echo
	echo "==== golang.org/x/crypto/argon2 (vendored in internal/argon2)"
	cat internal/argon2/LICENSE
	echo
	echo "==== wasm-tools (embedded in internal/wasmbuiltins)"
	cat internal/wasmbuiltins/wasm-tools.LICENSE
} >"$notices"

# Every module any command links on any platform, outside this repository.
for platform in "${platforms[@]}"; do
	GOOS="${platform%/*}" GOARCH="${platform#*/}" CGO_ENABLED=0 go list -deps \
		-f '{{with .Module}}{{if not .Main}}{{with .Replace}}{{.Path}}@{{.Version}} {{.Dir}}{{else}}{{.Path}}@{{.Version}} {{.Dir}}{{end}}{{end}}{{end}}' \
		"${commands[@]}"
done | sort -u >dist/stage/modules.txt

while read -r module dir; do
	[ -n "$module" ] || continue
	licenses=$(find "$dir" -maxdepth 1 -type f \( -iname 'LICENSE*' -o -iname 'LICENCE*' -o -iname 'COPYING*' -o -iname 'NOTICE*' \) | sort)
	if [ -z "$licenses" ]; then
		echo "release-dist: no license file in $module ($dir)" >&2
		exit 1
	fi
	{
		echo
		echo "==== $module"
		for license in $licenses; do cat "$license"; echo; done
	} >>"$notices"
done <dist/stage/modules.txt

for platform in "${platforms[@]}"; do
	goos="${platform%/*}"
	goarch="${platform#*/}"
	name="barn-$version-$goos-$goarch"
	out="dist/stage/$name"
	mkdir -p "$out"
	for command in "${commands[@]}"; do
		GOOS="$goos" GOARCH="$goarch" CGO_ENABLED=0 go build -trimpath -ldflags "$ldflags" -o "$out/" "$command"
	done
	cp LICENSE README.md "$notices" "$out/"
	mkdir -p "$out/profiles/barn"
	cp profiles/barn/profiles.json profiles/barn/*.conf "$out/profiles/barn/"
	if [ "$goos" = windows ]; then
		(cd dist/stage && zip -qr "../$name.zip" "$name")
	else
		tar -C dist/stage -czf "dist/$name.tar.gz" "$name"
	fi
done

(cd dist && sha256sum barn-* >SHA256SUMS)
rm -rf dist/stage
ls -l dist

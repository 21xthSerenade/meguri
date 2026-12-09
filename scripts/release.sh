#!/bin/sh
# Manual release for Meguri (no CI needed).
#
# Usage, from the repo root, on the release branch (fix/v0.3.1-spec):
#   sh scripts/release.sh 0.3.1
#
# What it does:
#   1. Checks the requested version matches the source version
#      (cmd/meguri/main.go `version`, internal/app `Version`,
#      package.json) and that the working tree is clean.
#   2. Builds the 7 binaries (linux amd64/arm64, darwin amd64/arm64,
#      windows amd64/arm64, android arm64), CGO_ENABLED=0.
#   3. Packs them with the exact asset names the npm wrapper expects
#      (see .github/workflows/release.yml) into dist/, plus SHA256SUMS.txt.
#   4. Prints the exact `gh release create` command to publish them.
# It never pushes, tags, or publishes anything by itself.
set -eu

if [ $# -ne 1 ]; then
  echo "usage: sh scripts/release.sh <version, e.g. 0.3.1>" >&2
  exit 2
fi
VER="$1"

SRC="$(grep -E '^const version = ' cmd/meguri/main.go | sed -E 's/.*"([^"]+)".*/\1/')"
APP="$(grep -E '^const Version = ' internal/app/version.go | sed -E 's/.*"v?([^"]+)".*/\1/')"
NPM="$(grep -E '"version":' package.json | sed -E 's/.*"([^"]+)".*/\1/' | head -1)"
echo "requested=$VER main.go=$SRC app.Version=$APP package.json=$NPM"
test "$VER" = "$SRC" || { echo "version $VER does not match cmd/meguri/main.go $SRC" >&2; exit 1; }
test "$VER" = "$APP" || { echo "version $VER does not match internal/app Version $APP" >&2; exit 1; }
test "$VER" = "$NPM" || { echo "version $VER does not match package.json $NPM" >&2; exit 1; }

if [ -n "$(git status --porcelain)" ]; then
  echo "working tree is not clean; commit or stash first" >&2
  exit 1
fi

rm -rf dist
mkdir -p dist
build_one() {
  GOOS="$1"; GOARCH="$2"; ARCHIVE="$3"
  BIN="meguri"
  [ "$GOOS" = "windows" ] && BIN="meguri.exe"
  echo "building $GOOS/$GOARCH ..."
  CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" go build -trimpath -ldflags "-s -w" -o "dist/$BIN" ./cmd/meguri
  if [ "$ARCHIVE" = "zip" ]; then
    (cd dist && zip -j "meguri_${VER}_${GOOS}_${GOARCH}.zip" "$BIN" >/dev/null && rm "$BIN")
  else
    (cd dist && tar -czf "meguri_${VER}_${GOOS}_${GOARCH}.tar.gz" "$BIN" && rm "$BIN")
  fi
}
build_one linux amd64 tar.gz
build_one linux arm64 tar.gz
build_one darwin amd64 tar.gz
build_one darwin arm64 tar.gz
build_one windows amd64 zip
build_one windows arm64 zip
build_one android arm64 tar.gz

(cd dist && sha256sum meguri_* > SHA256SUMS.txt && cat SHA256SUMS.txt)
echo
echo "Assets ready in dist/. Publish with:"
echo "  git tag v$VER && git push origin v$VER   # triggers the Release workflow, or:"
echo "  gh release create v$VER dist/meguri_* dist/SHA256SUMS.txt --generate-notes"

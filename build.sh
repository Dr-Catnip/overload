#!/usr/bin/env bash
set -e
VERSION=${1:-v0.1.0}
rm -rf dist && mkdir dist
for target in windows/amd64 linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do
  os=${target%/*}; arch=${target#*/}
  name="overload-$VERSION-$os-$arch"
  [ "$os" = windows ] && name="$name.exe"
  echo "building $name"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags="-s -w" -o "dist/$name" ./cmd/overload
done
echo "done! files are in dist/"

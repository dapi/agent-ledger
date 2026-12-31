#!/bin/sh
# Run in a clean checkout. Publish only the artifacts in the new directory.
set -eu
version=${1:?usage: build-release.sh vX.Y.Z new-output-directory}
out=${2:?missing output directory}
printf '%s\n' "$version" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$' || exit 2
mkdir "$out"
for target in darwin-arm64 darwin-amd64 linux-amd64 linux-arm64; do
  CGO_ENABLED=0 GOOS=${target%-*} GOARCH=${target#*-} \
    go build -mod=readonly -trimpath -buildvcs=false \
    -ldflags="-s -w -X github.com/dapi/agent-ledger/internal/cli.Version=$version" \
    -o "$out/agent-ledger-$target" ./cmd/agent-ledger
done
(cd "$out" && shasum -a 256 agent-ledger-* > SHA256SUMS && shasum -a 256 -c SHA256SUMS)

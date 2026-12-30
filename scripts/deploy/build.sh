#!/bin/sh
# Build the deployment lever as a host binary without a host Go toolchain.
# Usage: scripts/deploy/build.sh
# GOOS/GOARCH default to the local Apple Silicon host; override for another
# platform. The tool is pure Go, so the build needs no cgo toolchain.
set -eu
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
mkdir -p "$ROOT/scratch"
docker run --rm -v "$ROOT":/app -v nofx-gocache:/go -w /app \
	-e GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" \
	-e GOOS="${GOOS:-darwin}" -e GOARCH="${GOARCH:-arm64}" \
	golang:1.25-alpine \
	sh -c 'CGO_ENABLED=0 go build -o /app/scratch/deploy ./scripts/deploy'
echo "built $ROOT/scratch/deploy"

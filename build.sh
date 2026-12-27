#!/bin/sh
# Builds both plugins into dist/ and writes index.json. Needs Go 1.26 or newer.
set -e
cd "$(dirname "$0")"
v=$(sed -n 's/.*"version": "\(.*\)".*/\1/p' manifest.json)
for arch in amd64 arm64; do
	for variant in "" javbus; do
		CGO_ENABLED=0 GOOS=linux GOARCH=$arch ${GO:-go} build -trimpath \
			-ldflags "-s -w -X main.version=$v -X main.variant=$variant" \
			-o "dist/silo-plugin-metadata-jav${variant:+-$variant}-linux-$arch" .
	done
done
${GO:-go} run ./catalog

#!/usr/bin/env sh
set -eu
indigo_lexicons=$(go list -m -f '{{.Dir}}' github.com/bluesky-social/indigo)/lexicons
mkdir .lexgen
trap 'rm -rf .lexgen; rm -f cbor_stub.go' EXIT
go run github.com/bluesky-social/indigo/cmd/lexgen --build-file lexgen.json \
	--external-lexicons "$indigo_lexicons/com/atproto/repo/strongRef.json" \
	--external-lexicons "$indigo_lexicons/com/atproto/label/defs.json" schemas

# Bootstrap union codecs while generating the map codecs they depend on.
go run ./cborgen/bootstrap.go
go run ./cborgen

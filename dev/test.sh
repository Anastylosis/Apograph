#!/bin/sh
# Run the integration tests against the rig, then doctor for each of the four
# source/destination pairs.
#   dev/test.sh [go test flags...]
set -eu
cd "$(dirname "$0")/.."
[ -f dev/credentials.env ] || { echo "no dev/credentials.env; run dev/reset.sh" >&2; exit 1; }
set -a
. dev/credentials.env
set +a
go test -tags integration -count=1 "$@" ./...
go build -o dev/_data/apograph ./cmd/apograph
for cfg in dev/apograph-*.yaml; do
	echo "== $cfg"
	dev/_data/apograph --config "$cfg" doctor </dev/null
done

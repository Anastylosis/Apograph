#!/bin/sh
# Record what the rig's destination servers answer, for the unit tests of the
# Stash and Cove backends (internal/server/*/testdata). Run it after
# bumping a server, with nothing else using the rig.
#   dev/record.sh [stash|cove]
set -eu
cd "$(dirname "$0")/.."
[ -f dev/credentials.env ] || { echo "no dev/credentials.env; run dev/reset.sh" >&2; exit 1; }
set -a
. dev/credentials.env
set +a
APOGRAPH_RECORD=$PWD/dev/_data/dst
export APOGRAPH_RECORD
dir=$APOGRAPH_RECORD/videos/recorded
trap 'rm -rf "$dir"' EXIT
for kind in ${1:-stash cove}; do
	rm -rf "$dir"
	mkdir -p "$dir/Recorded One"
	cp "dev/media/Videos/Studio One/scene one.mp4" "$dir/one.mp4"
	cp "dev/media/Videos/Studio One/Scene Two (2021).mp4" "$dir/two.mp4"
	cp "dev/media/Videos/loose/deep folder/mandel.mkv" "$dir/three.mkv"
	cp "dev/media/Videos/Rig Woman/set one.zip" "$dir/Recorded One/set.zip"
	# Cove leaves files changed a moment ago for a later scan.
	find "$dir" -type f -exec touch -d 2021-01-01 {} +
	mkdir -p "internal/server/$kind/testdata"
	go test -tags integration -count=1 -run 'TestRecord$' "./internal/server/$kind"
	go test -count=1 -run 'TestRecorded$' "./internal/server/$kind"
done

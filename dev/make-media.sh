#!/bin/sh
# Generate the source library's test clips into dev/media with the ffmpeg in
# the pinned Stash image. Deterministic: same bytes, same oshashes, every run.
# Names carry the characters that break careless quoting.
set -eu
cd "$(dirname "$0")"
IMAGE=$(sed -n 's/^ *image: *\(stashapp.*\)/\1/p' docker-compose.yml)
rm -rf media
mkdir -p "media/Videos/Studio One" "media/Videos/loose/deep folder" media/Videos/Brand
ff() {
	docker run --rm -u "$(id -u):$(id -g)" -v "$PWD/media/Videos:/out" -w /out \
		--entrypoint ffmpeg "$IMAGE" -hide_banner -loglevel error -y "$@"
}
BITEXACT="-fflags +bitexact -flags +bitexact -map_metadata -1"
ENCODE="$BITEXACT -c:v libx264 -preset ultrafast -pix_fmt yuv420p -g 10"

ff -f lavfi -i testsrc=size=320x240:rate=10:duration=3 $ENCODE "Studio One/scene one.mp4"
ff -f lavfi -i testsrc2=size=640x360:rate=10:duration=4 $ENCODE "Studio One/Scene Two (2021).mp4"
ff -f lavfi -i smptebars=size=320x240:rate=10:duration=2 $ENCODE "loose/it's a clip & more.mp4"
ff -f lavfi -i mandelbrot=size=320x240:rate=10 -t 3 $ENCODE "loose/deep folder/mandel.mkv"
# One scene at two resolutions, for the [720p] collision rule.
ff -f lavfi -i testsrc=size=1280x720:rate=10:duration=5 $ENCODE "Brand/same scene 720.mp4"
ff -f lavfi -i testsrc=size=640x360:rate=10:duration=5 $ENCODE "Brand/same scene 360.mp4"
printf '1\n00:00:00,000 --> 00:00:01,000\napograph rig caption\n' >"media/Videos/Studio One/scene one.en.srt"
find media -type f | sort

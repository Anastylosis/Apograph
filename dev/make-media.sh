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
# Lossless, so every clip is well over 64 KiB: Cove gives smaller files no
# oshash.
ENCODE="$BITEXACT -c:v libx264 -preset ultrafast -qp 0 -pix_fmt yuv420p -g 10"

NOISE="-vf noise=alls=20:allf=t:all_seed=7"
ff -f lavfi -i testsrc=size=320x240:rate=10:duration=3 $NOISE $ENCODE "Studio One/scene one.mp4"
ff -f lavfi -i testsrc2=size=640x360:rate=10:duration=4 $ENCODE "Studio One/Scene Two (2021).mp4"
ff -f lavfi -i smptebars=size=320x240:rate=10:duration=2 $NOISE $ENCODE "loose/it's a clip & more.mp4"
ff -f lavfi -i mandelbrot=size=320x240:rate=10 -t 3 $ENCODE "loose/deep folder/mandel.mkv"
# One scene at two resolutions, for the [720p] collision rule.
ff -f lavfi -i testsrc=size=1280x720:rate=10:duration=5 $ENCODE "Brand/same scene 720.mp4"
ff -f lavfi -i testsrc=size=640x360:rate=10:duration=5 $ENCODE "Brand/same scene 360.mp4"
printf '1\n00:00:00,000 --> 00:00:01,000\napograph rig caption\n' >"media/Videos/Studio One/scene one.en.srt"
# Photo sets: a zip of images, the same set again elsewhere, and a zip with
# none.
mkdir -p "media/Videos/Rig Woman/sets" "media/Videos/.photos-tmp"
ff -f lavfi -i testsrc=size=160x120:rate=1:duration=2 -frames:v 2 ".photos-tmp/%02d.jpg"
python3 -I - "$PWD/media" <<'PY'
import os, sys, zipfile
root = sys.argv[1]
def make(path, files):
    with zipfile.ZipFile(path, "w") as z:
        for name, data in files:
            z.writestr(zipfile.ZipInfo(name, (2020, 1, 1, 0, 0, 0)), data)
tmp = os.path.join(root, "Videos", ".photos-tmp")
imgs = [(n, open(os.path.join(tmp, n), "rb").read()) for n in sorted(os.listdir(tmp))]
make(os.path.join(root, "Videos", "Rig Woman", "set one.zip"), imgs)
make(os.path.join(root, "Videos", "Rig Woman", "sets", "set one.zip"), imgs)
make(os.path.join(root, "Videos", "Rig Woman", "notes.zip"), [("notes.txt", b"no images here\n")])
PY
rm -rf media/Videos/.photos-tmp
find media -name '*.mp4' -size -128k -o -name '*.mkv' -size -128k | grep . && {
	echo "make-media: clips under 128 KiB" >&2
	exit 1
}
find media -type f | sort

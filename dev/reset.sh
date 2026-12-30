#!/bin/sh
# Rebuild the rig from nothing: wipe dev/_data, lay out the source library
# from dev/media, start everything, set up both Stashes and both Coves, scan,
# and write dev/credentials.env plus one config per source/destination pair
# (dev/apograph-<src>-<dst>.yaml). Everything in dev/_data is lost.
set -eu
cd "$(dirname "$0")"
DEV=$PWD

[ -d media ] || ./make-media.sh >/dev/null

docker compose down --remove-orphans
mkdir -p _data
docker run --rm -v "$DEV/_data:/d" alpine sh -c 'rm -rf /d/* /d/.[!.]*'
mkdir -p _data/src _data/dst/videos _data/dst/incoming _data/src/.apograph-quarantine \
	_data/ssh-src _data/ssh-dst
cp -r media/Videos _data/src/Videos

# One key: this machine logs in to both hosts with it, and the source host
# uses it to reach the destination for copies.
mkdir -p ssh
[ -f ssh/id_ed25519 ] || ssh-keygen -q -t ed25519 -N '' -C apograph-rig -f ssh/id_ed25519
cp ssh/id_ed25519.pub ssh/authorized_keys

APOGRAPH_UID=$(id -u) APOGRAPH_GID=$(id -g) docker compose up -d --build

wait_for() { # label command...
	label=$1
	shift
	i=0
	until "$@" >/dev/null 2>&1; do
		i=$((i + 1))
		[ "$i" -lt 90 ] || { echo "reset: $label did not come up" >&2; exit 1; }
		sleep 2
	done
}

# --- Stash --------------------------------------------------------------

stash_setup() { # name port library
	url=http://localhost:$2
	lib=$3
	jar=$(mktemp)
	gql() {
		body=$(jq -nc --arg q "$1" --argjson v "${2:-{\}}" '{query: $q, variables: $v}')
		resp=$(curl -sS -m 120 -b "$jar" -H 'Content-Type: application/json' ${key:+-H "ApiKey: $key"} --data-binary "$body" "$url/graphql")
		if printf '%s' "$resp" | jq -e '.errors' >/dev/null 2>&1; then
			echo "reset: $name: GraphQL error: $resp" >&2
			exit 1
		fi
		printf '%s' "$resp"
	}
	wait_job() {
		i=0
		while :; do
			s=$(gql 'query($id: ID!) { findJob(input: {id: $id}) { status } }' "{\"id\":\"$1\"}" | jq -r '.data.findJob.status // "GONE"')
			case $s in FINISHED | GONE) return 0 ;; FAILED | CANCELLED) echo "reset: $name: $2 $s" >&2; exit 1 ;; esac
			i=$((i + 1))
			[ "$i" -lt 180 ] || { echo "reset: $name: $2 still $s" >&2; exit 1; }
			sleep 1
		done
	}
	name=$1
	key=
	wait_for "$name" curl -sf -m 3 -H 'Content-Type: application/json' -d '{"query":"{ systemStatus { status } }"}' "$url/graphql"
	pw=$(openssl rand -base64 18 | tr -d '/+=')
	gql 'mutation($i: SetupInput!) { setup(input: $i) }' "$(jq -nc --arg pw "$pw" --arg lib "$lib" '{i: {
		configLocation: "/data/config.yml",
		stashes: [{path: $lib, excludeVideo: false, excludeImage: false}],
		databaseFile: "/data/stash.sqlite", generatedLocation: "/data/generated",
		cacheLocation: "/data/cache", blobsLocation: "/data/blobs",
		storeBlobsInDatabase: false, initialUsername: "admin", initialPassword: $pw}}')" >/dev/null
	curl -sSf -c "$jar" -o /dev/null --data-urlencode username=admin --data-urlencode "password=$pw" "$url/login"
	i=0
	until [ "$(gql '{ systemStatus { status } }' | jq -r .data.systemStatus.status)" = OK ]; do
		i=$((i + 1))
		[ "$i" -lt 60 ] || { echo "reset: $name did not reach OK" >&2; exit 1; }
		sleep 1
	done
	key=$(gql 'mutation { generateAPIKey(input: {}) }' | jq -r .data.generateAPIKey)
	[ -n "$key" ] || { echo "reset: $name: no API key" >&2; exit 1; }
	job=$(gql 'mutation { metadataScan(input: {scanGenerateCovers: true, scanGeneratePhashes: true}) }' | jq -r .data.metadataScan)
	wait_job "$job" scan
	rm -f "$jar"
	upper=$(echo "$name" | tr a-z- A-Z_)
	printf '%s_URL=%s\n%s_API_KEY=%s\n%s_USER=admin\n%s_PASSWORD=%s\n' \
		"$upper" "$url" "$upper" "$key" "$upper" "$upper" "$pw" >>credentials.env
	echo "$name: $(gql '{ stats { scene_count } }' | jq -r .data.stats.scene_count) scenes"
}

# --- Cove ---------------------------------------------------------------

cove_setup() { # name port library
	name=$1
	url=http://localhost:$2
	lib=$3
	json() { python3 -I -c "import json,sys; print(json.load(sys.stdin)$1)"; }
	wait_for "$name" curl -sf -o /dev/null "$url/health"
	pw=$(openssl rand -base64 18 | tr -d '/+=')
	curl -sf -X POST "$url/api/auth/bootstrap-owner" -H 'Content-Type: application/json' \
		-d "{\"username\":\"admin\",\"password\":\"$pw\"}" >/dev/null
	curl -sf "$url/api/system/config" |
		LIB=$lib python3 -I -c 'import json,os,sys; c=json.load(sys.stdin); c["covePaths"]=[{"path":os.environ["LIB"]}]; c["security"]["enabled"]=True; print(json.dumps(c))' |
		curl -sf -X PUT "$url/api/system/config" -H 'Content-Type: application/json' --data @- >/dev/null
	session=$(curl -sf -X POST "$url/api/auth/login" -H 'Content-Type: application/json' \
		-d "{\"username\":\"admin\",\"password\":\"$pw\"}" | json '["token"]')
	auth() { curl -sf -H "Authorization: Bearer $session" -H 'Content-Type: application/json' "$@"; }
	token=$(auth -X POST "$url/api/apitokens" -d '{"name":"apograph-rig"}' | json '["plaintextToken"]')
	job=$(auth -X POST "$url/api/metadata/scan" \
		-d "{\"paths\":[\"$lib\"],\"scanGenerateCovers\":true,\"scanGeneratePhashes\":true}" | json '["jobId"]')
	i=0
	while :; do
		status=$(auth "$url/api/jobs/$job" | json '["status"]')
		case $status in
		completed) break ;;
		failed | cancelled) echo "reset: $name: scan $status" >&2; exit 1 ;;
		esac
		i=$((i + 1))
		[ "$i" -lt 150 ] || { echo "reset: $name: scan still $status" >&2; exit 1; }
		sleep 2
	done
	upper=$(echo "$name" | tr a-z- A-Z_)
	printf '%s_URL=%s\n%s_API_KEY=%s\n%s_USER=admin\n%s_PASSWORD=%s\n' \
		"$upper" "$url" "$upper" "$token" "$upper" "$upper" "$pw" >>credentials.env
	echo "$name: $(auth -X POST "$url/api/videos/find" -d '{}' | json '["totalCount"]') videos"
}

umask 077
: >credentials.env
stash_setup stash-src 9101 /media/Videos
stash_setup stash-dst 9102 /media
# Stash writes its generated files as root; the SSH user copies previews
# into the destination's.
for name in stash-src stash-dst; do
	docker compose exec -T "$name" sh -c 'mkdir -p /data/generated/screenshots /data/generated/vtt && chmod -R a+rwX /data/generated'
done
cove_setup cove-src 5101 /media/Videos
cove_setup cove-dst 5102 /media

# --- SSH ----------------------------------------------------------------

: >ssh/known_hosts
for p in 2201 2202; do
	wait_for "sshd on $p" ssh-keyscan -p "$p" -t ed25519 127.0.0.1
	ssh-keyscan -p "$p" -t ed25519 127.0.0.1 2>/dev/null >>ssh/known_hosts
done
# The source host trusts the destination host for its own copies.
docker compose exec -T ssh-src sh -c \
	'ssh-keyscan -t ed25519 ssh-dst 2>/dev/null >/home/nas/.ssh/known_hosts && chown nas:nas /home/nas/.ssh/known_hosts'

cat >>credentials.env <<EOF
APOGRAPH_RIG_SSH_HOST=127.0.0.1
APOGRAPH_RIG_SSH_PORT=2202
APOGRAPH_RIG_SSH_USER=nas
APOGRAPH_RIG_SSH_KEY=$DEV/ssh/id_ed25519
APOGRAPH_RIG_SSH_KNOWN_HOSTS=$DEV/ssh/known_hosts
APOGRAPH_RIG_SSH_SCRATCH=/srv/curated/incoming
EOF

# --- Configs ------------------------------------------------------------

. ./credentials.env
server_yaml() { # kind side
	case $1-$2 in
	stash-src) printf '{kind: stash, url: "%s", api_key: "%s"}' "$STASH_SRC_URL" "$STASH_SRC_API_KEY" ;;
	stash-dst) printf '{kind: stash, url: "%s", api_key: "%s"}' "$STASH_DST_URL" "$STASH_DST_API_KEY" ;;
	cove-src) printf '{kind: cove, url: "%s", username: admin, password: "%s"}' "$COVE_SRC_URL" "$COVE_SRC_PASSWORD" ;;
	cove-dst) printf '{kind: cove, url: "%s", username: admin, password: "%s"}' "$COVE_DST_URL" "$COVE_DST_PASSWORD" ;;
	esac
}
# The clips differ with the CPU that encoded them, so the oshash is worked out:
# the size plus both 64 KiB ends as little-endian numbers.
TWIN=$(python3 -I -c '
import os, struct, sys
with open(sys.argv[1], "rb") as f:
    ends = f.read(65536)
    f.seek(-65536, os.SEEK_END)
    ends += f.read(65536)
    print("%016x" % ((f.tell() + sum(struct.unpack("<16384Q", ends))) % 2**64))
' "media/Videos/Brand/same scene 360.mp4")
for src in stash cove; do
	for dst in stash cove; do
		cat >"apograph-$src-$dst.yaml" <<EOF
# Written by dev/reset.sh.
mode: move
source:
  server: $(server_yaml "$src" src)
  ssh: {host: 127.0.0.1, port: 2201, user: nas, key: $DEV/ssh/id_ed25519, known_hosts: $DEV/ssh/known_hosts}
  paths: {/media: /srv/catchall}
$( [ "$src" = stash ] && echo "  generated: /srv/stash-generated" )
destination:
  server: $(server_yaml "$dst" dst)
  ssh: {host: 127.0.0.1, port: 2202, user: nas, key: $DEV/ssh/id_ed25519, known_hosts: $DEV/ssh/known_hosts, direct: "ssh-dst:22"}
  paths: {/media: /srv/curated}
$( [ "$dst" = stash ] && echo "  generated: /srv/stash-generated" )
  staging: /srv/curated/incoming
layout:
  dest_root: /srv/curated/videos
  brands: [Rig Network]
extras:
  flatten: true
  links: /srv/curated/performers
  photos: {from: [/srv/catchall/Videos], dir: /srv/curated/photos}
quarantine:
  dir: /srv/catchall/.apograph-quarantine
list: $DEV/list.yaml
journal: $DEV/_data/journal
reports: $DEV/_data/reports
# "same scene 360", which looks like its 720p twin: the runs bring both.
same_scene: {keep_both: [$TWIN]}
EOF
	done
done
echo "rig ready: credentials in dev/credentials.env, configs in dev/apograph-*.yaml"

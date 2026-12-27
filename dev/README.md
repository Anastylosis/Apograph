# The dev rig

Two libraries, each with the servers Apograph supports and an SSH host
standing in for the NAS that holds its files:

| Service | Port | Library | Seen as |
|---|---|---|---|
| `stash-src` | 9101 | source | `/media` |
| `cove-src` | 5101 | source | `/media` |
| `ssh-src` | 2201 | source | `/srv/catchall` |
| `stash-dst` | 9102 | destination | `/media` |
| `cove-dst` | 5102 | destination | `/media` |
| `ssh-dst` | 2202 | destination | `/srv/curated` |

The servers mount their library read-only, as Apograph changes files only
through SSH. They see it under a different path than the SSH hosts do, so
every check goes through the path mapping. The source servers scan only
`/media/Videos`, so the quarantine beside it (`/srv/catchall/.apograph-quarantine`
on the host) is never scanned.

The source host holds a key for the destination host, so copies can run the
way they do between real NASes: rsync started on the source and pushed to
the destination over SSH.

## Use

```sh
dev/reset.sh   # wipe dev/_data, build, start, set up, scan
dev/test.sh    # integration tests, then doctor for each of the four pairs
```

Requirements: docker with compose, curl, jq, openssl, python3,
ssh-keygen and ssh-keyscan.

`reset.sh` writes:
- `dev/credentials.env`: the URLs, keys and passwords of the four servers, and
  the SSH settings the integration tests read;
- `dev/apograph-<src>-<dst>.yaml`: a config for each of the four pairs
  (`stash-stash`, `stash-cove`, `cove-stash` and `cove-cove`);
- `dev/ssh/`: the rig's key and known_hosts.

All of these are ignored by git.

Test clips come from `make-media.sh`, which generates them with the ffmpeg in
the pinned Stash image. The output is deterministic, so the oshashes are the
same on every run.

## Recordings

The unit tests of the Stash and Cove backends replay what the rig's
destination servers once answered (`internal/server/*/testdata`), and cut the
connection at each request in turn. After bumping a server, or changing
`internal/server/servertest/scenario.go`, record them again:

```sh
dev/record.sh          # or: dev/record.sh stash
```

The recorded clips are deleted again, but Cove keeps listing them, which
`doctor` reports: run `dev/reset.sh` before the next `dev/test.sh`.

Keys, passwords and session tokens are left out of the recordings. Read the
diff before committing it all the same.

## Versions

Stash v0.32.1 and Cove 1.9.0 are the releases stash-go and cove-go are
tested against. Bump them in `docker-compose.yml` only together with the
libraries.

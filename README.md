# Apograph

Apograph moves the curated part of a catch-all media library to a curated
library. On the way it:

- renames files into a clean layout;
- carries their metadata across;
- quarantines the source copy, once the destination copy is verified.

Either library can be served by [Stash](https://stashapp.cc) or
[Cove](https://github.com/yourcove/cove).

**Status:** early development. So far there is the configuration and
`apograph doctor`; nothing moves files yet.

## Try it

```sh
go build ./cmd/apograph
./apograph config init     # writes ~/.config/apograph/config.yaml
$EDITOR ~/.config/apograph/config.yaml
./apograph doctor
```

For each side, `doctor` checks:
- the server is reachable and on the release Apograph is tested against;
- SSH to the host holding the files works, and rsync is installed there;
- one file the server knows exists at the mapped host path, with the same
  size and oshash;
- the folders Apograph writes to have free space.

## Development

`go test ./...` runs offline. The integration tests and the four
source/destination pairs run against the rig in [`dev/`](dev/README.md).

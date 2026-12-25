# Apograph

Apograph moves the curated part of a catch-all media library to a curated
library. On the way it:

- renames files into a clean layout;
- carries their metadata across;
- quarantines the source copy, once the destination copy is verified.

Either library can be served by [Stash](https://stashapp.cc) or
[Cove](https://github.com/yourcove/cove).

Files travel between the two hosts by rsync over SSH, directly from the
source host to the destination host, so neither library needs to be mounted
on the machine running Apograph.

## Install

**Homebrew** (macOS and Linux)

```sh
brew install anastylosis/tap/apograph
```

**Arch Linux** (AUR)

```sh
yay -S apograph
```

**Debian, Ubuntu, Fedora**: download the `.deb` or `.rpm` for your machine
from [Releases](https://github.com/Anastylosis/Apograph/releases), then

```sh
sudo dpkg -i apograph_*_amd64.deb      # Debian / Ubuntu
sudo rpm -i apograph-*.x86_64.rpm      # Fedora / RHEL
```

**Other systems**: download the archive for your platform from
[Releases](https://github.com/Anastylosis/Apograph/releases) (Linux, macOS
and Windows, amd64 and arm64) and extract the `apograph` binary.

**Docker**

```sh
docker run --rm -it \
  -v ~/.config/apograph-docker:/config \
  -v ~/.local/state/apograph-docker:/state \
  -v ~/.ssh:/root/.ssh:ro \
  ghcr.io/anastylosis/apograph:latest doctor
```

The image keeps its config and list in `/config/apograph/`, and the journal,
run lock and reports in `/state/apograph/`. Mount both: an interrupted run
can only be undone while its journal exists. The SSH key and `known_hosts`
the config names must be readable inside the container. Run `config init`
the same way to write the first config.

**With Go** (1.26 or newer)

```sh
go install github.com/Anastylosis/Apograph/cmd/apograph@latest
```

The binary is self-contained: no cgo, no runtime dependencies. The hosts
holding the libraries need `rsync` and `sha256sum`.

## Quick start

```sh
apograph config init       # writes the commented default config
$EDITOR ~/.config/apograph/config.yaml
apograph doctor
apograph plan --performer "Example Performer"
apograph run --performer "Example Performer"             # dry run
apograph run --performer "Example Performer" --commit
```

The config names both servers, the SSH hosts behind them, how each server's
paths map to host paths, and the naming rules. The naming rules are
templates, described in [docs/naming.md](docs/naming.md).

## Commands

- `apograph doctor` checks both sides before anything runs (below).
- `apograph plan` shows where each file of a selection would go.
- `apograph run` copies a selection over, places it, gives it metadata and
  writes a report ([docs/running.md](docs/running.md),
  [docs/metadata.md](docs/metadata.md)). In move mode, the default, each
  source file is then verified against its copy, sha256 included, and moved
  into quarantine ([docs/move.md](docs/move.md)).
- `apograph sync` does the same for every performer and studio on the list;
  `apograph list` shows and adds to it ([docs/list.md](docs/list.md)).
- `apograph quarantine` lists, restores and purges quarantined source files.
- `apograph undo` reverses a run that did not finish (below).
- `apograph replan` and `apograph unmatch` fix names and wrong matches on
  the destination.
- `apograph flatten` and `apograph links` run two of the extras on their
  own. The extras are subtitles, previews, generating, studio flattening,
  photo sets as galleries, and a per-performer links view
  ([docs/extras.md](docs/extras.md)).
- `apograph import-batches` turns promote.py's batches into list entries.

## Doctor

For each side, `doctor` checks:
- the server is reachable and on the release Apograph is tested against;
- SSH to the host holding the files works, and rsync is installed there;
- one file the server knows exists at the mapped host path, with the same
  size and oshash;
- the folders Apograph writes to have free space and can be written;
- folders that are hard-linked between share a filesystem;
- `sha256sum` works on each host;
- the source host can log in to the destination for copies;
- the quarantine folder lies outside the source server's libraries;
- no other machine's run is in progress;
- how far away the host is, and whether a scrub or resync is keeping its
  disks busy.

## If a run is interrupted

A run journals its operations on library files as it goes: placing,
renaming, the links and photo sets it makes, and moves into and out of
quarantine. Before each one it records
what it is about to do, and after it records that it is done. A run that
finishes deletes its journal. A run that is cut off, loses a host, or
leaves a file under two names keeps the journal, and no new run starts
until it has been reversed:

```sh
apograph undo            # shows what it would put back
apograph undo --commit   # puts it back, newest first, then deletes the journal
```

When an operation was cut off halfway, undo looks at the files to see how
far it got. Undo stops at the first step it cannot reverse, since older steps
may rest on it. Fix the cause, then undo again: it picks up where it stopped. A name that was already taken is never touched: such an
operation is refused before it is journaled.

Some things are not journaled and stay after an undo:
- **Copies in staging.** Placed files go back to staging, and the next run
  places them without copying again. Empty staging by hand to drop them.
- **The destination server's own records.** The next run checks the server's
  list against the disk, and brings back any file the server lists but the
  disk lacks. The server's clean task tidies its records.
- **Previews in the destination's generated folder**, and changes to the links
  view other than new links (see [docs/extras.md](docs/extras.md)).
- **Purged files**, which are gone for good.

Journals live in `$XDG_STATE_HOME/apograph/journal`, or the folder named by
`journal` in the config.

## Development

`go test ./...` runs offline. The integration tests and the four
source/destination pairs run against the rig in [`dev/`](dev/README.md).

## License

[GPL-3.0](LICENSE)

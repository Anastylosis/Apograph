# Apograph

Apograph moves the curated part of a catch-all media library to a curated
library. On the way it:

- renames files into a clean layout;
- carries their metadata across;
- quarantines the source copy, once the destination copy is verified.

Either library can be served by [Stash](https://stashapp.cc) or
[Cove](https://github.com/yourcove/cove).

**Status:** early development. So far there are:
- the configuration;
- `apograph doctor`;
- `apograph plan`, which shows where each file would go;
- `apograph run`, which copies a selection over, places it, gives it
  metadata and writes a report ([docs/running.md](docs/running.md),
  [docs/metadata.md](docs/metadata.md));
- `apograph sync`, which does the same for every performer and studio on
  the list, and `apograph list` ([docs/list.md](docs/list.md));
- `apograph import-batches`, which turns promote.py's batches into list
  entries;
- the extras after the metadata: subtitles, previews, generating,
  studio flattening, photo sets as galleries, and a per-performer links
  view, with `apograph flatten` and `apograph links`
  ([docs/extras.md](docs/extras.md));
- `apograph replan` and `apograph unmatch`, for fixing names and wrong
  matches on the destination;
- moving: each source file is verified against its copy on the destination,
  sha256 included, and then quarantined, with `apograph quarantine` to list,
  restore and purge ([docs/move.md](docs/move.md));
- `apograph undo`.

The naming rules are set in the config, as templates. They are described in
[docs/naming.md](docs/naming.md).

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
- the folders Apograph writes to have free space and can be written;
- folders that are hard-linked between share a filesystem;
- `sha256sum` works on each host;
- the source host can log in to the destination for copies;
- the quarantine folder lies outside the source server's libraries;
- no other machine's run is in progress.

## If a run is interrupted

A run journals its operations on library files as it goes: placing,
renaming, the links and photo sets it makes, and moves into and out of
quarantine. Before each one it records
what it is about to do, and after it records that it is done. A run that
finishes deletes its journal. A run that is cut off, loses a host, or
leaves a file under two names keeps the journal, and no new run starts
until it has been reversed:

```sh
./apograph undo            # shows what it would put back
./apograph undo --commit   # puts it back, newest first, then deletes the journal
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

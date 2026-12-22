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
- `apograph undo`.

Source files are never removed yet: verifying and quarantining come later.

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
- the folders Apograph writes to have free space.

## If a run is interrupted

Every run journals its file operations as it goes. Before each one it
records what it is about to do, and after it records that it is done. A run
that finishes deletes its journal. A run that doesn't finish leaves the
journal behind, and no new run starts until it has been reversed:

```sh
./apograph undo            # shows what it would put back
./apograph undo --commit   # puts it back, newest first, then deletes the journal
```

When an operation was cut off halfway, undo looks at the files to see how
far it got. Journals live in `$XDG_STATE_HOME/apograph/journal`, or the
folder named by `journal` in the config.

## Development

`go test ./...` runs offline. The integration tests and the four
source/destination pairs run against the rig in [`dev/`](dev/README.md).

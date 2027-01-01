# What stays the same

From 1.0.0 on, the things listed here change in a way that breaks a working
setup only in a new major version, and its release notes say so. A minor
version may add commands, flags, settings and fields. Before 1.0.0 anything
may still change between minor versions.

## Promised

- **Nothing is changed without `--commit`.** A command that changes a library
  stays a dry run until you add it, and only `quarantine purge` deletes library
  files.
- **Commands and flags:** the names and meaning of those in `apograph --help`,
  and the exit status: 0 when all went well, 1 when something did not.
- **Settings:** the names and accepted values in
  [Configuration](configuration.md). Defaults that decide which files are
  moved, replaced or named how. New settings that do any of this are off until
  you set them.
- **File names:** the same templates, metadata and settings give a file the
  same name, as [Naming](naming.md) describes. The files you have keep theirs
  unless you run `replan`.
- **The list:** the format of `list.yaml`.
- **`--json`:** the names and meaning of the fields. New ones may appear, and
  one that would be empty may be left out.
- **Undo and quarantine:** a newer version undoes a run an older one left
  unfinished, and restores and purges what an older one put in quarantine.
  Going back to an older version is not promised.
- **Container paths:** `/config` and `/state`.
- **AI apps:** the tools of `apograph mcp`, their arguments, error codes and
  the groups of `mcp.allow`, as [listed](mcp.md). New ones may appear.

## Not promised

- The wording of messages, reports and the output without `--json`.
- The order of a run's steps, and how long they take.
- What a media server or a stash-box finds and fills in.
- Which versions of Stash and Cove work. The [requirements](../README.md#requirements)
  name the tested ones; an old one may be dropped in a minor version.
- The files Apograph keeps for itself: the journal, the run marker, the notes
  beside quarantined files. Later versions read them, but don't build on them.
- The Go packages. Apograph is a program, not a library.

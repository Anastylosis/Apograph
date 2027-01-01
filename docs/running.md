# Running

`apograph run` brings the files of one or more performers and studios from
the source library to the destination library:

```sh
apograph run --performer "Example Performer" --studio "Example Studio"            # dry run
apograph run --performer "Example Performer" --studio "Example Studio" --commit
```

Both flags can be repeated, and `--entry 3` takes the third name on your list
([list.md](list.md)). A studio includes its sub-studios.

`apograph sync` does the same for everything on your list ([list.md](list.md)).
A committed run adds its performers and studios to the list, unless you pass
`--no-list`.

## The dry run

Without `--commit`, nothing changes. The dry run shows:
- each new file, its new name and its oshash;
- files on the destination that a better encode would replace, and pairs
  waiting for your decision ([duplicates.md](duplicates.md));
- in move mode, each original that would go to quarantine or stay, with the
  reason;
- how much there is to copy, how much verify will read on each host, and how
  much space staging has free;
- the studios that flattening would change, if it is on;
- a warning when a scrub or RAID resync is keeping a host's disks busy.

`sync` prints one line per list entry instead of each new file; `sync --json` has
them all.

## What a run does

1. **Select.** Apograph finds the scenes on the source server, plans their
   names ([naming.md](naming.md)), and leaves out files the destination
   already has. It compares files by oshash, a fingerprint of the content, so
   a different name doesn't matter. A file whose planned name is taken by
   another file is skipped and listed.
2. **Copy.** rsync runs on the source host and copies to
   `destination.staging`, in `copy.streams` parallel streams. An interrupted
   copy continues where it stopped.
3. **Place.** Each copy moves from staging to its planned name. An existing
   file is never overwritten.
4. **Scan.** The destination server scans the new files, and Apograph checks
   that it found every one.
5. **Metadata.** The destination server identifies the new scenes on its
   stash-boxes, and the source's metadata fills the gaps
   ([metadata.md](metadata.md)).
6. **Studios.** If `extras.flatten` is on, only your brands stay parent studios
   ([extras.md](extras.md#flatten)). This covers the whole destination server.
7. **Rename.** Files are renamed by the destination's final metadata. This
   covers all files of the performers and studios that got new ones, so an
   older file whose metadata has changed since can be renamed too. Each rename
   is listed.
8. **Extras**, as set in [`extras`](extras.md): copying previews, having the
   destination generate what is missing, photo sets and links.
9. **Verify.** Each new file is compared with its original, by default
   sha256 included. In move mode, so are the files the destination already
   had ([move.md](move.md)).
10. **Quarantine.** In move mode, the verified originals move into
    `quarantine.dir`.
11. **Report.** It lists what came over, what was replaced, renamed,
    quarantined or kept, and the matches to look at.

If one file fails, it is reported and the run goes on with the rest. Run the
same command again to pick up what is missing.

If a run is stopped with Ctrl-C, or loses a host, see
[An interrupted run](troubleshooting.md#an-interrupted-run).

## Options for one run

| Flag | Effect |
|---|---|
| `--commit` | carry the run out |
| `--copy`, `--move` | leave the originals, or quarantine them, whatever `mode` says |
| `--exclude-file FILE` | leave one source file alone |
| `--fallback NAME` | top folder for scenes with no studio (`run` only) |
| `--no-identify` | don't identify scenes on the destination |
| `--no-generate` | don't have the destination make previews |
| `--no-list` | don't add the names to the list (`run` only) |

## Leaving files out

```sh
apograph run --performer "Example Performer" --exclude-file "/share/videos/unwanted.mp4"
```

The file is neither copied nor quarantined. Give its oshash, or its path on
the source host or server. Repeat the flag for more files. If one matches
nothing you selected, the run stops, in case of a typo.

To leave a file out of every run, add its oshash to `exclude_files` in the
config.

## One run at a time

Committed runs wait for each other, so two never work on the same files. A
run started from another machine is refused while one is in progress. So is a
move off the same source to another destination, as long as both use the same
`quarantine.dir`.

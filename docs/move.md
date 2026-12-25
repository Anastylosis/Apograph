# Moving: verify, quarantine, purge

In move mode (`mode: move`, the default, or `--move`), `run` and `sync`
quarantine each source file once its copy on the destination has been
verified. In copy mode (`mode: copy`, or `--copy`), they verify the files
they placed and leave the source alone.

```sh
apograph sync                    # dry run: lists every file it would quarantine or keep
apograph sync --commit           # brings new files over, then verifies and quarantines
apograph sync --copy --commit    # brings new files over and verifies them; the source keeps them
```

## What gets verified

In move mode a committed run checks two kinds of source file:
- **the files it placed**;
- **the files the destination already had**: copied by an earlier copy-mode
  run, by promote.py, or a late duplicate that turned up on the source with
  an oshash the destination has.

Each check asks the destination server only where its copy is. The verdict
comes from the disks:

1. The destination server has a file with the same oshash.
2. That file is on the destination's disk at the same size. The source file
   is still the size it was when it was selected.
3. **Metadata:** if the source scene has metadata, the destination scene
   must have some too: a stash-box id, a title of its own, a studio or
   performers. Files in the unidentified folder are exempt, since Apograph
   gives them no source metadata on purpose.
4. **Checksum:** `sha256sum` runs on both hosts at once, each on its own
   copy, and the sums must match. This reads every byte twice, so it takes
   as long as reading the files from disk.

A file that fails any check stays on the source. It is listed with the
reason as `kept`, and in the report under "Kept on the source". The next
run checks it again. A file that can't be read, on either side, is kept the
same way. It stops nothing else.

A run cut off (Ctrl-C, or a lost host) while verifying keeps what it placed:
nothing has been quarantined yet, so there is nothing to undo, and the next
run verifies again.

The dry run makes checks 1 to 3 for the files the destination already has,
and lists each one as `quarantine` or `KEEP`. New files are counted: they
are checked once they have been copied.

## Quarantine

A verified file moves into `quarantine.dir`, into a folder for the day,
under its whole source path:

```
<quarantine.dir>/2026-12-20/share/Videos/Example Performer/scene.mp4
```

The move is a hard link and an unlink, so `quarantine.dir` must be on the
same filesystem as the source library. `doctor` checks this.

The rest of the move:
- **Subtitle files** beside the video go along, if the destination has
  byte-identical ones beside its copy. Others stay.
- **Folders** the move empties on the source are removed.
- **Undo:** the moves are journaled, so `apograph undo` puts them back
  after an interrupted run.

Apograph doesn't delete scenes from the source server. The run ends by
reminding you to run a clean on the source server, so it forgets the files.
Until then, runs leave out the files the source server lists but its disk no
longer has.

Keep `quarantine.dir` outside the source server's library folders, or
exclude it there. Otherwise the server scans the quarantine back in. Runs
never select files inside it, and `doctor` warns when a library covers it.

## A scene kept in another encode

`same_scene.keep_destination` in the config settles that the destination's
encode of a scene is kept and the source's is not needed
([running.md](running.md#the-same-scene-in-another-encode)). Move mode then
quarantines the source file. No checksum can compare two encodes, so your
decision stands in for it. Two things are still checked first:
- both files are still the same scene, by stash-box id, duration and phash;
- the destination file the config names is on disk, and its oshash, computed
  again there, is still the same.

Purge makes the second check again before deleting the file. It finds the
kept file through the config, so leave the entry there until the file has
been purged. Without the entry, purge keeps the file.

## Seeing and undoing it

```sh
apograph quarantine                                      # each day: files, size, and whether purge deletes it
apograph quarantine restore 2026-12-20                   # dry run
apograph quarantine restore 2026-12-20 --commit          # moves the day's files back
apograph quarantine restore 2026-12-20 "/share/Videos/Example Performer" --commit
```

`restore` moves files back to where they were. It skips any whose name has
been taken since, and has the source server scan the folders it restored
into. A path, given as the path on the source host, restores just that file,
with its subtitles, or that folder.

A restored file is still on the destination, so the next move run verifies
it and quarantines it again. To keep it on the source, run that performer or
studio with `--copy`, or take it off the list.

## Purge

```sh
apograph quarantine purge            # dry run: lists what it would delete and keep
apograph quarantine purge --commit
```

Purge deletes the day folders older than `quarantine.days` (14 by default).
Before deleting a file, it checks it again:
- the destination still has a file with its oshash;
- that file is on the destination's disk at the same size.

A file whose scene is [kept in another encode](#a-scene-kept-in-another-encode)
is checked against that encode instead.

A file whose copy has gone from the destination since it was quarantined is
kept, and so is one that can't be checked: an empty file, say. Subtitle files
go with their video. Deleting can't be undone. Purge doesn't start while an
interrupted run waits for an undo, or while another machine's run holds the
marker in staging.

## The first move

The first committed move run also covers every file an earlier copy (or
promote.py) already put on the destination. Run the dry run first and read
it. It lists each of those files, and the summary line gives their total
size.

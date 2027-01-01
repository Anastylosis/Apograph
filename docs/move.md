# Moving and quarantine

In move mode, the default, a file leaves the source library only after its
copy has been verified, and even then it goes to a quarantine folder first.
In copy mode (`mode: copy`, or `--copy` for one run) new copies are verified
and the source library stays as it is.

## What gets verified

Move mode checks the files a run brought over, and the files the destination
already had. So files you copied earlier, in copy mode or by other means, are
moved off the source as well.

A file passes when:
1. the destination server knows a file with the same oshash;
2. that file is on the destination's disk, with the same size;
3. the destination scene has metadata, if the source scene has any;
4. the sha256 of both files, each computed on its own host, is the same.

A file that fails stays on the source, and is listed with the reason. The next
run checks it again.

The dry run makes the first three checks on files already on the destination,
and lists each as `quarantine` or `KEEP`.

**The first move.** If much of the source library is already on the
destination, the first run in move mode reads all of those files on both
hosts. The dry run says how much that is.

### Quick checks

`verify.checksum: copied` skips the sha256 for files the destination already
had. Check 4 becomes: the oshash, computed again from each disk, is the one
the servers gave. That reads 128 KiB of each file instead of all of it, so a
large library goes through in minutes instead of days.

What it cannot see is a difference in the middle of a file of the same size:
a copy damaged or changed past its first and last 64 KiB. Choose `copied`
when the destination's files came from the source by a tool you trust, and
reading everything twice would take too long.

`verify.checksum: none` checks the files a run copies that way, too. What is
left for them is rsync's own check of what it transfers; damage on the
destination's disk afterwards would go unseen. A file that replaces another
one on the destination still gets its sha256 before the old one makes way.

## The quarantines

| | Folder | Holds |
|---|---|---|
| Source | `quarantine.dir` | originals whose copy was verified, and files the destination has in a better encode |
| Destination | `quarantine.destination_dir` | files a better encode replaced ([duplicates.md](duplicates.md)) |

Each has one folder per day, and files keep their whole path below it:

```
<quarantine.dir>/2026-01-31/share/videos/Example Performer/scene.mp4
```

If the same path is set aside twice in one day, the second file goes to
`2026-01-31_2`, and so on.

Subtitles go along with their video. One the destination lacks is copied over
first, if `extras.subtitles` is on and the destination takes subtitles. A
subtitle stays on the source when the destination has a different file by its
name, or keeps another encode of the video. The dry run and the report name
each one that stays.

Folders left empty on the source are removed. A file that lost to another
encode has a small `.apograph-kept.json` beside it, which tells purge which
file to look for.

After a run that quarantined files, run a clean on the source server, so it
forgets them. Apograph doesn't delete scenes from the source server. The clean
drops those scenes with their metadata, so a file restored after it comes back
as a new, empty scene. If you may want files back, clean later.

Keep both folders outside the folders their server scans. Otherwise the server
takes the files back in. `doctor` warns about this.

**Several filesystems.** Files are moved with hard links, so one
`quarantine.dir` serves source libraries on one filesystem only.

## Looking and restoring

```sh
apograph quarantine                                                    # days, files and sizes
apograph quarantine restore 2026-01-31                                 # dry run
apograph quarantine restore 2026-01-31 --commit                        # the whole day
apograph quarantine restore 2026-01-31 "/share/videos/scene.mp4" --commit
apograph quarantine restore 2026-01-31 --destination --commit          # replaced files
```

Files go back to where they were, and the server scans them. The optional path
is the one the file had on its host; it can also be a folder. A file whose
name has been taken since is skipped.

Runs leave a file restored to the source alone from then on: it is neither
copied nor quarantined. Apograph notes it in `restored/` below
`quarantine.dir`, so this holds for every machine that runs it.

```sh
apograph quarantine release                                   # the files left alone
apograph quarantine release "/share/videos/scene.mp4"         # let runs take it again
```

## Purge

```sh
apograph quarantine purge            # dry run
apograph quarantine purge --commit
```

Purge deletes files that have been in either quarantine for `quarantine.days`
(14 by default). **This can't be undone.** It never runs by itself.

Before deleting a file, purge checks that its copy, or the encode kept instead
of it, is still on the destination. For a replaced file, the new one must also
be on the scene the old one had.

The destination's copy may have been replaced since by a better encode. The
record beside the replaced file in `quarantine.destination_dir` says which one,
so purge follows it (several replacements on, if need be) and checks that file
instead. The dry run lists such a file as `superseded by` the one now on the
destination. Purge reads these records before it deletes anything, so they
still lead the way when the destination's quarantine goes in the same purge.

A subtitle from the source goes only while the destination has the same one
beside its copy of the video.

If nothing on the destination stands in for a file, it stays in quarantine. So
does one that can't be checked, and one whose only copy on the destination is
held by another tool ([`ignore`](configuration.md#ignore)). Delete those by hand once you are sure.

Purge reads the files' oshashes and looks at the destination's folders several
at a time, and deletes in groups, one command on the host per group.

Purge doesn't start while a run is in progress or waiting to be undone.

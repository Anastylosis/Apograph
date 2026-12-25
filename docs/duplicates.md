# Duplicate scenes

The two libraries can hold one scene in different encodes: 1080p on one side
and 720p on the other, say. Apograph recognises that, and by default keeps the
better file. For a better source file to replace the destination's, set
`quarantine.destination_dir`; until then such pairs are only listed.

## When two files count as one scene

All of these must hold:
- they share a stash-box id;
- their durations are within `layout.duration_tolerance` (5 seconds);
- their perceptual hashes (phashes) are nearly the same: at most 8 of 64 bits
  differ.

A duration or phash that is missing on either side doesn't rule a pair out,
but Apograph then won't decide about it by itself.

Two encodes that are both only on the source aren't compared: both come over.

## Which file is better

1. The higher resolution.
2. At the same resolution and codec, the higher bitrate, if it is more than
   5% higher.

Files of one resolution but different codecs can't be ranked by bitrate, so
Apograph leaves that choice to you.

## What happens

`same_scene.mode` sets it:

| Mode | The source's is better | The destination's is better | Can't tell |
|---|---|---|---|
| `keep_best` (default) | it replaces the destination's | it isn't copied, and move mode quarantines it | listed, both left alone |
| `ask` | listed, both left alone | listed, both left alone | listed, both left alone |
| `keep_both` | comes over as well | comes over as well | comes over as well |

Nothing is replaced until `quarantine.destination_dir` is set, since that is
where the old file goes. Until then such pairs are listed too.

The dry run shows every pair that would change:

```
REPLACE /mnt/tank/media/videos/Example Studio/2024/2024-03-01 - Example.mp4
        720p, h264, 2.9 Mbit/s, 640.0 MiB
   with /share/videos/example.mp4
        1080p, h264, 8.4 Mbit/s, 1.8 GiB
        the source's looks better: higher resolution; durations 1840.1 s and 1840.0 s; phash distance 2
```

## How a file is replaced

1. The new file is copied to staging, and its sha256 is compared with the
   original's. If they differ, the old file stays.
2. The old file moves to `quarantine.destination_dir`.
3. The new file is placed and joins the **existing scene**, which keeps its
   title, performers, tags and everything else you curated.
4. Subtitles beside the old file move to the new one.
5. The new file gets the scene's proper name. It carries a ` (2)` for part of
   the run, until the server has let go of the old file.

If the run is interrupted, `apograph undo` puts the old file back. If the
server can't put the new file on the old one's scene, the run itself puts the
old file back and reports it, and the next run tries again.

If the new file keeps its ` (2)` after a run, the server still lists the old
file. Run a clean on the destination server, then `apograph replan --commit`.

If several source files are better than the one on the destination, the best
one replaces it. The next run compares the others with that one.

## Deciding yourself

For each pair it leaves alone, the run prints both files and the config lines
that settle it:

```yaml
same_scene:
  keep_source: ["0123456789abcdef"]                            # replace the destination's
  keep_destination: {"fedcba9876543210": "0f1e2d3c4b5a6978"}   # do without the source's
  keep_both: ["00112233445566ff"]                              # bring it over as well
```

The numbers are oshashes. These lists apply whatever the mode. With
`keep_both`, the new file gets a ` (2)` if its name is taken.

## Changing your mind

Files that lost stay in quarantine until you purge it, which is possible after
`quarantine.days`:

```sh
apograph quarantine restore 2026-01-31 --commit                  # originals, on the source
apograph quarantine restore 2026-01-31 --destination --commit    # replaced files, on the destination
```

A replaced file can go back only if its name is free, so first move or delete
the file that took its place, and don't run a clean on the destination server
in between: the restored file rejoins its old scene, metadata included, and
the clean could delete that scene. To keep the next run from making the same
choice, add the source file to `keep_both`, `keep_destination` or
`exclude_files`.

Before `quarantine purge` deletes a file that lost, it checks that the file
kept instead is still on the destination and unchanged.

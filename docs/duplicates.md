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

Many scenes are on no stash-box. When either file has no stash-box id, the two
count as one scene if their durations are at most 1 second apart and their
phashes at most 2 bits. Looks can deceive, so Apograph replaces or quarantines
nothing on that alone, `keep_best` included: it lists the pair, and leaves the
source's file where it is until you [decide](#deciding-yourself). With the
mode `keep_both` it comes over as well.

Files that are both only on the source are compared by the same rules. The best
one comes over, and the others are then judged against it as if it were on the
destination already ([below](#several-new-files)).

## Which file is better

1. The higher resolution.
2. At the same resolution and codec, the higher bitrate, if it is more than
   5% higher.

Files of one resolution but different codecs can't be ranked by bitrate, so
Apograph leaves that choice to you.

Some pairs are in practice one file in two containers: the same resolution,
codec and duration, a bitrate within 1% and phashes at most 2 bits apart.
Neither is better, so `keep_best` keeps the destination's, which is already
named and curated.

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

The source may also hold a copy of the very file that was replaced. In move
mode it goes to quarantine in the same run, once the new file has been
checked. A later run treats it as any other encode of the scene: it's compared
with the new file, and under `keep_best` quarantined. Until a clean on the
destination server, that server still lists the old file; the run says so, and
that it compares the source's copy with the encode that is there.

If several source files are better than the one on the destination, the best
one replaces it. The next run compares the others with that one.

## Several new files

When the source has a scene in several encodes and the destination has none of
them, one comes over: a file under `keep_source` if there is one, else the best.
What happens to the others depends on the mode:
- `keep_best`: a worse one isn't copied, and move mode quarantines it once the
  better one is in place and checked. One that can't be judged is listed.
- `ask`: the others are listed and left on the source.
- `keep_both`: all come over.

If the file to keep can't come over, because its name is taken say, the others
stay where they are.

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

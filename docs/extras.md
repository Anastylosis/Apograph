# Extras

A run can do more than copy, name and check files. Each extra is set in the
config's `extras` section.

| Extra | Default | Stash | Cove |
|---|---|---|---|
| [Subtitles](#subtitles) | on | yes | yes, `.srt` and `.vtt` shown |
| [Flatten](#flatten) | off | yes | yes |
| [Previews](#previews) | on | Stash to Stash | no |
| [Generate](#generate) | on | yes | yes |
| [Photo sets](#photo-sets) | off | yes | yes |
| [Links](#links) | off | yes | yes, slowly |

## Subtitles

`extras.subtitles`. A subtitle file named after a video comes over with
it, renamed to match:
- `scene.srt` and `scene.en.vtt` belong to `scene.mp4`;
- recognised types are `.srt`, `.vtt`, `.ass` and `.ssa`;
- a language code (`en`, `pt-BR`) may come before the type.

Subtitles are copied, placed, moved by the replan and undone exactly like
their video. If the subtitle's name is taken on the destination, it is
dropped from staging and the video is placed anyway.

After a rename the destination scans the folders with subtitles a second time:
Stash can miss a subtitle in the first scan.

In move mode, a video the destination already had is given the subtitles only
the source has before the source's copy goes to the quarantine
([move.md](move.md#the-quarantines)).

On a Cove destination:
- all four types are copied, but Cove shows only `.srt` and `.vtt` with the
  video;
- Apograph has Cove scan the videos rather than their folders, since scanning
  a folder also makes a text of every subtitle in it. Your own library scans
  do that, and so does the scan after `apograph undo`. To prevent it, exclude
  texts for that library folder in Cove's settings.

## Flatten

**This changes every studio on the destination server, not only those a run
brings, and `apograph undo` doesn't reverse it.** With no `layout.brands` set,
every studio loses its parent. List your brands and look at what
`apograph flatten` would change before you turn it on.

`extras.flatten`. On the destination, only brands (`layout.brands`) stay
parent studios. This matches the folders, where only brands nest:
- a studio whose parent is not a brand is unlinked from it;
- each `layout.brand_studios` entry is hung under its brand, and the brand
  is created if missing;
- a studio under a brand further up (brand, network, studio) is hung
  directly under the brand, as its files are filed;
- a former parent left with no child studios and nothing of its own is
  deleted.

No other studio is deleted. `apograph flatten` shows the changes, and
`apograph flatten --commit` makes them, without a run. It waits for a run in
progress to finish first.

## Previews

`extras.previews`. The source's generated scene preview, scrubber sprite
and its VTT are copied into the destination's generated folder, so the
destination doesn't have to make them again. This needs:
- Stash on both sides, both naming generated files by oshash (Stash's
  default);
- `source.generated` and `destination.generated`, the generated folders as
  host paths.

Files already in the destination's folder are kept. Some files may not be
readable by the SSH user, for example when Stash runs as root and writes
them for itself alone. Those are listed in the run's output as skipped,
and the destination generates them instead.

Generated files are a server's cache, so they aren't journaled:
`apograph undo` leaves them, and the destination's clean task removes
them.

## Generate

`extras.generate`. The destination generates what the new scenes still
lack: covers, previews, sprites and phashes. The run waits for it. That
can take long for big files, so `--no-generate` on `run` or `sync` skips
it for one run.

## Photo sets

`extras.photos`. Photo sets are zip and cbz files of images that sit
beside the videos, in a folder named after a performer or a studio:

```yaml
extras:
  photos:
    from: [/share/Videos]           # source host folders holding <name>/ folders
    dir: /mnt/tank/media/photos     # destination host folder
```

For every list entry of the run:
- **Finding the sets.** The zips and cbzs anywhere under `<from>/<name>/`
  are the entry's sets. Hidden and NAS system folders (`.x`, `@x`) are
  skipped. So are zips with no images in them, such as an ebook.
- **Placing them.** Each set goes to `<dir>/<name>/<file>`. A set found
  twice (same name and size) comes over once. Two different sets with one
  name are numbered `name (2).zip`.
- **Galleries.** The destination scans the folders that got new sets,
  then tags their galleries and images with the performer, or sets the
  studio.

Sets are copied and placed like videos, through staging, and journaled. The
source keeps its own: photo sets are never quarantined.
They are looked for on every run, even when there are no new videos.

`dir` has to be in a library folder the destination server scans, for images
as well as videos.

## Links

`extras.links`, a destination host folder on the library's filesystem.
It is a view of the library by performer, made of hard links, so it takes
no extra space:

```
<links>/<performer>/<studio>/<date> - <title>[ [code]].<ext>
```

Keep the folder outside the folders the destination server scans, or exclude
it there. Otherwise the server takes each link for another file of its scene.

Every named scene gets one link per performer, but none for the excluded
genders (`layout.exclude_genders`). A scene in an `_unidentified` folder,
or without a title, a date or a studio, gets none. Two scenes with the
same link name are numbered ` (2)`.

Each subtitle beside a video ([Subtitles](#subtitles)) gets a link beside each
of the video's, under the same name.

The links Apograph made are listed in `<links>/.links.manifest`, and only
those are ever re-pointed or removed. A file of yours with a link's name
is left alone and reported, and it is never added to the manifest, even
when it is the right file.

The view is rebuilt rather than undone: `apograph undo` removes the links
a run made, but not the re-pointing or removals, which the next rebuild
redoes anyway.

The summary also counts the links it skipped: names taken by files that aren't
Apograph's, and library files that couldn't be read. `apograph links` names
them, and with `--list` every link it would make, re-point or remove. A file that couldn't be read is most often gone while the server still
lists it; a clean on the destination server drops it.

A run rebuilds the links after it places or renames files.
`apograph links [--commit]` rebuilds them without a run. Rebuilding reads
every scene of the destination, which on Cove means one request per
video.

## Checks

`apograph doctor` checks that the links folder shares a filesystem with
the library, and the photos folder with staging, since files are
hard-linked between them.

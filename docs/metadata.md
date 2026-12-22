# Metadata

Once a run has placed files on the destination and the destination has
scanned them, Apograph gives them metadata. Then it renames them by what the
destination now knows. Then it writes a report.

## Phashes

The destination's scan doesn't compute phashes. Apograph copies each one
from the source instead, by oshash, where the destination's file has none.
This works on Stash and on Cove.

## Identify

The destination's own Identify runs on the new scenes. It uses the
stash-boxes the destination server is set up with:
- first those listed in `identify.stash_boxes`, in that order;
- then any others.

Identify is told to:
- merge performers, studio and tags, creating what the destination lacks;
- set the cover;
- skip a scene that matches several box scenes. Stash then tags it with
  `identify.skip_multiple_tag`; Cove has no such tag.
- never add performers of the genders in `layout.exclude_genders`.

`--no-identify` skips this. So does a destination with no stash-boxes set
up, and the report says so.

## The source's metadata

Each new scene is then compared with the source scene its file came from,
by stash-box ids:

| Destination | Source | What happens |
|---|---|---|
| no id | an id | The box couldn't match the file, so the source's metadata is copied over: **copied**. |
| an id | an id, none in common | Both are kept as they are, and the report lists the scene: **disagree**. |
| an id | no id | Identify found it: **newly identified**. |
| blank | not blank | Nobody could identify it, so the source's metadata is copied over: **filled**. |

A blank scene has no id, no title, no studio and no performers.

Copying takes:
- title, code, details, director, date and URLs;
- stash-box ids;
- the studio, with its parent studios;
- performers, except excluded genders;
- tags and the cover.

Performers and studios are found by stash-box id, then by name, and
created when missing. The two servers may reach one stash-box at different
addresses, so ids move from the source's endpoint to the destination's
endpoint of the same box, matched by box name.

A studio's parent chain comes along: a studio the destination lacks is
created under its parent, and one without a parent is linked to it. A
parent the destination already gives a studio is left alone.

Files in the unidentified folder get nothing from the source. Some of them
are copies whose duration is off their stash-box scene, and the source's id
would be a false claim.

## Curated fields win

The source's titles and dates were curated by hand, so they replace what
Identify wrote, and the source's URLs are added. Two exceptions:
- a scene whose two sides name different stash-box scenes is left alone;
- a destination title that differs only by a trailing format tag
  (`- 1080p`, `[4K]`) and is no longer than the source's is kept.

## Replan

With metadata in place, the selection's files on the destination are
planned again from the destination's own data, using the same rules
([naming.md](naming.md)). Each file whose name changed is moved, folders
the moves empty are removed, and the destination scans what changed.

Both Stash and Cove follow a renamed file by its fingerprint, so a scene
keeps its metadata. `apograph replan --performer X [--commit]` does the
same on its own, after metadata is fixed by hand.

## The report

Each run writes a report to `reports` (by default
`$XDG_STATE_HOME/apograph/reports/run-<time>.md`) and prints its path:
- counts of files, scenes, identified scenes by stash-box, unnamed files
  and copied phashes;
- newly identified scenes that name none of the selected performers or
  studios: often a bad fingerprint match;
- scenes where the two sides name different stash-box scenes;
- every newly identified scene, and every scene whose metadata was copied.

## Undoing a wrong match

```sh
apograph unmatch 123 456            # says what it would clear
apograph unmatch --commit 123 456
```

This clears the scenes' metadata on the destination and deletes the
performers, studios and tags left with nothing: no scene, image, gallery
or group. It waits for a run in progress to finish first. The files stay where they
are until a replan.

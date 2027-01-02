# Metadata

Once the destination server has scanned the new files, Apograph gives their
scenes metadata, renames the files by it, and writes a report.

A file that replaced a worse encode ([duplicates.md](duplicates.md)) is the
exception: it joins the scene that was already there, which keeps its own
metadata.

## Phashes

A phash is a fingerprint of what a video looks like, and stash-boxes match
scenes by it. Computing one takes a while, so Apograph copies them from the
source where the destination's file has none.

## Identify

The destination's own Identify runs on the new scenes. It uses the
stash-boxes the destination server is set up with:
- first those listed in `identify.stash_boxes`, in that order;
- then any others.

Identify is told to:
- merge performers, studio and tags, creating what the destination lacks;
- set the cover;
- skip a scene that matches several box scenes. Stash then tags it with
  `identify.skip_multiple_tag`; Cove has no such tag;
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

Files in the unidentified folder that Identify found nothing for get what the
source knows, such as their performers. If the source has a stash-box id for
one, it gets only the performers and tags: some of these files are copies whose
duration is off their stash-box scene, and the id would be a false claim.

## Curated fields win

The source's title and date always replace what Identify wrote, on the
understanding that you corrected them there, and the source's URLs are added.
Exceptions:
- a scene whose two sides name different stash-box scenes is left alone;
- a source title with `??` or broken characters in it is not used;
- a destination title that differs only by a trailing format tag
  (`- 1080p`, `[4K]`) and is no longer than the source's is kept.

## Renaming

Performers and studios the destination does not know yet are created. One
without a picture gets one: a performer with a stash-box link has Cove fetch
picture and details from there, any other performer or studio gets the
source's picture.

A video the destination refuses something for does not stop the others. Its
original stays on the source, and the next run with `--commit` finishes its
metadata first, whatever that run selects. The same goes for a run that was
cut. A cover that is no picture, or that the destination will not take, is
left behind.

With metadata in place, the files are named again from the destination's own
data, by the same rules ([naming.md](naming.md)). Files whose name changed are
moved, and folders left empty are removed. Scenes keep their metadata when
their file is renamed.

After you fix metadata by hand, `apograph replan` does the same on its own:

```sh
apograph replan --performer "Example Performer"            # dry run
apograph replan --performer "Example Performer" --commit
```

Scenes and files that `ignore` names, such as a duplicate finder's quarantine,
are left where they are and don't count when names are numbered
([configuration.md](configuration.md#ignore)).

## The report

A run that placed, moved or failed something writes a report to `reports` (by default
`$XDG_STATE_HOME/apograph/reports/run-<time>.md`) and prints its path:
- counts of files, scenes, identified scenes by stash-box, unnamed files
  and copied phashes;
- newly identified scenes that name none of the selected performers or
  studios: often a bad fingerprint match;
- scenes where the two sides name different stash-box scenes;
- every newly identified scene, and every scene whose metadata was copied;
- files that were replaced or renamed, and originals that stayed on the
  source, with the reason;
- duplicate scenes waiting for your decision.

## Undoing a wrong match

```sh
apograph unmatch 123 456            # shows what the scenes hold and would lose
apograph unmatch --commit 123 456
```

This clears the scenes' metadata on the destination and deletes the
performers, studios and tags left with nothing: no scene, image, gallery
or group. It waits for a run in progress to finish first. The files keep their
folder and name, and a replan leaves them there too. To move one, give its
scene the right metadata and replan.

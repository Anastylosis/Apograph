# Troubleshooting

- [An interrupted run](#an-interrupted-run)
- [An AI app's change was cut off](#an-ai-apps-change-was-cut-off)
- [What doctor's messages mean](#what-doctors-messages-mean)
- [Files that don't come over](#files-that-dont-come-over)
- [Files that stay on the source](#files-that-stay-on-the-source)
- [Slow runs](#slow-runs)

## An interrupted run

Before each file operation, Apograph records what it is about to do in a
journal. A run that finishes deletes its journal. One that is stopped with
Ctrl-C, or loses a host, keeps it, and no new run starts until it has been
undone:

```sh
apograph undo            # shows what it would put back
apograph undo --commit   # puts it back
```

Undo works from the newest step to the oldest, and looks at the files to see
how far a half-done step got. If it can't reverse a step, it stops there. Fix
the cause and undo again: it carries on from that step.

Undo on the machine that started the run: the journal is kept there.

A run stopped while copying has nothing to undo: no library file was
moved yet, and the next run carries on with what is in staging. Only when the
program was killed, or the computer went down, does it need an `apograph undo
--commit` first, which then finds nothing to put back.

A run stopped while verifying has nothing to undo. What it placed stays, and
the next run verifies it.

A run stopped while it moved originals to the quarantine has verified every
copy, so the copies stay. Undo puts only the originals back, and the next run
goes on from there.

Some things stay after an undo:
- **Changes on the destination server**: performers, studios and tags it
  gained, what identifying found, and studios that were flattened.
- **Copies in staging.** The next run uses them instead of copying again. To
  drop them, delete them from the staging folder, once `apograph undo` finds
  nothing more to undo.
- **The destination server's records** of files that went back. The next run
  isn't confused by them, and a clean on the server removes them.
- **Copied previews**, and changes to the links view other than new links.

Purged files are gone for good.

**"A run is in progress" when none is.** A run leaves a marker,
`.apograph-run`, in the destination's staging folder, and a move leaves one in
the source's quarantine folder, to keep other machines out. It lasts as long as the run's journal. If the machine that left it is
gone for good, delete the file by hand.

## An AI app's change was cut off

Closing the app while it moves files is an interrupted run like any other:
[above](#an-interrupted-run). [mcp.md](mcp.md#long-jobs-and-closing-the-app) says what
to expect at each step.

## What doctor's messages mean

| Check | If it fails or warns |
|---|---|
| `server` | Check the URL and the credentials. A warning about the version means your server isn't the release Apograph is tested with. |
| `capabilities` | Lists what Apograph can't do with this server. The steps that need it are skipped. |
| `ssh` | Check the host, user and key. If the key has a passphrase, load it with `ssh-add`: the message names a key that ssh-agent doesn't hold. If the host is unknown, log in once with `ssh`. |
| `rsync`, `sha256sum` | Install them on that host. |
| `latency` | The host is more than 15 ms away. Files don't pass through your machine, but a lost connection cuts the run, so run Apograph on or near one of the hosts. |
| `storage` | A ZFS scrub or resilver, or a RAID resync, is in progress. Runs work but are slow until it is done. |
| `zfs records` | The library's ZFS dataset has a `recordsize` of 64K or less, so reading a video takes many seeks. 1M suits videos better, but changes only files written after you set it. |
| `paths` | The server's path doesn't lead to the same file on the host. Check `paths` for that side. It must cover every library folder. |
| `outside quarantine`, `outside staging` | The server scans that folder and would take the files back in. Move the folder, or exclude it in the server. Doctor can't see exclusions, so the warning stays if you exclude it. |
| `space` | The free space where Apograph writes. |
| `same fs` | The two folders are on different filesystems, and hard links can't cross them. Move one. |
| `write` | The SSH user can't write there. |
| `copy login` | The source host can't log in to the destination by itself. The message shows the address it connects from, and a hint. |
| `journal` | A run was interrupted ([above](#an-interrupted-run)). |
| `run marker` | A run is in progress, perhaps from another machine. |

## Files that don't come over

The dry run says why:
- **Already on the destination.** The destination has the same file, whatever
  its name.
- **Name taken.** Another file has the planned name. Compare the two, then
  rename or remove one.
- **Same scene in another encode.** See [duplicates.md](duplicates.md).
- **Renamed on the destination.** The destination server lists the file under a
  name it no longer has, but the same file is in that folder under another
  name. Scan the folder the message names on the destination server. Until then
  the file is neither copied again nor quarantined.
- **Held on the destination by another tool.** The destination's only copy is
  in a scene or folder that `ignore` names
  ([configuration.md](configuration.md#ignore)). The file stays on the source
  until that tool is done: once it deletes the copy, the next run compares the
  file with the scene's other encodes, or brings it over.
- **Left out by exclude**, by `--exclude-file` or `exclude_files`.
- **Left alone since restored from quarantine.** Somebody brought the file back
  with `apograph quarantine restore`; `apograph quarantine release` lets runs
  take it again.
- **No longer on the source's disk.** Run a clean on the source server.

If a file you expect isn't mentioned at all, check that its scene credits the
performer or studio you named on the source server.

## Files that stay on the source

After a run in move mode, each file it kept is listed with the reason, in the
output and in the report. Most often the destination scene has no metadata
yet, or a file couldn't be read. The next run checks these files again.

## Slow runs

Verify reads every moved file in full on both hosts. The dry run says how much
that is. The first move of a library that was copied earlier can take hours.

- To keep the servers responsive, set `copy.bwlimit` and `verify.gentle`.
- `--no-generate` skips waiting for the destination to make previews.
- Apograph on another network than the hosts takes longer over every check. A
  step that takes more than a few seconds says how far it is, every few
  seconds, on stderr: asking the server for each list entry's scenes, looking
  at the files on both hosts, comparing encodes, checking copies, purging.
- On Cove, rebuilding the links view reads every video one by one. Turn
  `extras.links` off if it takes too long.

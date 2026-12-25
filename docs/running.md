# Bringing files over

`apograph run` brings the files of one or more performers and studios from
the source library to the destination library:

```sh
apograph run --performer "Example Performer" --studio "Example Studio"            # dry run
apograph run --performer "Example Performer" --studio "Example Studio" --commit
```

Without `--commit`, nothing changes. The dry run lists every file and shows:
- where each file would go;
- how much has to be copied;
- how much space staging has free.

A committed run adds its performers and studios to the list, so
`apograph sync` keeps them up to date from then on ([list.md](list.md)).
`--no-list` leaves the list alone.

In move mode, the default, a committed run ends by verifying each source
file against its copy on the destination and moving the verified ones into
quarantine. `--copy` leaves the source alone for one run, and `mode: copy` in
the config does it always. See [move.md](move.md).

## What a run does

1. **Select.** It finds the scenes of each `--performer`, and of each
   `--studio` with its sub-studios, on the source server. It plans their
   names ([naming.md](naming.md)) and keeps the files whose oshash the
   destination server doesn't have yet. A file the server lists but the
   destination disk no longer has (after an undo, say) is brought over
   again.
   - If the source server has no oshash for a file, Apograph computes one
     over SSH. Cove gives files under 64 KiB none.
   - A file whose scene the destination already has in another encode is
     held back until you decide ([below](#the-same-scene-in-another-encode)).
   - A file whose planned name is already taken on the destination, in any
     case, is skipped and listed.
   - Planned folders take the spelling of a folder already on disk that
     differs only in case, since over SMB the two are one folder.
2. **Copy.** rsync runs on the source host and pushes to the destination
   host over SSH, in `copy.streams` parallel streams of about equal size.
   Files land in `destination.staging`, under the source folder they came
   from and their path below it.
   - rsync keeps partial files, so an interrupted copy resumes.
   - A file already whole in staging is not copied again.
3. **Place.** Each copy is hard-linked to its planned name and then
   unlinked from staging, so an existing file is never replaced. Staging
   folders the run empties are removed.
4. **Scan.** The destination server scans the folders the files went into.
   Apograph then checks that the server has each file's oshash.
5. **Metadata.** Phashes come from the source, the destination runs
   Identify, and the source's metadata fills what Identify couldn't. The
   source's curated titles, dates and URLs win. See
   [metadata.md](metadata.md).
6. **Flatten.** Only brands stay parent studios on the destination.
7. **Replan.** The files of every performer and studio that got new ones
   are renamed by the destination's own metadata, and the destination
   scans them again. That covers all their files on the destination, not
   only the new ones, so an older file whose metadata has changed since can
   be renamed too. The summary and the report give each old and new name,
   and say which files were there before the run.
8. **Previews and generate.** The source's previews are copied where
   both sides are Stash, and the destination generates the rest.
9. **Photo sets and links.** The entries' photo sets come over as
   galleries, and the per-performer links view is rebuilt.
10. **Verify.** Each placed file, and in move mode each file the destination
    already had, is checked on both disks, sha256 included
    ([move.md](move.md)).
11. **Quarantine.** In move mode, the verified source files move into
    `quarantine.dir`.
12. **Report.** It lists what came over, what was quarantined or kept, and
    the matches to check. Its path is printed.

Steps 6, 8 and 9 are the extras ([extras.md](extras.md)). Subtitle files
travel with their videos from step 2 on. When nothing new is placed,
steps 5 to 8 are skipped. Photo sets are still looked for. The report is
written only if something came over or was verified. Committed runs wait
for each other ([list.md](list.md#one-run-at-a-time)), and a run from another
machine is kept out by a marker file, `.apograph-run`, in the destination's
staging folder. The marker stays while the run's journal does. If the
machine that left it is gone for good, delete the file by hand.

## The same scene in another encode

A re-encode has another oshash, so by oshash alone it looks like a new file.
A source file counts as the same scene as a destination file when all of
these hold:
- they share a stash-box id, whatever the endpoint;
- their durations are within `layout.duration_tolerance`;
- their phashes differ in at most 8 bits.

A duration or phash that either server lacks is not held against the pair.

With `same_scene.mode: ask`, the default, such a file is neither copied nor
quarantined. The run lists both files with resolution, codec, bitrate and
size, and says which looks better: the higher resolution, then, for files of
one codec, the higher bitrate. Each pair comes with the config lines that
settle it:

```yaml
same_scene:
  mode: ask
  keep_both: ["0123456789abcdef"]                         # bring it over as well
  keep_destination: {"fedcba9876543210": "0f1e2d3c4b5a6978"}   # do without the source's
```

- **`keep_both`** brings the file over beside the other one. If its name is
  taken it gets ` (2)`. `mode: keep_both` does this for every such file.
- **`keep_destination`** names the source file, then the destination file
  kept in its place. The source file isn't copied, and move mode quarantines
  it ([move.md](move.md#a-scene-kept-in-another-encode)).
- **To replace the destination's file** with the source's, use `keep_both`,
  and delete the other file on the destination once the new one is there.

Two encodes that are both only on the source are not compared: both come
over.

## Leaving files out

```sh
apograph run --performer "Example Performer" --exclude-file "/share/Videos/unwanted.mp4"
```

`--exclude-file`, on `run` and `sync`, leaves one source file alone for one
run: it is neither copied nor quarantined. It takes the file's oshash, or its
path on the source host or server, and can be repeated. One that matches no
selected file stops the run, in case it was mistyped. `exclude_files` in the
config is a list of oshashes left out of every run. The dry run of `run`
shows each file's oshash.

## Going easy on the hosts

- `copy.bwlimit` (`80M`, `1.5G`) caps what all copy streams together send, in
  bytes per second.
- `verify.gentle: true` computes the checksums one file at a time, under
  `nice` and, where the host has it, `ionice`. ZFS ignores `ionice`, so there
  it is the single file at a time that helps.
- The dry run says how much verify will read on each host. It warns when a
  ZFS scrub or resilver, or a Linux RAID resync, is keeping either host's
  disks busy, and so does `doctor`.

The files don't pass through the machine running Apograph, but every check
does, and losing the connection cuts the run. Run it on or near one of the
hosts: `doctor` warns when a host is more than 15 ms away.

## What it needs

- **SSH to both hosts** from the machine running Apograph (`source.ssh`,
  `destination.ssh`). Only keys are used, never passwords. A key with a
  passphrase works while ssh-agent holds it.
- **rsync on both hosts.**
- **A login from the source host to the destination host**, without a
  prompt:
  - The source host uses its own SSH keys, or `copy.key` (a path on the
    source host).
  - It connects as `destination.ssh.user`, to `destination.ssh.direct`
    when set (`host` or `host:port`, for a direct link between the NASes),
    otherwise to `destination.ssh.host` and `port`.
  - The destination's host key must already be in the source host's
    `known_hosts`, because the copy runs with `BatchMode=yes`.
- **Staging on the same filesystem as `layout.dest_root`**, since placing a
  file is a hard link. Doctor checks this.
- **`sha256sum` on both hosts**, for verify.
- **In move mode, `quarantine.dir`** on the same filesystem as the source
  library, outside the source server's library folders.

`apograph doctor` checks all of these, including that the source host can
log in to the destination the way rsync does. When it can't, doctor shows
the address the source host connects from and hints at the cause.

## When a run fails

A file that fails is reported, and the run goes on with the rest:
- a copy whose size comes out wrong;
- a name taken by the time the file is placed;
- a file the destination didn't pick up in its scan.

Running again picks up where the run left off:
- files already on the destination are skipped;
- whole copies in staging are placed without being copied again.

A run that is cut off (Ctrl-C, or a dropped SSH connection), or that
leaves a file under two names, keeps its journal. `apograph undo` then
puts back what it did: placed files go back to staging, where the next run
finds them whole and places them without copying again. See the README.

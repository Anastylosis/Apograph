# The list and sync

The list names every performer and studio whose files belong on the
destination. `apograph sync` brings over whatever of theirs is new on the
source, so the destination keeps up as the source library grows.

```sh
apograph sync            # dry run: what each entry would bring over
apograph sync --commit
```

## The list file

The config's `list` names it. The default is `list.yaml` beside the config
file; any relative path is taken from the config file's folder. It looks
like this:

```yaml
- performer: Example Performer
- studio: Example Network            # sub-studios included
  exclude_studios: [Example Sub]     # ...except this one and its own subs
- performer: Example Two
  fallback: Example Performer        # top folder for scenes with no studio
  exclude_performers: [Example Man]  # leave out scenes with this performer
```

Each entry is a performer or a studio, never both:
- **`fallback`** is the top folder for the entry's scenes that have no
  studio ([naming.md](naming.md)). The default is the entry's own name.
- **`exclude_studios`** leaves out scenes of those studios, and of the
  studios under them.
- **`exclude_performers`** leaves out scenes with any of those performers.

Names are compared without regard to case. A name listed twice is an
error. A scene that several entries select comes over once, with the
first entry's fallback.

The list grows three ways:
- **A committed `apograph run`** adds the performers and studios it was
  given, unless `--no-list` is passed. Several performers in one run share a
  fallback folder, the first one's name, and are listed with it.
- **`apograph list add --performer X --studio Y [--fallback F]`** adds them
  without running.
- **Editing the file.** Comments are kept when Apograph appends to it.

`apograph list` prints it, numbered. `run`, `replan` and `plan` take such a number in
place of a name: `apograph run --entry 3` runs the third entry, with its fallback and
excludes. To drop an entry, delete it from the file.

## What sync does

A sync is one run ([running.md](running.md)) over every entry at once, with one
report. A few things differ:
- **A name the source doesn't know** is reported and skipped. For example,
  a performer renamed on the source. The rest of the sync goes on.
- **The dry run** prints one line per entry with something new, the names
  the source lacks, and how many entries are up to date.
- **Renaming after placing** covers only the entries that got new files.
  `apograph replan` with no names renames the whole list's files.
- **When nothing is new** and nothing is left to move, a committed sync
  changes nothing and writes no report.

`apograph plan` and `apograph replan` also work on the whole list when
they are given no `--performer` or `--studio`.

Committed runs, syncs and replans wait for each other
([running.md](running.md#one-run-at-a-time)).

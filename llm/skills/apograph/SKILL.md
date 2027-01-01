---
name: apograph
description: Drive the apograph command-line tool, which copies a performer's or studio's videos from a catch-all Stash or Cove library to a curated one, renames them from their metadata, verifies every copy and quarantines the originals. Use this whenever the user wants to bring files over to their curated library, sync their list of performers and studios, see how files would be named, find out why a file did not come over or stayed on the source, look into, restore or purge the quarantine, or recover from an interrupted run, even if they do not name apograph.
---

# apograph

Apograph works with two libraries, each with a Stash or Cove server and a host
reachable over SSH: the **source** (everything) and the **destination** (curated).
It moves files between the user's own machines, so mistakes cost them real files.

If tools such as `check_setup`, `plan_move` or `show_quarantine` are available through
MCP, prefer them. All but `list_add` and those named `apply_...` only look. Each change has a
preview, such as `preview_run` for `apograph run`. The `apply_...` tools are there only if the
user allowed them in the config: call one only after the user has seen that preview and said
yes to it. Without them the preview gives a command. They may leave names out: then speak of list entries by
number and scenes by id, and do not run commands just to get the names.

## The one rule

**Commands only show what they would do until `--commit` is given.** So:
1. Run the command without `--commit`.
2. Tell the user in a few lines what it would do: how many files, how much data,
   what would be replaced or quarantined, what is skipped and why.
3. Add `--commit` only after the user says yes to that command. A yes to one run is
   not a yes to the next.

`apograph list add` and `apograph config init` have no dry run: they write at once.

## Reading results

- Add `--json` for machine-readable output on stdout. It also never prompts.
- The exit code is 0 on success and 1 on any failure. A failure prints a line starting
  with `Error:` on stderr; there are no error codes, so read the text.
- A run that finished can still have failures for single files. Look at `errors` in the
  JSON, and at the report, before calling it a success.
- A committed run over a large library can take hours. Run it in the background or
  let the user run it in their own terminal, and do not stop it because it is quiet.

## Common tasks

**Does the setup work?** `apograph doctor --json`. Each check is `ok`, `warn`, `fail`
or `skip`. It tests write access by creating a small file in Apograph's folders and
removing it. `apograph config check` only validates the file.

**What is on the list?** `apograph list --json`.

**Bring over one performer or studio.**
`apograph run --performer "Example Performer" --json`, then the same with `--commit`.
`--performer` and `--studio` can be repeated; a studio includes its sub-studios. The
names must be as the source server has them. A committed run adds the names to the list
unless `--no-list` is given.

**Bring over everything new.** `apograph sync --json` does the same for the whole
list.

**How would files be named?** `apograph plan --side source --performer "Example Performer"`.
Without `--side` it reads the destination. Files noted `unidentified` lack a
title or studio on the server; fix the metadata there, not the file.

**Metadata was corrected on the destination.** `apograph replan --performer "Example Performer"`
renames files to match. Without names it covers the whole list.

**A scene was matched to the wrong stash-box entry.** `apograph unmatch SCENE_ID` shows
what it would clear.

**What is in quarantine?** `apograph quarantine --json` lists each day's folder.
`apograph quarantine restore DAY` shows what would go back; `DAY` is as listed,
and `--destination` means the files a better encode replaced.
Runs leave a restored file alone; `apograph quarantine release PATH` lets them take it again.

**A run was interrupted.** New runs are refused until it is undone. `apograph undo`
shows what it would put back. It must run on the machine that started the run.

**Why did a file not come over, or stay on the source?** The dry run gives the reason
for each. The usual ones: the destination has it already, its planned name is taken, it
is another encode of a scene, or its copy could not be verified. Details:
https://github.com/Anastylosis/Apograph/blob/master/docs/troubleshooting.md

## Ask before you do any of these

- Anything with `--commit`.
- `apograph quarantine purge --commit`. It deletes files for good. Ask for it on its
  own, never as a step of something larger, and show the dry run's numbers.
- `apograph flatten --commit` changes and deletes studios across the whole destination
  server, not only the ones the user is working on.
- `apograph unmatch --commit` clears scenes' metadata and deletes performers, studios and
  tags left with nothing.
- `apograph list add`, and any edit of the config or the list file.
- A run with `--move` when the config says `mode: copy`.

## Never

- Do not move, rename or delete library files yourself over SSH, or in the quarantine
  or staging folders. Apograph checks each file and journals each move; a shell does not.
- Do not delete a journal, a lock or the `.apograph-run` marker to get past "a run is in
  progress". Another machine may be working. Explain it and let the user decide.
- Do not print the config: it may hold API keys. Ask for the setting you need, or use
  `apograph config check`.
- Do not start a second committed run beside a running one. It waits for the first.

## Where things are

- Config: `$XDG_CONFIG_HOME/apograph/config.yaml`, usually under `~/.config`; `--config`
  names another. The list is `list.yaml` beside it unless the config says otherwise.
- Every flag: `apograph <command> --help`.
- What a run does, step by step: https://github.com/Anastylosis/Apograph/blob/master/docs/running.md
- When a scene exists in two encodes: https://github.com/Anastylosis/Apograph/blob/master/docs/duplicates.md
- Moving, restoring and purging: https://github.com/Anastylosis/Apograph/blob/master/docs/move.md

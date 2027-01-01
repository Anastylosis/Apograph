# For AI apps

`apograph mcp` lets an AI app such as Claude Desktop work with your setup: "does everything
work?", "what would a run bring over for number 3 on my list?", "how much is in
quarantine?". It is a [Model Context Protocol](https://modelcontextprotocol.io) server over
stdio. As installed it only looks. You can let it do more, one group at a time.

- [Quick start](#quick-start)
- [What it can do](#what-it-can-do)
- [Preview, then apply](#preview-then-apply)
- [Letting it change things](#letting-it-change-things)
- [What it never does](#what-it-never-does)
- [What the AI sees](#what-the-ai-sees)
- [Setup](#setup)
- [Long jobs, and closing the app](#long-jobs-and-closing-the-app)
- [Undoing](#undoing)
- [Errors](#errors)

## Quick start

1. `apograph doctor` passes in a terminal.
2. Add Apograph to the app. For Claude Desktop, in `claude_desktop_config.json`
   (Settings → Developer → Edit Config):

   ```json
   {
     "mcpServers": {
       "apograph": {
         "command": "apograph",
         "args": ["mcp"]
       }
     }
   }
   ```

3. Restart the app and ask: "Is my Apograph setup all right, and what would a run bring
   over for the first name on my list?"
4. To let the AI carry a run out as well, add this to Apograph's config and restart the
   app:

   ```yaml
   mcp:
     allow: [run]
   ```

## What it can do

These are always there, and change nothing:

| Tool | What it answers | On the command line |
|---|---|---|
| `check_setup` | whether both servers and both hosts can be reached, the path mappings fit, there is free space, and no run is unfinished | `apograph doctor` |
| `show_list` | the performers and studios on your list | `apograph list` |
| `plan_move` | where the files of one performer or studio would go, and which can't be named | `apograph plan` |
| `preview_run` | what a run would bring over for one performer or studio, skip and quarantine | `apograph run` |
| `preview_sync` | the same for the whole list | `apograph sync` |
| `preview_replan` | which files on the destination would get another name | `apograph replan` |
| `preview_flatten` | which studios would lose or change their parent, or be deleted as empty | `apograph flatten` |
| `preview_links` | which links of the per-performer view would be made, re-pointed or removed | `apograph links --list` |
| `preview_unmatch` | what the given destination scenes hold and would lose | `apograph unmatch` |
| `preview_undo` | how an interrupted run would be reversed | `apograph undo` |
| `preview_restore` | which files of a quarantine day would go back | `apograph quarantine restore` |
| `show_quarantine` | what is set aside on each host, by day, and what a purge may delete | `apograph quarantine` |
| `job_status` | how a job is going, or how it ended | |
| `stop_job` | stops the running job | |

These are there only when the config allows their group:

| Tool | What it does | Group |
|---|---|---|
| `list_add` | puts a performer or studio on the list | `list` |
| `apply_run` | carries out `preview_run` or `preview_sync`, copying or moving as `mode` says | `run` |
| `apply_undo` | carries out `preview_undo` | `run` |
| `apply_replan` | carries out `preview_replan` | `rename` |
| `apply_flatten` | carries out `preview_flatten` | `library` |
| `apply_links` | carries out `preview_links` | `library` |
| `apply_unmatch` | carries out `preview_unmatch` | `library` |
| `apply_restore` | carries out `preview_restore` | `restore` |

`preview_run` is the dry run of `apograph run`, with every file: what comes over, what it
replaces, which originals go to quarantine, what is skipped and why. It reads both servers
and both disks, so it is slower than `plan_move`.

`plan_move` reads only the source's media server by default: the names its files would
get, those the destination already has included. Asked for the destination,
it shows which files there don't have the name their metadata gives them.
`preview_replan` may show fewer: it also looks at the disk, and keeps a folder that
differs only in its capitals.

For an entry of the list, the entry's `fallback` and excludes count; for a name, they
don't.

`check_setup` is a little more careful than `doctor`:
- `doctor` tests a folder by creating a file in it and removing it.
  `check_setup` only asks the host whether the folder's permissions allow
  writing. A read-only filesystem or a full quota can still get in the way.
- It adds no host key to any `known_hosts`, whatever `accept_new_host_key` says.
  Connect to a new host once with `ssh`, or run `apograph doctor` in a terminal.

## Preview, then apply

Every change but `list_add` needs a preview first, and every preview shows each
file or scene it is about. If its group is allowed, the preview has an id, and the matching
`apply_` tool takes that id and nothing else: no names, no paths, no options. You can have
it do some of the rows only ("just rows 2 and 5").

- **It does what was shown.** Apograph plans again and carries out only the rows
  that come out the same: the same files, of the same size and time, to the same names,
  replacing the same files. The rest is left alone and reported as `changed`. Files that
  turned up since are not touched.
- **An id works once**, for one hour, until a newer preview of its kind or a restart.
- **Your yes is up to the app.** Apograph can't see whether you agreed; it relies on the AI
  to ask, and on the app to ask you before it calls a tool. Leave that question on for the
  `apply_` tools.

A run from a preview differs from `apograph run --commit` in a few ways:
- It leaves out `extras.flatten` and `extras.links`, which go over the whole
  destination library. They have previews of their own.
- After the metadata is in, it renames only the files it brought over. `apograph run` also
  renames older files of the same names.
- It adds nothing to your list.
- Before the originals go to quarantine, their size and time are compared with the
  preview once more, on top of the usual verify.

A new file's final name follows the metadata it gets on the destination, so it can differ
from the one shown. Its `now` in the result has the final one.

Without the group, or to see more, each preview names a **command** that shows the same in a
terminal. Add `--commit` to carry it out. That is a run of its own, not of the preview.

## Letting it change things

```yaml
mcp:
  allow: [list, run]
```

| Group | Lets the AI |
|---|---|
| `list` | add performers and studios to the list. It can't remove or change any |
| `run` | copy and move files by a preview, and undo an interrupted run |
| `rename` | rename files on the destination by their metadata |
| `library` | change studios, clear scenes and rebuild the links view on the destination |
| `restore` | move files out of quarantine |

Nothing is allowed by default, and an update never adds a group. Restart the app after a
change. An unknown group keeps the server from starting. `--disable` still leaves single tools
out.

## What it never does

- **Delete library files.** There is no purge. `apograph quarantine purge` shows what it would
  delete, and `--commit` deletes it; only you can run that.
- **Overwrite a file.** A name that is taken is skipped.
- **Take servers, folders, keys or options from the AI.** They come from the config, and it can't
  change the config.
- **Change an entry of your list, or remove one.**
- **Run two changes at once,** or anything while an interrupted run waits for its undo.

`library` does delete on the media server: studios left empty, and performers and tags that nothing
uses once a scene is cleared. The previews say so.

## What the AI sees

**What the AI sees leaves your computer** when the AI runs in the cloud: it goes to the
company behind it. So names, titles and folders are left out unless you ask for
them. That also keeps an AI from balking at a title. What it gets:

| Tool | Without `--show-names` |
|---|---|
| check_setup | each check with its result, free space, and a general hint instead of the details |
| show_list | how many entries there are; for each its place in the list, whether it is a performer or a studio, and how many names it excludes |
| plan_move | counts, sizes, the notes such as `undated` or `unidentified:no-title`, and each file's scene id on your server |
| preview_run, preview_sync | counts, sizes, and for each file its scene id and what would happen to it, without the reason |
| the other previews | the same: what would happen to each row, with scene ids and sizes where there are any |
| apply_… | what became of each row, and how many errors there were |
| show_quarantine | everything but the folders' paths |

With `--show-names` it also gets the names on your list, file names, titles, folders on
both hosts, and the details of errors.

Either way it never gets API keys, passwords, or how your hosts are reached: host names,
IP addresses, SSH users and key files appear as `[hidden]`. With `--show-names`, a folder
that happens to be named like a host is still shown.

Without `--show-names`:

- **To see the names behind a preview, run its command** in a terminal, such as
  `apograph run --entry 3`. Without `--commit` it only shows. Where the command says `NAME`,
  `PATH` or `FILE`, put in what you told the AI, or your config file.
- To plan an entry, tell the AI its number in the list. If you type a performer's
  name instead, the AI knows that name from you.
- Scene ids are your media server's own numbers. They let you look up a scene the
  AI mentions.
- Error messages keep only their first part, since the rest may quote a name.
  Run the command in a terminal to see all of it.

Text that came from a file or a server is only passed on. Invisible characters
and those that turn text around are spelled out, as in `[U+202E]`.

## Setup

The [quick start](#quick-start) has the block for Claude Desktop. Use the full path to
`apograph` if the app does not find it. Claude Code:

```sh
claude mcp add apograph -- apograph mcp
```

Other apps that run local MCP servers take the same command and arguments.

| Option | |
|---|---|
| `--show-names` | let the AI see names, titles, folders and error details |
| `--disable tool,tool` | leave tools out |
| `--config FILE`, `-c` | a config file in another place; give its full path |

- Nothing asks for a password here. Credentials come from the config, or the
  variables and files it names. Apps started from a menu don't see variables set in
  your shell: add those under `"env"` beside `"args"`.
- A username and password log in once, and the session is kept. After a refused password
  it isn't tried again for 15 minutes, or until it changes in its file: Cove locks an
  account after a few.
- An SSH key with a passphrase works only if the app can reach `ssh-agent`, which
  needs `SSH_AUTH_SOCK` in `"env"` if the app doesn't have it.
- Changes to the config count after the app restarts the server. Changes to the list
  count at once.

## Long jobs, and closing the app

Reading a big library from far away can take many minutes, and a move can take hours,
longer than AI apps wait for an answer. So plans, previews, `show_quarantine` and the `apply_`
tools are jobs: the call answers after at most 25 seconds, and the job goes on. Ask the AI
how it is going, or to stop it. One job runs at a time. The last five are remembered until
the app restarts.

**Closing the app stops the job.** A preview only reads, so nothing is left half done. A job
that changes files ends as with Ctrl-C:

| It was | What you find |
|---|---|
| copying | nothing in the library has changed. The next run carries on with the copy |
| placing or renaming | the files moved so far, and a journal of them. **Nothing else runs until you undo it**: ask for `preview_undo`, or run `apograph undo` |
| verifying | the new files are in place and all originals too. The next run verifies again |
| quarantining | the same as when placing, but the new files stay: the undo puts only the originals back |
| changing studios or scenes | what was done stands, and the rest is as it was |

Apograph takes up to 45 seconds to end a change in good order. If the app kills it before that,
or the power fails, the journal on disk has every move that was begun, so the undo is
the same. No file is lost in either case: an original goes to quarantine only once its copy is
verified. For a run of many hours, use a terminal.

If the AI app gives up on a call, a change goes on; only stopping it or closing the app ends
it.

A host that is offline or stops answering ends a preview with an error, not in a wait
without end: `check_setup` gives up after about 45 seconds, and a preview once the host
or the media server has been silent for about a minute.

Long results come in parts. The AI asks for the next one with `next_offset`.

## Undoing

| After | To go back |
|---|---|
| a run that was cut off | `preview_undo`, or `apograph undo` |
| a finished run | `preview_restore` puts originals and replaced files back until you purge them. What came over stays |
| a finished replan | by hand; `before-replan-….json` in the `reports` folder has the old names |
| flatten | by hand on the media server; `before-flatten-….json` has the former parents and what was deleted |
| unmatch | identify the scenes again; `before-unmatch-….json` has all they held |
| links | rebuild them |
| `list_add` | delete the entry from the list file |

The `before-` files are written before anything changes. If one can't be, nothing is changed.

## Errors

A failed call returns `{"code": "...", "message": "..."}`, and so does a job that
failed. The codes don't change:

| Code | Meaning |
|---|---|
| `invalid_args` | an argument is missing, unknown or of the wrong kind |
| `config` | a setting this needs is missing or wrong |
| `not_found` | the library has no such performer, studio or scene, or there is no such entry, job or quarantine day |
| `busy` | a job or a check of the setup is still running, or another run is, here or from another computer |
| `preview_gone` | the preview was used, is over an hour old, or a newer one took its place |
| `changed` | things are not as the preview of an undo showed them, so nothing was done |
| `unfinished_run` | an earlier run was cut off and must be undone first |
| `login` | a media server's credentials are missing or refused |
| `server_unavailable` | a media server doesn't answer, or answered with an error |
| `host_unavailable` | a host can't be reached over SSH, or its files can't be read |
| `list_unavailable` | the list file has a mistake or can't be read |
| `stash_box_unavailable` | the stash-box of `layout.duplicates_box` doesn't answer |
| `interrupted` | the call was cancelled, or the app is closing |
| `failed` | anything else, such as two files that would get one name |
| `internal` | a bug in Apograph; please report it |

If the server doesn't start, the app's log has the reason. A config that can't be
used is reported without details, since they could quote a key: run `apograph
config check`. An unknown group in `mcp.allow` is named as such.

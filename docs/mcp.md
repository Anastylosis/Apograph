# For AI apps

`apograph mcp` lets an AI app such as Claude Desktop answer questions about your
setup: "does everything work?", "what would a run bring over for number 3 on
my list?", "how much is in quarantine?". It is a
[Model Context Protocol](https://modelcontextprotocol.io) server over stdio.

- [What it can do](#what-it-can-do)
- [What it cannot do](#what-it-cannot-do)
- [What the AI sees](#what-the-ai-sees)
- [Setup](#setup)
- [Long jobs](#long-jobs)
- [Errors](#errors)

## What it can do

| Tool | What it answers | On the command line |
|---|---|---|
| `check_setup` | whether both servers and both hosts can be reached, the path mappings fit, there is free space, and no run is unfinished | `apograph doctor` |
| `show_list` | the performers and studios on your list | `apograph list` |
| `plan_move` | where the files of one performer or studio would go, and which can't be named | `apograph plan` |
| `preview_run` | what a run would bring over for one performer or studio, skip and quarantine | `apograph run`, without `--commit` |
| `show_quarantine` | what is set aside on each host, by day, and what a purge may delete | `apograph quarantine` |
| `job_status` | how a plan, a preview or a look at the quarantine is going, or how it ended | |
| `stop_job` | stops it | |

`preview_run` is the dry run of `apograph run`: what would come over, how big it is,
what is skipped and why, and how many originals would go to quarantine. It reads both
servers and both disks, so it is slower than `plan_move`. It looks at photo sets too, but
not at the studios `extras.flatten` would change. `mode` comes from the config.

`plan_move` reads only the source's media server by default: the names its files would
get, those the destination already has included. Asked for the destination,
it shows which files there don't have the name their metadata gives them.
`apograph replan` may rename fewer: it also looks at the disk, and keeps a folder that
differs only in its capitals.

For an entry of the list, the entry's `fallback` and excludes count; for a name, they
don't.

## What it cannot do

It changes nothing. It can't copy, move, rename, restore, purge or undo, start a
scan, or edit your list or config. The AI names the command, and you run it. It
writes no journal, report, list or lock, so it can stay open while you work in a
terminal.

`check_setup` is a little more careful than `doctor` for the same reason:
- `doctor` tests a folder by creating a file in it and removing it.
  `check_setup` only asks the host whether the folder's permissions allow
  writing. A read-only filesystem or a full quota can still get in the way.
- It adds no host key to any `known_hosts`, whatever `accept_new_host_key` says.
  Connect to a new host once with `ssh`, or run `apograph doctor` in a terminal.

## What the AI sees

**What the AI sees leaves your computer** when the AI runs in the cloud: it goes to the
company behind it. So names, titles and folders are left out unless you ask for
them. That also keeps an AI from balking at a title. What it gets:

| Tool | Without `--show-names` |
|---|---|
| check_setup | each check with its result, free space, and a general hint instead of the details |
| show_list | how many entries there are; for each its place in the list, whether it is a performer or a studio, and how many names it excludes |
| plan_move | counts, sizes, the notes such as `undated` or `unidentified:no-title`, and each file's scene id on your server |
| preview_run | counts, sizes, and for each file its scene id and what would happen to it, without the reason |
| show_quarantine | everything but the folders' paths |

With `--show-names` it also gets the names on your list, file names, titles, folders on
both hosts, and the details of errors.

Either way it never gets API keys, passwords, or how your hosts are reached: host names,
IP addresses, SSH users and key files appear as `[hidden]`. With `--show-names`, a folder
that happens to be named like a host is still shown.

Without `--show-names`:

- To plan an entry, tell the AI its number in the list. If you type a performer's
  name instead, the AI knows that name from you.
- Scene ids are your media server's own numbers. They let you look up a scene the
  AI mentions.
- Error messages keep only their first part, since the rest may quote a name.
  Run the command in a terminal to see all of it.

## Setup

`apograph doctor` should pass in a terminal first. Use the full path to `apograph` if
the app does not find it.

Claude Desktop, in `claude_desktop_config.json` (Settings → Developer → Edit
Config), then restart the app:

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

Claude Code:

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

## Long jobs

Reading a big library from far away can take many minutes, longer than AI apps wait
for an answer. So `plan_move`, `preview_run` and `show_quarantine` are jobs: the call answers
after at most 25 seconds, and the job goes on. Ask the AI how it is going, or to stop
it. One job runs at a time. **Closing the app stops the job**; as it only reads,
nothing is left half done. The last five jobs are remembered until the app restarts.

A host that is offline or stops answering ends in an error, not in a wait
without end: `check_setup` gives up after about 45 seconds, and a job once the host
or the media server has been silent for about a minute.

Long results come in parts. The AI asks for the next one with `next_offset`.

## Errors

A failed call returns `{"code": "...", "message": "..."}`, and so does a job that
failed. The codes don't change:

| Code | Meaning |
|---|---|
| `invalid_args` | an argument is missing, unknown or of the wrong kind |
| `config` | a setting this needs is missing or wrong |
| `not_found` | the library has no such performer or studio, or there is no such entry or job |
| `busy` | a job, or a check of the setup, is still running |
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
config check`.

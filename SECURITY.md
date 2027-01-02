# Security

## Credentials

Apograph holds:
- **the media servers' credentials:** a Stash API key, or a Cove username
  and password or API token;
- **stash-box API keys**, for the durations the planner looks up;
- **the path of an SSH key** for each host. It never handles SSH passwords.

Each credential can be given in the config, through an environment variable
(`*_env`), or in a file (`*_file`). A missing one is asked for on a terminal,
but never under `--json` or when stdin is not a terminal. The config file is
written `0600`; keep it out of version control.

A changed host key on a known SSH host is always refused.
`accept_new_host_key` only affects the first contact with a host.

## Network

Apograph talks only to:
- the two media servers;
- the two hosts holding the files, over SSH;
- the stash-boxes named in `identify.stash_boxes`;
- api.github.com, only when you run `apograph version`, to look up the latest
  release. It sends nothing but Apograph's own version.

The source host also connects to the destination host, for rsync. Nothing goes
to any other party.

## Safety of library files

Apograph moves, renames and deletes files on both hosts:
- **Dry runs by default.** Every command that changes files is a dry run
  without `--commit`.
- **Nothing is overwritten.** Files are moved by hard link and unlink. A name that is
  taken, whatever its letter case, is refused.
- **A journal.** Every move of a library file is journaled before it happens, so
  `apograph undo` reverses an interrupted run.
- **Replaced files are kept.** A destination file that a better encode
  replaces goes to the destination's quarantine, and only after the new copy
  matches its original, sha256 included.
- **Verify before quarantine.** A source file is quarantined only after its
  copy is verified on the destination's disk, sha256 included, or when the
  destination has the scene in a better encode, or one you chose. Purge checks
  the kept file again before deleting.

## AI apps

`apograph mcp` hands an AI app what it reads, and an AI can be talked into things by a title
or a file name. So:
- **It only looks** until you name groups of changes in `mcp.allow`. The AI can't change the
  config.
- **A change takes the id of a preview**, which works once and for an hour. Only
  what that preview showed is touched, as long as it hasn't changed since.
- **Apograph can't tell whether you agreed.** With a group allowed, the app's own question before each
  tool call is what stands between a planted text and a change. Don't switch it off for the
  `apply_` tools.
- **Library files are never deleted.** Purging needs a terminal.
- **Keys, passwords and addresses** never reach the AI; names, titles and paths only with
  `--show-names`.

It talks over stdin and stdout and opens no port. [docs/mcp.md](docs/mcp.md) has the details.

## Reporting a vulnerability

Please don't open a public issue. Report it by email to
wasylq@anastylosis.org or through a GitHub security advisory. There is no bug
bounty.

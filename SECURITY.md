# Security

## Credentials

Apograph holds:
- **the media servers' credentials:** a Stash API key, or a Cove username
  and password or API token;
- **stash-box API keys**, for the durations the planner looks up;
- **the path of an SSH key** for each NAS. It never handles SSH passwords.

Each credential can be given in the config, through an environment variable
(`*_env`), or in a file (`*_file`). A missing one is asked for on a terminal,
but never under `--json` or when stdin is not a terminal. The config file is
written `0600`; keep it out of version control.

A changed host key on a known SSH host is always refused.
`accept_new_host_key` only affects the first contact with a host.

## Network

Apograph talks only to:
- the two media servers;
- the two NAS hosts over SSH;
- the stash-boxes named in `identify.stash_boxes`.

The source NAS also connects to the destination NAS, for rsync. Nothing goes
to any other party.

## Safety of library files

Apograph moves, renames and deletes files on both NASes:
- **Dry runs by default.** Every command that changes files is a dry run
  without `--commit`.
- **Nothing is overwritten.** Files are moved by hard link and unlink. A taken
  name, in any case, is refused.
- **A journal.** Every move, link and write is journaled before it happens, so
  `apograph undo` reverses an interrupted run.
- **Verify before quarantine.** A source file is quarantined only after its
  copy is verified on the destination's disk, sha256 included. Purge checks
  the copy again before deleting.

## Reporting a vulnerability

Open a GitHub issue, or email the maintainer. There is no bug bounty.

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

## Reporting a vulnerability

Please don't open a public issue. Report it by email to
wasylq@protonmail.com or through a GitHub security advisory. There is no bug
bounty.

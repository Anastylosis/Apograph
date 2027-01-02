# Apograph

[![CI](https://github.com/Anastylosis/Apograph/actions/workflows/ci.yml/badge.svg)](https://github.com/Anastylosis/Apograph/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Anastylosis/Apograph)](https://github.com/Anastylosis/Apograph/releases/latest)
[![License](https://img.shields.io/github/license/Anastylosis/Apograph)](LICENSE)

Apograph moves the videos you want to keep from a catch-all media library to a
curated one. It works with [Stash](https://stashapp.cc) and
[Cove](https://yourcove.net), in any combination.

You name the performers and studios that belong in the curated library.
Apograph copies their files over, renames them into a clean folder layout,
carries their metadata across, checks every copy, and only then moves the
originals aside. Run it again whenever the catch-all library has grown: it
brings over what is new.

Files travel straight from one host to the other. Neither library has to be
mounted on the machine running Apograph.

## Features

- **Clean names.** Files are named from their metadata by templates you
  control, safe for Windows and SMB.
- **Metadata comes along.** The destination identifies new scenes on your
  stash-boxes, and the source's metadata fills the gaps. Titles and dates you
  curated by hand win.
- **The best copy stays.** When both libraries have a scene in different
  encodes, the better file is kept. Once you set a quarantine folder on the
  destination, a better source file replaces the curated one, and the scene
  keeps its metadata.
- **Every copy is checked.** A source file leaves the library only after its
  copy matches, by default sha256 included, or when the destination already
  has the scene in a better encode.
- **Nothing disappears at once.** Moved and replaced files stay in a
  quarantine folder until you purge it, and can be restored until then.
- **Interrupted runs can be undone.** Every move of a library file is
  journaled.
- **One list to keep in sync.** `apograph sync` brings over what is new for
  every performer and studio on it.
- **Extras.** Subtitles, previews, photo sets as galleries, and a
  per-performer view made of hard links.

## How it works

```
select -> copy -> place -> metadata -> rename -> verify -> quarantine
```

1. **Select** the scenes of the performers and studios you name, and leave out
   the files the destination already has.
2. **Copy** them with rsync, from the source host to a staging folder on the
   destination host.
3. **Place** each file under its new name. Nothing is ever overwritten.
4. **Metadata**: the destination server scans the files, identifies them, and
   gets what the source knew about them.
5. **Rename** by the final metadata.
6. **Verify** each copy against its original.
7. **Quarantine** the verified originals on the source host.

Weeks later, `apograph quarantine purge` deletes the quarantined files for
good, after checking once more that their copies are still there.

## Requirements

| | |
|---|---|
| Media servers | Stash (tested with v0.32) or Cove (tested with 1.9.0) on each side |
| Hosts holding the files | Linux or another Unix, reachable over SSH with a key, with `rsync`, `sha256sum` and SFTP (part of OpenSSH) |
| Between the hosts | the source host can log in to the destination host over SSH with a key |
| Machine running Apograph | Linux, macOS or Windows, on the same network as the hosts |

Some extras need Stash on the destination
([docs/extras.md](docs/extras.md) has the table).

## Install

**Homebrew** (macOS and Linux)

```sh
brew install anastylosis/tap/apograph
```

**Scoop** (Windows)

```powershell
scoop bucket add anastylosis https://github.com/Anastylosis/packages
scoop install anastylosis/apograph
```

**Arch Linux** (AUR)

```sh
yay -S apograph
```

**Debian and Ubuntu**, from [our repository](https://github.com/Anastylosis/packages),
so that `apt upgrade` updates it

```sh
sudo mkdir -p /etc/apt/keyrings
sudo curl -fsSL https://packages.anastylosis.org/anastylosis.asc -o /etc/apt/keyrings/anastylosis.asc
sudo curl -fsSL https://packages.anastylosis.org/anastylosis.sources -o /etc/apt/sources.list.d/anastylosis.sources
sudo apt update
sudo apt install apograph
```

**Fedora, RHEL, AlmaLinux and Rocky**, from the same repository

```sh
sudo curl -fsSL https://packages.anastylosis.org/anastylosis.repo -o /etc/yum.repos.d/anastylosis.repo
sudo dnf install apograph
```

The `.deb` and `.rpm` files are on the
[releases page](https://github.com/Anastylosis/Apograph/releases) too.

**Other systems**: download the archive for your platform from
[Releases](https://github.com/Anastylosis/Apograph/releases) (Linux, macOS
and Windows, amd64 and arm64) and extract the `apograph` binary.

**Docker**

```sh
docker run --rm -it \
  -v ~/.config/apograph-docker:/config \
  -v ~/.local/state/apograph-docker:/state \
  -v ~/.ssh:/root/.ssh:ro \
  ghcr.io/anastylosis/apograph:latest doctor
```

The image keeps its config and list in `/config/apograph/`, and the journal,
run lock and reports in `/state/apograph/`. Mount both: an interrupted run
can only be undone while its journal exists. The SSH key and `known_hosts`
the config names must be readable inside the container. Run `config init`
the same way to write the first config.

**With Go** (1.26 or newer)

```sh
go install github.com/Anastylosis/Apograph/cmd/apograph@latest
```

The binary is self-contained: no runtime dependencies.

## Quick start

```sh
apograph config init                                       # writes a commented config
$EDITOR ~/.config/apograph/config.yaml
apograph doctor                                            # checks everything a run needs
apograph run --performer "Example Performer"               # dry run: shows what would happen
apograph run --performer "Example Performer" --commit      # does it
```

[Getting started](docs/getting-started.md) goes through this step by step,
with an example config.

After the first run the performer is on your list. From then on:

```sh
apograph sync              # dry run: what is new for everyone on the list
apograph sync --commit
```

To try it without touching the source library, add `--copy`: files are copied
and checked, and the originals stay where they are. A later run without
`--copy` moves those originals to quarantine as well.

## Commands

| Command | What it does |
|---|---|
| `run` | bring over the files of the performers and studios you name |
| `sync` | do the same for everything on the list |
| `list` | show the list; `list add` adds to it |
| `plan` | show how files would be named, without changing anything |
| `replan` | rename files on the destination after their metadata changed |
| `unmatch` | clear a wrong stash-box match on the destination |
| `quarantine` | show the files moved aside; `restore` brings them back for good, `release` lets runs take them again, `purge` deletes old ones |
| `undo` | reverse a run that was interrupted |
| `flatten` | keep only your brands as parent studios on the destination |
| `links` | rebuild the per-performer view |
| `doctor` | check the setup |
| `mcp` | let an AI app use Apograph ([below](#with-an-ai-app)) |
| `config` | `init` writes the default config, `check` validates yours |
| `version` | print the version and check for a newer release |

`apograph <command> --help` lists each command's flags. With `--json`,
commands print machine-readable output and never prompt. (`plan` can write TSV
to a file as well.)

## With an AI app

`apograph mcp` lets an AI app such as Claude Desktop look at your setup, list and
quarantine, and preview every change. It carries one out only if you allow that in the
config, and it sees no names. See [docs/mcp.md](docs/mcp.md).

## Safety

- **Dry runs by default.** `run`, `sync`, `replan`, `undo` and every other
  command that changes a library only shows what it would do until you add
  `--commit`.
- **Nothing is overwritten.** A name that is taken is left alone.
- **Files are set aside, not deleted.** Only `quarantine purge --commit`
  deletes library files, only from quarantine, and only those older than
  `quarantine.days` whose copy, or better encode, is still on the
  destination.
- **Interrupted runs block new ones** until `apograph undo` has reversed them.

## Documentation

- [Getting started](docs/getting-started.md): from install to the first run
- [Configuration](docs/configuration.md): every setting
- [Running](docs/running.md): what a run does, step by step
- [The list and sync](docs/list.md)
- [Naming](docs/naming.md): templates and naming rules
- [Metadata](docs/metadata.md): identifying, copying and reports
- [Duplicate scenes](docs/duplicates.md): when a scene exists in two encodes
- [Moving and quarantine](docs/move.md): verifying, restoring, purging
- [Extras](docs/extras.md): subtitles, previews, photo sets, links
- [For AI apps](docs/mcp.md): use Apograph from Claude Desktop and the like
- [For LLM agents](llm/README.md): a skill so Claude, Codex, Grok or a local model can
  run Apograph for you
- [Troubleshooting](docs/troubleshooting.md): interrupted runs, and what
  doctor's messages mean
- [What stays the same](docs/stability.md): what you can rely on from 1.0 on
- [Security](SECURITY.md): credentials, network use, file safety
- [Contributing](CONTRIBUTING.md): building and testing

## License

Copyright (C) 2026 Wasylq

Licensed under [GPL-3.0-only](LICENSE).

# Configuration

Apograph reads one YAML file: `~/.config/apograph/config.yaml` on Linux,
`~/Library/Application Support/apograph/config.yaml` on macOS, and
`%AppData%\apograph\config.yaml` on Windows.
`--config` names another. `apograph config init` writes it with comments
and prints where. `apograph config check` checks names and values; `apograph
doctor` checks that the setup is complete and works. A setting you leave out
keeps its default. An unknown setting is an error, so a typo can't pass
unnoticed.

- [mode](#mode)
- [source and destination](#source-and-destination)
- [layout](#layout)
- [copy and verify](#copy-and-verify)
- [extras](#extras)
- [quarantine](#quarantine)
- [identify](#identify)
- [same_scene](#same_scene)
- [ignore](#ignore)
- [exclude_files](#exclude_files)
- [mcp](#mcp)
- [Files Apograph keeps](#files-apograph-keeps)

## mode

`move` (the default) quarantines each source file once its copy is verified.
`copy` leaves the source alone. `--move` and `--copy` override it for one run.

## source and destination

Both sides have the same settings, unless noted.

| Setting | Meaning |
|---|---|
| `server.kind` | `stash` or `cove` |
| `server.url` | the server's address, as `http://host:port` |
| `server.api_key` | a Stash API key, or a Cove API token |
| `server.username`, `server.password` | a login instead of a key; faster than a token on Cove. Leave these and the key empty for a server with sign-in off. Such a Cove must trust the address in `server.url` (`security.trustedHosts` in its config): a request from any other makes it turn sign-in on. |
| `ssh.host`, `ssh.port`, `ssh.user` | the host holding the files; the port is 22 by default |
| `ssh.key` | private key, `~/.ssh/id_ed25519` by default. ssh-agent's keys are tried after it. A key with a passphrase works while ssh-agent holds it (not on Windows). The file must exist; `""` uses the agent, then `id_ed25519`, `id_ecdsa` and `id_rsa` in `~/.ssh`. |
| `ssh.known_hosts` | known hosts file, `~/.ssh/known_hosts` by default |
| `ssh.accept_new_host_key` | `true` accepts a host seen for the first time. A changed key is always refused. |
| `ssh.direct` | destination only: the address the source host uses for copies, as `host` or `host:port`, when there is a faster link between the two |
| `paths` | maps the paths the server sees to paths on the host. Every library folder must be covered; map a path to itself if both see the same. |
| `generated` | the server's generated folder on the host; needed on both sides to copy previews |
| `staging` | destination only: the folder copies arrive in, on the filesystem of `layout.dest_root` and outside the folders the server scans |

**Credentials.** Instead of `api_key` or `password`, you can name an
environment variable (`api_key_env`, `password_env`) or a file
(`api_key_file`, `password_file`). If a credential is missing, Apograph asks
for it in a terminal.

## layout

[naming.md](naming.md) explains the rules in full.

| Setting | Default | Meaning |
|---|---|---|
| `dest_root` | | folder the curated library is built under |
| `dated`, `undated` | see naming.md | name templates for scenes with and without a date |
| `unidentified_dir` | `_unidentified` | folder for files that can't be named |
| `brands` | none | studios whose sub-studios nest under them |
| `brand_studios` | none | sub-studios a brand always claims |
| `max_performers` | 3 | performers named in a file name |
| `exclude_genders` | `[MALE]` | performers of these genders are not named, and Apograph doesn't add them to the destination |
| `code_max_len` | 16 | longest studio code put in a name |
| `max_name_bytes` | 180 | longest file name |
| `duplicates_box` | none | stash-box whose durations tell a scene's real copies from wrong matches |
| `duration_tolerance` | 5 | seconds two durations may differ and still count as the same |
| `keep_duplicates` | none | oshashes kept under a proper name whatever their duration |

## copy and verify

| Setting | Default | Meaning |
|---|---|---|
| `copy.streams` | 4 | parallel copies |
| `copy.key` | none | key the source host logs in to the destination with, as a path on the source host; empty uses its own keys |
| `copy.bwlimit` | none | the most all copies together may use, in bytes per second: `80M`, `1.5G` |
| `verify.gentle` | `false` | compute checksums one file at a time at low priority |
| `verify.checksum` | `all` | `all`: a sha256 of every file before it is quarantined. `copied`: only of the files a run copies. `none`: of no file ([move.md](move.md#quick-checks)) |

## extras

[extras.md](extras.md) describes what each one does.

| Setting | Default |
|---|---|
| `subtitles` | `true` |
| `previews` | `true` |
| `generate` | `true` |
| `flatten` | `false`; when on, changes studios across the whole destination server ([details](extras.md#flatten)) |
| `links` | off; set a folder to turn it on |
| `photos.from`, `photos.dir` | off; set both to turn it on |

## quarantine

| Setting | Default | Meaning |
|---|---|---|
| `dir` | | source folder originals move to; needed in move mode |
| `destination_dir` | | destination folder replaced files move to; empty means nothing on the destination is replaced |
| `days` | 14 | how long `quarantine purge` leaves files there; 0 lets it delete everything, today's included |

## identify

| Setting | Meaning |
|---|---|
| `stash_boxes` | stash-boxes the destination tries first, in order, each with an `endpoint` and an `api_key` (or `api_key_env`, `api_key_file`). The key is for Apograph's own duration lookups; the server uses the keys set up in it. |
| `skip_multiple_tag` | tag Stash puts on scenes that match several box scenes |

## same_scene

What happens when the destination already has a scene in another encode
([duplicates.md](duplicates.md)).

| Setting | Default | Meaning |
|---|---|---|
| `mode` | `keep_best` | `keep_best`, `ask` or `keep_both` |
| `keep_source` | none | source files that replace the destination's, by oshash |
| `keep_destination` | none | source files to do without, each as `source oshash: destination oshash` |
| `keep_both` | none | source files to bring over as well, by oshash |

## ignore

What other tools hold in the destination library: a duplicate finder's
quarantine folder inside it, say, whose scenes it tags.

| Setting | Default | Meaning |
|---|---|---|
| `tags` | none | scenes carrying one of these tags, whatever its case |
| `paths` | none | destination host folders: the files below them |

Apograph acts as if the destination didn't have these scenes and files:
- `replan` doesn't plan them back into the layout, and the files it does
  plan are numbered without them, so a ` (2)` goes once the plain name is
  free;
- `links` makes no link to them, and removes those it made;
- a run doesn't compare a source file with them as another encode of its
  scene ([duplicates.md](duplicates.md)), and `purge` doesn't count them as
  the destination's copy.

A source file whose only copy on the destination is one of these is listed as
held: it's neither brought over again nor quarantined.

For [Custodian](https://github.com/Anastylosis/Custodian), whose quarantine
has to be inside a library folder:

```yaml
ignore:
  tags: [_custodian_quarantine]
  paths: [/srv/library/videos/_quarantine]
```

## exclude_files

Oshashes of source files no run touches: they are neither copied nor
quarantined.

## mcp

```yaml
mcp:
  allow: [list, run]
```

What an AI app connected to `apograph mcp` may change, by group: `list`, `run`, `rename`,
`library`, `restore`. Empty, the default, lets it only look. It never purges.
[mcp.md](mcp.md#letting-it-change-things) says what each group allows.

## Files Apograph keeps

| Setting | Default on Linux | Holds |
|---|---|---|
| `list` | `list.yaml` beside the config | the performers and studios `sync` works through |
| `reports` | `~/.local/state/apograph/reports` | one report per run, and what an AI app's change was about to overwrite |
| `journal` | `~/.local/state/apograph/journal` | the journal of the run in progress, which `undo` needs |

A relative `list`, `reports` or `journal` is taken from the config file's
folder.

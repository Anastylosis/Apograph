# Getting started

This page takes you from a fresh install to a first run. You need two media
libraries, each with its own Stash or Cove server:
- the **source**: the catch-all library files are taken from;
- the **destination**: the curated library they go to.

The examples use two hosts, `nas-source` and `nas-curated`.

## 1. Set up SSH

Apograph logs in to both hosts with an SSH key, never a password.

From the machine running Apograph:

```sh
ssh-copy-id media@nas-source.example.test
ssh-copy-id media@nas-curated.example.test
```

Files are copied from host to host, so the source host needs a login to the
destination host too. On the source host, as the same user:

```sh
ssh-keygen -t ed25519                         # if it has no key yet; leave the passphrase empty
ssh-copy-id media@nas-curated.example.test
ssh media@nas-curated.example.test true       # must not ask anything
```

A key with a passphrase works for the first two logins as long as ssh-agent
holds it.

The user needs to read and write the library folders. Both hosts need `rsync`
and `sha256sum`.

## 2. Write the config

```sh
apograph config init
$EDITOR ~/.config/apograph/config.yaml
```

The file lists every setting with its default. These are the ones to fill in
first:

```yaml
source:
  server:
    kind: stash
    url: http://nas-source.example.test:9999
    api_key: "..."
  ssh: {host: nas-source.example.test, user: media}
  paths:
    /data: /share/videos            # path the server sees: path on the host

destination:
  server:
    kind: cove
    url: http://nas-curated.example.test:5073
    username: media
    password: "..."
  ssh: {host: nas-curated.example.test, user: media}
  paths:
    /media: /mnt/tank/media
  staging: /mnt/tank/media/.incoming

layout:
  dest_root: /mnt/tank/media/videos

quarantine:
  dir: /share/.apograph-quarantine
  destination_dir: /mnt/tank/media/.replaced
```

**Paths.** A server in a container sees its files under other paths than its
host does. `paths` maps one to the other. If they are the same on yours, leave
`paths` empty.

**Folders.** Files are moved with hard links, which work only within one
filesystem:

| Folder | Holds | Must be |
|---|---|---|
| `layout.dest_root` | the curated library | inside the destination server's library |
| `destination.staging` | copies on their way in | on the filesystem of `dest_root` |
| `quarantine.dir` | originals moved off the source | on the source library's filesystem, outside the folders its server scans |
| `quarantine.destination_dir` | curated files a better encode replaced | on the filesystem of `dest_root`, outside the folders the destination server scans |

On ZFS and Btrfs, each dataset or subvolume counts as a filesystem of its own.

[configuration.md](configuration.md) describes every setting.

## 3. Check it

```sh
apograph doctor
```

Doctor logs in everywhere, compares one real file on each side with what its
server says, and tests each folder. Fix every `fail` before going on;
[troubleshooting.md](troubleshooting.md) explains the messages. A `warn` tells
you about something a run can live with.

## 4. Look at a dry run

Pick a performer or a studio with only a few files:

```sh
apograph run --performer "Example Performer"
```

This changes nothing. It shows each file with its new name, how much there is
to copy, and which originals would move into quarantine. If you want other
names, change the templates ([naming.md](naming.md)) and look again.

## 5. Run it

```sh
apograph run --performer "Example Performer" --commit
```

When it is done:
- the files are in the curated library, with their metadata;
- the originals are in the source's quarantine;
- the performer is on the list for `apograph sync`;
- a report is waiting, and its path is printed. Check the matches it points
  out.

Then run a clean on the source server, so it forgets the files that moved.

To copy without moving anything on the source, use `--copy`, or set
`mode: copy` in the config.

## 6. Keep it going

```sh
apograph sync                       # what is new for everyone on the list
apograph sync --commit
apograph quarantine                 # what is waiting in quarantine
apograph quarantine purge           # what is old enough to delete
apograph quarantine purge --commit
```

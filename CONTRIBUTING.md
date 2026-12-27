# Contributing

## Tests

- `go test ./...` runs offline.
- `dev/reset.sh` then `dev/test.sh` runs the integration tests against the rig
  (two Stash, two Cove, two SSH hosts; see [dev/README.md](dev/README.md)),
  then `doctor` for each of the four source/destination pairs. CI runs the
  same on every push.
- `golangci-lint run` should report nothing.

Never point a test at a real library: the rig configs keep the list, the
journal and the reports under `dev/_data`.

## Commits

Commit messages are one lowercase line saying what changed. Commits are
signed. Keep host names, paths and personal data out of the code, the tests
and the history: test data uses invented names (Example, Rig).

## Cutting a release

Releases are tagged `vMAJOR.MINOR.PATCH`, signed:

```sh
git tag -s v0.1.0 -m "v0.1.0"
git push origin v0.1.0
```

Pushing the tag runs [release.yml](.github/workflows/release.yml), which
publishes:
- binaries for linux, darwin and windows, with `SHA256SUMS` and a provenance
  attestation;
- `.deb` and `.rpm` packages;
- the AUR package (`packaging/aur/PKGBUILD`);
- the Homebrew formula in `anastylosis/homebrew-tap`
  (`packaging/homebrew/apograph.rb`, a template);
- the image `ghcr.io/anastylosis/apograph`.

The tag's message opens the release notes, its first line as the title.

If `packaging/aur/PKGBUILD` changes, run `packaging/aur/gen-srcinfo.sh` and
commit `.SRCINFO` too; CI checks the two agree.

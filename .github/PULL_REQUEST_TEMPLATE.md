## What

<!-- One or two sentences: what does this change do? -->

## Why

<!-- The problem it solves or the behavior it fixes. Link issues. -->

## Checklist

- [ ] `go test ./...` passes with no network
- [ ] `golangci-lint run` clean
- [ ] A change to files or servers was run on the dev rig (`dev/reset.sh`, `dev/test.sh`)
- [ ] Every new file operation is journaled, and `undo` reverses it
- [ ] Docs updated if behavior changed (README, docs/)

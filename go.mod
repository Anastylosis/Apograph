module github.com/Anastylosis/Apograph

go 1.26.0

require (
	github.com/Anastylosis/cove-go v0.3.0
	github.com/Anastylosis/stash-go v0.12.0
	github.com/pkg/sftp v1.13.13
	github.com/spf13/cobra v1.10.2
	golang.org/x/crypto v0.62.0
	golang.org/x/sys v0.51.0
	golang.org/x/term v0.49.0
	gopkg.in/yaml.v3 v3.0.1
)

require (
	github.com/coder/websocket v1.8.15 // indirect
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/kr/fs v0.1.0 // indirect
	github.com/spf13/pflag v1.0.9 // indirect
	golang.org/x/text v0.45.0 // indirect
)

// Both libraries are on their way to v1.0.0; build against the local trees
// until they are tagged.
replace (
	github.com/Anastylosis/cove-go => ../cove-go
	github.com/Anastylosis/stash-go => ../stash-go
)

package main

import (
	"os"

	"github.com/ziwindlu/fnos-vm-tools/internal/cli"
)

// version and commit are injected at link time by scripts/build.sh and the
// release pipeline:
//
//	go build -ldflags "-X main.version=v0.1.0 -X main.commit=<sha>"
var (
	version = "dev"
	commit  = "unknown"
)

func main() {
	cli.SetBuildInfo(version, commit)
	os.Exit(cli.Execute())
}

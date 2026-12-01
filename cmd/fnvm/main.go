package main

import (
	"os"

	"github.com/ziwindlu/fnos-vm-tools/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}

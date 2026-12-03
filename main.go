// Command hop jumps between git repositories, monorepo packages, and the
// folders that group them, and shows what changed across them.
package main

import (
	"os"

	"github.com/liliumapps/hop/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:]))
}

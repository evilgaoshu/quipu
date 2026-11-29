// Command quipu is the Quipu server and CLI.
package main

import (
	"context"
	"os"

	"github.com/evilgaoshu/quipu/internal/cli"
)

func main() {
	os.Exit(cli.Execute(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

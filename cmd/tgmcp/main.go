// Command tgmcp starts the same stdio server as tg mcp.
package main

import (
	"os"

	"github.com/alyraffauf/tg/cmd/internal/cli"
)

func main() { cli.Main(append([]string{"mcp"}, os.Args[1:]...)) }

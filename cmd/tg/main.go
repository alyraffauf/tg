package main

import (
	"os"

	"github.com/alyraffauf/tg/cmd/internal/cli"
)

func main() { cli.Main(os.Args[1:]) }

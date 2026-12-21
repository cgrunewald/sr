package main

import (
	"os"

	"sr/internal/cli"
	_ "sr/internal/codex" // registers the provider
)

func main() { os.Exit(cli.Main(os.Args[1:])) }

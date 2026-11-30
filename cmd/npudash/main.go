package main

import (
	"os"

	"npu-dashboard/internal/cli"
)

func main() {
	os.Exit(cli.Execute(os.Args[1:]))
}

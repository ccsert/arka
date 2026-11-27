package main

import (
	"os"

	"github.com/ccsert/arka/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}

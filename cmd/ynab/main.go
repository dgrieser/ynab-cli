// Command ynab is a command line for the YNAB API.
package main

import (
	"os"

	"github.com/dgrieser/ynab-cli/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}

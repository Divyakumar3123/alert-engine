// Command alert-engine watches the market for traders' rules and tells each of them once.
package main

import (
	"os"

	"github.com/Divyakumar3123/alert-engine/cmd"
)

func main() {
	if err := cmd.Execute(); err != nil {
		os.Exit(1)
	}
}

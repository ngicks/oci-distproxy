// Command oci-distproxy serves a store as an OCI registry.
package main

import (
	"os"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/cmd/oci-distproxy/commands"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

func main() {
	if code := cli.Main(commands.Execute, os.Stderr); code != 0 {
		os.Exit(code)
	}
}

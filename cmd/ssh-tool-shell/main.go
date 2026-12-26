// ssh-tool-shell is the helper the app puts next to its local shells: under
// the names ssh, scp and sftp on Windows, and as the way from ssh to the app
// (ProxyCommand) everywhere. See internal/shellssh.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"ssh-tool/internal/shellssh/client"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == client.ProxyFlag {
		os.Exit(client.ProxyArgs(os.Args[2:]))
	}
	self, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "ssh-tool:", err)
		os.Exit(1)
	}
	switch name := strings.TrimSuffix(strings.ToLower(filepath.Base(self)), ".exe"); name {
	case "ssh", "scp", "sftp":
		os.Exit(client.Shim(name, filepath.Dir(self)))
	}
	fmt.Fprintln(os.Stderr, "This program belongs to ssh-tool and is started by it.")
	os.Exit(2)
}

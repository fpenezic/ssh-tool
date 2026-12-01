//go:build !((linux && !android) || windows)

package main

import "fmt"

// runInstallCLI: macOS installs by dragging the bundle, Android from the
// APK; there is no per-user install to run.
func runInstallCLI(args []string) int {
	fmt.Println("ssh-tool: --install / --uninstall are for Windows and Linux")
	return 2
}

func refreshInstalledAppEntry() {}

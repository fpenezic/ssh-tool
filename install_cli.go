//go:build (linux && !android) || windows

package main

import (
	"fmt"
	"os"
)

// Unattended install for managed deployment (Intune, SCCM, a login
// script): the same per-user install as the in-app "Add to the Start
// Menu" offer, with no window and an exit code a deployment tool can
// read.
//
//	ssh-tool --install [--no-url-handler]
//	ssh-tool --uninstall
//
// --install copies this binary into the per-user program directory
// (%LOCALAPPDATA%\Programs\ssh-tool on Windows, ~/.local/bin on Linux),
// adds the Start Menu / applications-menu entry and, on Windows, the
// ssh-tool:// link handler (catalog "Open in ssh-tool" links; skipped
// with --no-url-handler) and an "Installed apps" entry whose version a
// deployment tool can detect. Running it again with a newer binary
// upgrades in place. --uninstall removes all of that and never touches
// the user's data (store, vault, settings).
//
// Exit codes: 0 done, 1 failed (the message says why), 2 unknown usage.
// Both run before the single-instance hand-off in main: they are not an
// app launch and must not hand their argv to a running instance.
func runInstallCLI(args []string) int {
	attachParentConsole()
	if len(args) == 0 {
		return 2
	}
	links := true
	for _, a := range args[1:] {
		switch a {
		case "--no-url-handler":
			links = false
			keepURLHandler = true
		case "--quiet", "/quiet", "/S":
			// Accepted for deployment tools that add them; there is
			// nothing to ask either way.
		default:
			fmt.Fprintf(os.Stderr, "ssh-tool: unknown option %q\n", a)
			return 2
		}
	}
	switch args[0] {
	case "--install":
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintf(os.Stderr, "ssh-tool: locate this binary: %v\n", err)
			return 1
		}
		target, err := installFrom(exe)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ssh-tool: install: %v\n", err)
			return 1
		}
		if err := installCLIExtras(target, links); err != nil {
			fmt.Fprintf(os.Stderr, "ssh-tool: installed to %s, but %v\n", target, err)
			return 1
		}
		fmt.Printf("ssh-tool %s installed to %s\n", appVersion, target)
		return 0
	case "--uninstall":
		removed, err := (&App{}).UninstallUserPrefix()
		if err != nil {
			fmt.Fprintf(os.Stderr, "ssh-tool: uninstall: %v\n", err)
			return 1
		}
		afterUninstall()
		if removed {
			fmt.Println("ssh-tool uninstalled (your connections, vault and settings are kept)")
		} else {
			fmt.Println("ssh-tool was not installed for this user")
		}
		return 0
	}
	return 2
}

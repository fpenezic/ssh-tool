//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// The "Installed apps" (Apps & features) entry of a per-user install,
// under HKCU so no administrator rights are needed. It lets the user
// uninstall from Windows' own list, and a deployment tool (Intune) detect
// the install and its version (DisplayVersion) from the registry.
const installedAppKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\ssh-tool`

// installedVersion is appVersion without the tag's "v": what Windows and
// version comparisons expect ("1.4.0").
func installedVersion() string { return strings.TrimPrefix(appVersion, "v") }

func writeInstalledAppEntry(target string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, installedAppKey, registry.ALL_ACCESS)
	if err != nil {
		return fmt.Errorf("create the Installed apps entry: %w", err)
	}
	defer k.Close()
	uninstall := fmt.Sprintf(`"%s" --uninstall`, target)
	for name, v := range map[string]string{
		"DisplayName":          "ssh-tool",
		"DisplayVersion":       installedVersion(),
		"Publisher":            "sshtool.app",
		"DisplayIcon":          target + ",0",
		"InstallLocation":      filepath.Dir(target),
		"UninstallString":      uninstall,
		"QuietUninstallString": uninstall,
		"URLInfoAbout":         "https://sshtool.app",
	} {
		if err := k.SetStringValue(name, v); err != nil {
			return fmt.Errorf("set %s: %w", name, err)
		}
	}
	_ = k.SetDWordValue("NoModify", 1)
	_ = k.SetDWordValue("NoRepair", 1)
	if fi, err := os.Stat(target); err == nil {
		_ = k.SetDWordValue("EstimatedSize", uint32(fi.Size()/1024))
	}
	return nil
}

// removeInstalledAppEntry: an absent entry is no failure.
func removeInstalledAppEntry() error {
	err := registry.DeleteKey(registry.CURRENT_USER, installedAppKey)
	if err == nil || errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	return fmt.Errorf("remove the Installed apps entry: %w", err)
}

// refreshInstalledAppEntry keeps DisplayVersion right after the in-app
// updater replaced the installed exe: a deployment tool that detects by
// version would otherwise see the old one and install it again. Only the
// copy the entry points at updates it.
func refreshInstalledAppEntry() {
	k, err := registry.OpenKey(registry.CURRENT_USER, installedAppKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	loc, _, err := k.GetStringValue("InstallLocation")
	if err != nil {
		return
	}
	exe, err := os.Executable()
	if err != nil || !strings.EqualFold(filepath.Clean(filepath.Dir(exe)), filepath.Clean(loc)) {
		return
	}
	if v, _, _ := k.GetStringValue("DisplayVersion"); v != installedVersion() && !isDevBuild() {
		_ = k.SetStringValue("DisplayVersion", installedVersion())
	}
}

// installCLIExtras: what a managed install must have, as failures
// (installFrom only logs them for the in-app offer). The Installed apps
// entry is the deployment tool's detection rule, so it is written again
// and its error returned; the ssh-tool:// handler for catalog links
// unless --no-url-handler.
func installCLIExtras(target string, links bool) error {
	if err := writeInstalledAppEntry(target); err != nil {
		return err
	}
	if !links {
		return nil
	}
	if err := registerURLSchemeAt(target); err != nil {
		return fmt.Errorf("the ssh-tool:// link handler failed: %w", err)
	}
	return nil
}

// removeIntegrationsFor drops the ssh-tool:// handler and the Explorer
// menu when they launch the copy being removed; ones that point at
// another copy are someone else's and stay.
func removeIntegrationsFor(target string) {
	if t := urlSchemeTarget(); t != "" && strings.EqualFold(filepath.Clean(t), filepath.Clean(target)) {
		for _, sub := range []string{`\shell\open\command`, `\shell\open`, `\shell`, `\DefaultIcon`, ``} {
			_ = registry.DeleteKey(registry.CURRENT_USER, `Software\Classes\ssh-tool`+sub)
		}
	}
	if t := explorerMenuTarget(); t != "" && strings.EqualFold(filepath.Clean(t), filepath.Clean(target)) {
		_ = unregisterExplorerMenu()
	}
}

// afterUninstall: "Uninstall" in Installed apps runs the installed exe
// itself, which Windows will not delete while it runs; UninstallUserPrefix
// renamed it aside. A hidden cmd deletes it and the directory once this
// process has exited.
func afterUninstall() {
	dir := userProgramDir()
	if dir == "" {
		return
	}
	old := filepath.Join(dir, "ssh-tool.exe.old")
	if _, err := os.Stat(old); err != nil {
		return
	}
	cmd := exec.Command("cmd.exe", "/c", fmt.Sprintf(`ping -n 3 127.0.0.1 >nul & del /f /q "%s" & rmdir "%s"`, old, dir))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW | windows.DETACHED_PROCESS}
	_ = cmd.Start()
}

// attachParentConsole: the exe is a GUI program, so a run from cmd or
// PowerShell prints nothing unless it joins the console it was started
// from. Output already redirected (a deployment tool's pipe or file)
// is left as it is.
func attachParentConsole() {
	if h, err := windows.GetStdHandle(windows.STD_OUTPUT_HANDLE); err == nil && h != 0 && h != windows.InvalidHandle {
		return
	}
	attach := windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole")
	const attachParentProcess = ^uintptr(0) // ATTACH_PARENT_PROCESS (DWORD -1)
	if r, _, _ := attach.Call(attachParentProcess); r == 0 {
		return
	}
	if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout = f
		os.Stderr = f
	}
}

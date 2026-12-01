//go:build windows

package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// InstallState describes how the running .exe is installed, so the UI
// can offer to finish the job. The Linux file of the same name carries
// the full commentary; this is the Windows half.
//
// Windows has no ~/.local/bin convention and no package manager to
// defer to, so the states are simpler:
//
//   - "user": the exe lives in the per-user program directory
//     (%LOCALAPPDATA%\Programs\ssh-tool) and has a Start Menu shortcut.
//   - "loose": it is running from Downloads, the Desktop, a USB stick.
//     Works, but it is not in the Start Menu, so there is nothing to
//     pin and nothing to search for.
//
// There is deliberately no "package" state: nothing here is owned by a
// package manager, so the in-app updater stays in charge throughout.
type InstallState struct {
	Kind             string `json:"kind"`
	ExePath          string `json:"exe_path"`
	TargetPath       string `json:"target_path"`
	CanOffer         bool   `json:"can_offer"`
	DesktopEntry     bool   `json:"desktop_entry"`
	InstalledVersion string `json:"installed_version"`
	Replaces         bool   `json:"replaces"`
}

// userProgramDir is where a per-user install belongs on Windows.
// %LOCALAPPDATA%\Programs is what modern installers use when they do not
// ask for admin, and the user owns it - which keeps the in-app updater
// working, unlike Program Files.
func userProgramDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return ""
	}
	return filepath.Join(base, "Programs", "ssh-tool")
}

// startMenuShortcutPath is the per-user Start Menu entry.
func startMenuShortcutPath() string {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		return ""
	}
	return filepath.Join(appData, "Microsoft", "Windows", "Start Menu",
		"Programs", "ssh-tool.lnk")
}

func (a *App) GetInstallState() InstallState {
	exePath, err := os.Executable()
	if err != nil {
		return InstallState{Kind: "loose"}
	}
	return installStateFor(exePath)
}

// installStateFor is GetInstallState with the executable path injected,
// so tests can describe a layout instead of being run from one.
func installStateFor(exePath string) InstallState {
	st := InstallState{Kind: "loose"}

	// A development build reports where it is and what is installed, but
	// never offers to REPLACE an existing install: copying a build from
	// the author's own tree over the copy they use daily is one mis-click
	// from losing it. Installing when nothing is there is harmless and
	// stays available - refusing it outright left a dev build with no way
	// to re-create an entry it had just removed.
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}
	st.ExePath = exePath

	if lnk := startMenuShortcutPath(); lnk != "" {
		if _, err := os.Stat(lnk); err == nil {
			st.DesktopEntry = true
		}
	}

	progDir := userProgramDir()
	if progDir == "" {
		return st
	}
	target := filepath.Join(progDir, "ssh-tool.exe")

	// Already installed: the only thing that could still be missing is
	// the Start Menu shortcut.
	if strings.EqualFold(filepath.Clean(exePath), filepath.Clean(target)) {
		st.Kind = "user"
		st.TargetPath = exePath
		st.CanOffer = !st.DesktopEntry
		return st
	}

	st.TargetPath = target
	st.CanOffer = true
	if fi, err := os.Stat(target); err == nil && !fi.IsDir() {
		st.Replaces = true
		st.InstalledVersion = binaryVersion(target)
		// See the Linux twin: refuse to overwrite, not to create.
		if isDevBuild() {
			st.CanOffer = false
		}
	}
	return st
}

// binaryVersion asks another ssh-tool.exe what version it is. See the
// Linux twin for why this is a flag rather than a scan of the file.
func binaryVersion(path string) string {
	return runPrintVersion(path)
}

// InstallToUserPrefix copies the running exe into the per-user program
// directory and creates a Start Menu shortcut. No admin, and the exe
// stays user-owned so in-app updates keep working.
func (a *App) InstallToUserPrefix() (string, error) {
	exePath, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locate the running binary: %w", err)
	}
	return installFrom(exePath)
}

func installFrom(exePath string) (string, error) {
	// See the Linux twin: refuse only the replace, not a first install.
	if st := installStateFor(exePath); st.Replaces && isDevBuild() {
		return "", fmt.Errorf("this is a development build (%s); it will not replace the installed copy", appVersion)
	}
	progDir := userProgramDir()
	if progDir == "" {
		return "", fmt.Errorf("cannot locate %%LOCALAPPDATA%%")
	}
	if err := os.MkdirAll(progDir, 0o755); err != nil {
		return "", fmt.Errorf("create %s: %w", progDir, err)
	}
	target := filepath.Join(progDir, "ssh-tool.exe")

	if !strings.EqualFold(filepath.Clean(exePath), filepath.Clean(target)) {
		if err := copyExecutable(exePath, target); err != nil {
			return "", err
		}
	}
	reRegisterMovedIntegrations(target)
	if err := writeInstalledAppEntry(target); err != nil {
		// Not fatal: the app runs and updates without it; only the
		// Installed apps list and version detection miss it.
		log.Printf("install: %v", err)
	}
	if err := createStartMenuShortcut(target); err != nil {
		// The copy succeeded; report the shortcut failure without
		// pretending the whole thing failed.
		return target, fmt.Errorf("installed to %s, but the Start Menu shortcut failed: %w", target, err)
	}
	return target, nil
}

// copyExecutable writes src to dst via a temp file in the destination
// directory, so a failure part-way through cannot leave a truncated exe
// where a working one used to be.
//
// Unlike Unix, Windows will not let us replace a RUNNING exe - but this
// only ever writes to the install target, and the running process is the
// one being copied FROM, so the case does not arise. A stale target from
// a previous run is replaced by renaming it aside first.
func copyExecutable(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return fmt.Errorf("read %s: %w", src, err)
	}
	tmp := dst + ".new"
	if err := os.WriteFile(tmp, data, 0o755); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	// Rename over an existing file fails on Windows, so move the old one
	// out of the way first. It is deleted on the next install if the
	// file is no longer locked.
	if _, err := os.Stat(dst); err == nil {
		old := dst + ".old"
		_ = os.Remove(old)
		if err := os.Rename(dst, old); err != nil {
			os.Remove(tmp)
			return fmt.Errorf("replace %s (is it running?): %w", dst, err)
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("install to %s: %w", dst, err)
	}
	return nil
}

// UninstallUserPrefix removes the Start Menu shortcut and the copy in
// %LOCALAPPDATA%\Programs\ssh-tool.
//
// It does NOT touch the database, the vault or any other user data.
//
// Unlike Unix, Windows refuses to delete a running exe. When that is the
// file being removed, the shortcut still goes and the exe is renamed
// aside as .old so the directory is not left looking installed - the
// next install cleans it up, and a stale .old is harmless.
//
// Returns false when there was nothing to remove.
func (a *App) UninstallUserPrefix() (bool, error) {
	progDir := userProgramDir()
	if progDir == "" {
		return false, fmt.Errorf("cannot locate %%LOCALAPPDATA%%")
	}
	exe := filepath.Join(progDir, "ssh-tool.exe")

	removed := false
	var firstErr error
	// The exe is gone (or renamed aside): only then the registrations go,
	// so a failed uninstall keeps its Installed apps entry to retry from.
	exeGone := false

	if lnk := startMenuShortcutPath(); lnk != "" {
		err := os.Remove(lnk)
		switch {
		case err == nil:
			removed = true
		case os.IsNotExist(err):
		default:
			firstErr = fmt.Errorf("remove %s: %w", lnk, err)
		}
	}

	if err := os.Remove(exe); err == nil {
		removed, exeGone = true, true
		// Leave no empty directory behind; ignore failure, it only
		// means something else is in there.
		_ = os.Remove(progDir)
	} else if os.IsNotExist(err) {
		exeGone = true
	} else {
		// Almost certainly "in use": this is the running exe. Move it
		// aside so the install no longer looks present.
		old := exe + ".old"
		_ = os.Remove(old)
		if rErr := os.Rename(exe, old); rErr == nil {
			removed, exeGone = true, true
		} else if firstErr == nil {
			firstErr = fmt.Errorf("remove %s (is it running?): %w", exe, err)
		}
	}

	if exeGone {
		// The link handler / Explorer menu when they launch this copy,
		// and the Installed apps entry.
		removeIntegrationsFor(exe)
		if err := removeInstalledAppEntry(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return removed, firstErr
}

// RelaunchFromInstall restarts the app from the freshly installed copy.
func (a *App) RelaunchFromInstall(path string) error {
	if path == "" {
		return fmt.Errorf("no installed path to restart from")
	}
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("installed binary is missing: %w", err)
	}
	return a.relaunchAs(path)
}

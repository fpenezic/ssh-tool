//go:build android || ios

package main

import "ssh-tool/internal/local"

// There is no local shell on a phone; app.go is shared.
type shellSSHState struct{}

func (a *App) spawnShell(_ string, req local.SpawnRequest) (*local.Session, func(), error) {
	s, err := local.Spawn(req)
	return s, func() {}, err
}
func (a *App) shellSSHClose()          {}
func (a *App) shellSSHSettingChanged() {}

// ShellSSHOffer and ShellSSHName: see app_shellssh.go.
func (a *App) ShellSSHOffer() bool                 { return false }
func (a *App) ShellSSHName(string) (string, error) { return "", nil }

func (a *App) shellSSHRenew() {}

package main

import "strconv"

// KnownHostInfo is an accepted host key as Settings lists it. Host, port and
// fingerprint are what KnownHostsForget takes.
type KnownHostInfo struct {
	Hostname    string `json:"hostname"`
	Port        int    `json:"port"`
	KeyType     string `json:"key_type"`
	Fingerprint string `json:"fingerprint"`
	AddedAt     int64  `json:"added_at"` // unix seconds
}

// KnownHostsList gives the host keys the user accepted with "remember".
func (a *App) KnownHostsList() ([]KnownHostInfo, error) {
	list, err := a.db.ListKnownHosts()
	if err != nil {
		return nil, err
	}
	out := make([]KnownHostInfo, 0, len(list))
	for _, h := range list {
		out = append(out, KnownHostInfo{Hostname: h.Hostname, Port: h.Port, KeyType: h.KeyType, Fingerprint: h.Fingerprint, AddedAt: h.AddedAt})
	}
	return out, nil
}

// KnownHostsForget removes accepted keys, so that the next connect to those
// servers asks again, also through a shared bastion or a connection kept for
// the local shell. Sessions that are open stay open. A key that was replaced
// since it was listed is left alone; the count says how many went.
func (a *App) KnownHostsForget(hosts []KnownHostInfo) (int, error) {
	gone := 0
	defer func() {
		if gone > 0 {
			a.shellSSHRenew()
		}
	}()
	for _, h := range hosts {
		ok, err := a.db.DeleteKnownHost(h.Hostname, h.Port, h.Fingerprint)
		if err != nil {
			return gone, err
		}
		if !ok {
			continue
		}
		gone++
		if a.jumpPool != nil {
			a.jumpPool.retireHost(h.Hostname, h.Port)
		}
		a.recordAudit("host_key.forget", h.Hostname, map[string]string{
			"host": h.Hostname, "port": strconv.Itoa(h.Port), "fingerprint": h.Fingerprint,
		})
	}
	return gone, nil
}

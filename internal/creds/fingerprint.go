package creds

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash"
	"os"
	"sort"
	"strconv"
	"strings"
)

// SyncFingerprint is the vault's part of the profile-sync change signal:
// per kind of account (the name up to its first ":"), how many there are
// and a hash of their sealed entries. Accounts that stay on this machine
// (isFingerprintLocalAccount: catalog refresh tokens, which rotate on
// every refresh, and the KeePass / Bitwarden secrets) are left out, so they
// never make a push. Read from the file, so it works while locked; a
// missing or unreadable file gives "none". Names of kinds only, never
// account ids or content.
func SyncFingerprint(path string) string { return fileFingerprint(path, isFingerprintLocalAccount) }

// SharedFingerprint is SyncFingerprint without any account that belongs to this
// machine: what a pulled vault replaces. The change signal counts some of them
// (see isFingerprintLocalAccount), as a sign-in that is renewed by itself.
func SharedFingerprint(path string) string { return fileFingerprint(path, isVaultMachineLocalAccount) }

func fileFingerprint(path string, skip func(string) bool) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "none"
	}
	var f vaultFile
	if json.Unmarshal(raw, &f) != nil {
		return "none"
	}
	return fingerprintWithout(f.Entries, skip)
}

func fingerprintOf(entries map[string]vaultItem) string {
	return fingerprintWithout(entries, isFingerprintLocalAccount)
}

func fingerprintWithout(entries map[string]vaultItem, skip func(string) bool) string {
	accts := make([]string, 0, len(entries))
	for a := range entries {
		if a == sentinelKey || skip(a) {
			continue
		}
		accts = append(accts, a)
	}
	sort.Strings(accts)
	counts := map[string]int{}
	sums := map[string]hash.Hash{}
	var order []string
	for _, a := range accts {
		k := a
		if i := strings.IndexByte(a, ':'); i >= 0 {
			k = a[:i]
		}
		if sums[k] == nil {
			sums[k] = sha256.New()
			order = append(order, k)
		}
		counts[k]++
		it := entries[a]
		sums[k].Write([]byte(a + "\x00" + it.NonceB64 + "\x00" + it.CTB64 + "\x00"))
	}
	sort.Strings(order)
	parts := make([]string, 0, len(order))
	for _, k := range order {
		parts = append(parts, k+":"+strconv.Itoa(counts[k])+":"+hex.EncodeToString(sums[k].Sum(nil))[:12])
	}
	if len(parts) == 0 {
		return "empty"
	}
	return strings.Join(parts, ",")
}

// SyncFingerprintKinds splits a SyncFingerprint value into kind -> value,
// for naming the kinds that changed.
func SyncFingerprintKinds(v string) map[string]string {
	out := map[string]string{}
	for _, p := range strings.Split(v, ",") {
		if i := strings.IndexByte(p, ':'); i > 0 {
			out[p[:i]] = p[i+1:]
		}
	}
	return out
}

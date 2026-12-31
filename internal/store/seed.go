package store

// A fresh store starts with an empty tree: no default folders. The empty
// tree points at what comes first (a connection, an import, a catalog),
// and a catalog user had Personal / Work / Imported as clutter next to it.

// SeedDefaultSnippets populates a small set of general diagnostic snippets on a
// fresh store so the snippet palette (Ctrl+Shift+P) isn't empty on first run.
// No-op if any snippet already exists, so it never re-adds after the user has
// cleaned them out. A couple use ${var} placeholders to surface that feature.
func (d *DB) SeedDefaultSnippets() error {
	existing, err := d.ListSnippets(nil)
	if err != nil {
		return err
	}
	if len(existing) > 0 {
		return nil
	}
	for _, s := range DefaultSnippets() {
		if _, err := d.CreateSnippet(s); err != nil {
			return err
		}
	}
	return nil
}

// DefaultSnippets is the starter snippet set. Shared by the fresh-store seed
// and the in-app "Load default snippets" action. Kept to commands worth a saved
// snippet - non-trivial invocations or ones showing the ${var} feature (skip
// trivia like df -h / free -h / top).
func DefaultSnippets() []SnippetInput {
	return []SnippetInput{
		{Name: "Listening ports", Body: "ss -tlnp", Tags: []string{"diag", "network"}},
		{Name: "Service status", Body: "systemctl status ${svc}", Tags: []string{"diag", "systemd"}},
		{Name: "Service logs", Body: `journalctl -u ${svc} --since "${since:1 hour ago}" --no-pager`, Tags: []string{"diag", "logs"}},
		{Name: "Tail a log", Body: "tail -f ${path:/var/log/syslog}", Tags: []string{"diag", "logs"}},
		{Name: "Kernel messages", Body: "dmesg -T | tail -40", Tags: []string{"diag", "kernel"}},
		{Name: "Top by memory", Body: "ps aux --sort=-%mem | head -12", Tags: []string{"diag", "memory"}},
		{Name: "Compose up", Body: "docker compose up -d", Tags: []string{"docker", "compose"}},
		{Name: "Compose pull + up", Body: "docker compose pull && docker compose up -d", Tags: []string{"docker", "compose"}},
		{Name: "Compose logs", Body: "docker compose logs -f --tail=100 ${service}", Tags: []string{"docker", "compose", "logs"}},
		{Name: "Docker containers", Body: "docker ps -a", Tags: []string{"docker"}},
		{Name: "Docker disk usage", Body: "docker system df", Tags: []string{"docker", "disk"}},
	}
}

// shippedBefore are defaults as they once were, with the shell's ":-" where a
// placeholder takes ":", and what replaces them.
var shippedBefore = map[string]string{
	"Tail a log\x00tail -f ${path:-/var/log/syslog}":                       "tail -f ${path:/var/log/syslog}",
	"Service logs\x00journalctl -u ${svc} --since ${since:-1h} --no-pager": `journalctl -u ${svc} --since "${since:1 hour ago}" --no-pager`,
}

// LoadDefaultSnippets adds any default snippets not already present (matched by
// name + body, so re-running or partial overlap doesn't duplicate). Returns how
// many were newly added. This is the in-app "Load default snippets" action for
// existing installs the fresh-store seed never touched.
func (d *DB) LoadDefaultSnippets() (int, error) {
	existing, err := d.ListSnippets(nil)
	if err != nil {
		return 0, err
	}
	have := make(map[string]struct{}, len(existing))
	for _, s := range existing {
		if body := shippedBefore[s.Name+"\x00"+s.Body]; body != "" {
			if _, err := d.conn.Exec(`UPDATE snippets SET body = ?, updated_at = ? WHERE id = ? AND body = ?`, body, now(), s.ID, s.Body); err != nil {
				return 0, err
			}
			s.Body = body
		}
		have[s.Name+"\x00"+s.Body] = struct{}{}
	}
	added := 0
	for _, s := range DefaultSnippets() {
		if _, dup := have[s.Name+"\x00"+s.Body]; dup {
			continue
		}
		if _, err := d.CreateSnippet(s); err != nil {
			return added, err
		}
		added++
	}
	return added, nil
}

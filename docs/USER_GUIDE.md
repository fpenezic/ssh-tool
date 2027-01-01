# ssh-tool - User Guide

A cross-platform SSH connection manager. Tree of connections with
folder-level inherited settings, encrypted credential vault, multi-tab
terminal with split panes, SFTP browser, port forwards (including
SOCKS5 with isolated-browser launcher), opkssh certificate auth,
dynamic inventory from Proxmox VE, Hetzner Cloud, DigitalOcean,
Linode, Vultr, Scaleway, and AWS EC2.

This guide describes the features that exist in the application today.
Anything not listed here is either planned (see `TODO.md`) or not
implemented.

---

## Table of contents

1. [First launch - vault setup](#first-launch)
2. [Layout overview](#layout-overview)
3. [Connections tree](#connections-tree)
4. [Credentials](#credentials)
5. [Terminal sessions](#terminal-sessions)
6. [SFTP file browser](#sftp-file-browser)
6b. [VNC console](#vnc-console)
6c. [Kafka](#kafka)
6d. [Databases](#databases)
7. [Port forwards](#port-forwards)
7b. [Network profiles (WireGuard / NetBird / Tailscale / OpenConnect / OpenVPN / Check Point)](#network-profiles)
8. [Broadcast input (multi-session)](#broadcast-input)
9. [Multi-window: detach + redock](#multi-window)
10. [Workspaces](#workspaces)
10b. [Dynamic inventory (Proxmox / Hetzner / DO / Linode / Vultr / Scaleway / EC2 / Ansible)](#dynamic-inventory)
10c. [Shared catalogs](#shared-catalogs)
11. [Quick palette (Ctrl+K)](#quick-palette)
12. [Snippets (Ctrl+Shift+P)](#snippets)
13. [Live tcpdump panel](#tcpdump)
13a. [Live log tail](#logtail)
14. [HTTP / SOAP request tool](#http-tool)
15. [Connect feedback](#connect-feedback)
16. [Color tags and visual cues](#color-tags)
17. [Custom icons](#custom-icons)
18. [Import / Export](#import-export)
19. [Settings](#settings)
20. [Logs](#logs)
21. [Keyboard shortcuts](#keyboard-shortcuts)
22. [Android / mobile](#android-mobile)
23. [How-to: step-by-step recipes](#how-to)

---

<a id="first-launch"></a>
## 1. First launch - vault setup

Windows, Linux and Android have release downloads. macOS has none (it
would need an Apple Developer ID): there `scripts/macos-build.sh` builds
and installs the app and the VPN plugins you pick after a few
questions - see [docs/macos.md](https://github.com/fpenezic/ssh-tool/blob/main/docs/macos.md).

On first launch the app shows a **vault gate**. The vault stores
credential secrets (passwords, private keys, opkssh material)
encrypted on disk with:

- **Argon2id** key derivation (interactive-grade parameters:
  m=19MiB, t=2, p=1)
- **XChaCha20-Poly1305** authenticated encryption

Two paths:

- **Set master passphrase** (first run) - you choose the passphrase
  that protects the vault.
- **Unlock vault** (subsequent runs) - type the same passphrase.

After the vault, the tree is empty and offers three ways to start: **New connection**, **Import from another tool** (Settings -> Import) and **Connect a team catalog** (Settings -> Catalogs, see [Shared catalogs](#shared-catalogs)).

Optional: **Remember on this machine** sets up the auto-unlock sidecar: a machine-bound file next to the vault (sealed with DPAPI on Windows, keyed to the machine id elsewhere; no OS keychain is used). The next launch skips the prompt.

Only one ssh-tool runs on a profile at a time. Starting it again brings the window of the running one to the front. While the running one is quitting (its last profile sync can take a while), the second start waits for it and then opens, for up to two minutes. When the running one does not answer (it hangs), the second start waits up to 20 seconds, says so and exits.

The vault file lives outside the SQLite DB so the encrypted secrets
don't share blast radius with the connection tree.

**Auto-lock**: Settings > Vault: "Auto-lock after idle (minutes)"
re-locks the vault and re-prompts at the VaultGate after the
specified idle period. 0 (default) disables. Open terminal sessions
and port forwards keep running across a lock - only the credential
tree is re-protected.

---

<a id="layout-overview"></a>
## 2. Layout overview

The main window has a top tab bar with four sections:

- **Connections** - folder tree on the left, connection editor on the
  right. With nothing selected the right side shows the home pane
  (see section 3, Home pane); the **Home** button in the tree header, **Esc**
  in the tree or a click on empty tree space goes back to it.
- **Credentials** - credential folder tree on the left, credential
  editor on the right.
- **Settings** - side-nav with grouped settings panels.
- **Terminal** - visible only while at least one session is open.
  Shows tab bar + pane tree.

On the right edge of the top tab bar:

- **Local shell** button (labelled `Local: <shell>`) - opens the default local shell as a tab (Settings > Shells). Its chevron opens any other local shell one-off, sets the default for a plain click, and has **External OS terminal**: a fresh terminal window outside the app (Windows Terminal / PowerShell / cmd / WSL per Settings > Shells > External terminal on Windows; Terminal.app on macOS; `$TERMINAL` or a fallback list on Linux).
- **Search** button (`Ctrl+K`) - opens the quick palette.

The sidebar (left column) of Connections and Credentials views is
**resizable** via the drag handle between sidebar and detail. Width
persists across launches.

The **OS window and taskbar title** reflect what you're looking at:
the active terminal tab's name (e.g. `myhost - ssh-tool`), or the
section name on the Connections / Credentials / Settings views. Handy
when several windows are open or you're alt-tabbing.

The **window remembers its geometry** across runs: size, position,
which monitor (in a multi-display setup) and whether it was maximised.
Relaunching reopens it where you left it.

A **status bar** along the bottom (22 px) surfaces, from left to
right:

- **Workspaces** dropdown - recent workspaces + Save current as... +
  Manage...
- Live session count (clickable, jumps to Terminal). Coloured
  yellow if any are in error.
- **Active tunnels** indicator (green cable + count) when at
  least one port-forward is listening anywhere in the app.
  Hidden at zero.
- Broadcast indicator when a group is active (with member count).
- Focused connection name + host (Terminal view only).
- **Server status** readout (load / memory / disk / users) for the
  focused SSH session, when that optional feature is enabled in
  Settings. Click it for a **System status** popup: CPU load against
  core count, memory + swap, every real filesystem (pseudo/temp
  mounts like tmpfs and /boot/efi are hidden), uptime, kernel, and
  the logged-in users by name. A refresh button re-probes on demand.
  It reads the remote host of the focused session over a read-only
  side channel - the same probe the readout uses.
  - Values turn yellow, then red, near their limit (load per core,
    memory, disk). The disk figure is the **fullest** filesystem, not
    only `/`; inode use speaks up the same way when it runs out first.
  - **More** under a filesystem shows inode use and *Find largest
    directories* (`du -x`, two levels, only on click, capped at 20 s).
  - **Processes** tab: the top 5, 10 or 20 by CPU or memory; the row menu copies the PID or command line, or sends SIGTERM / SIGKILL after a confirmation. BusyBox systems (Alpine, for example) are read with their own `top`.
  - **Services** tab: failed, running or all units. Open one for its
    last journal lines, restart / stop / start, a log tail on it, or
    `systemctl status` typed into the terminal (you press Enter).
  - Actions that need root run as the login user first, then through
    `sudo -n`, then with the connection's stored password; only if all
    of that fails does the app ask for a sudo password.
  - A red **N failed** chip appears next to the readout when a systemd
    unit has failed; it opens the Services tab. A failed unit there has
    *Ignore on* this host or one of its folders (a folder covers every
    host below it, dynamic inventory hosts too): it stays listed
    (greyed, "ignored") but stops counting toward the chip. *Warn about failed
    systemd units* in Settings turns the chip off everywhere.
  - **Local shells** show the machine they run on: WSL its distro,
    PowerShell / cmd read Windows (CPU as a busy percentage), Linux and
    macOS the machine itself. WSL and Linux shells also get read-only
    Processes and Services tabs (no kill / restart; ignore per distro).
- Update-available pill when a newer release is published. Settings ->
  Updates -> *Channel*: *Stable* (default) offers releases only;
  *Release candidates* also offers the test builds of the next release
  (`vX.Y.Z-rcN`), with that release's changelog in the update dialog, and
  moves on to the release itself when it ships. Leaving the channel keeps
  an installed candidate until a release overtakes it - there is no
  downgrade.
- **Port forwards** - a click on their count (or on **Tunnels**, with tunnel-only connections around) lists every active one: its address, the whole way it takes (VPN, jump hosts, connection), traffic, **Open URL...** and Stop.
- A log tail segment shows while any log tail runs (open, minimised or in
  its own window), the way captures do: click it to open the tail, or
  pick one when several run.
- Right-click the status bar to pick which items it shows; warnings
  (locked vault, issues, updates, sharing, VPN) always show.
- Version pill on the right - click to jump to Settings > About.

Toast notifications appear in the bottom-right corner for
non-blocking confirmations (saves, errors). Click a toast to
dismiss early, otherwise they auto-dismiss after a couple of
seconds.

---

<a id="connections-tree"></a>
## 3. Connections tree

### Structure

- Folders form a tree. Each folder has **inheritable settings**:
  default username, default port, default credential, jump host
  chain, color tag, auto-reconnect, verbose connect log, initial
  command, sensitive.
- Connections live under a folder (or at root). They override any
  inherited setting per-connection.

### Quick access

A pinned **Quick access** panel above the tree lists:

- **Favourites** (any connection flagged with the star)
- **Recent** - last 10 connections you connected to on this machine.
  Excludes anything already in favourites.

Collapsible; collapsed state persists.

### Home pane

With nothing selected in the tree, the right side shows an overview
(back to it: the **Home** button in the Connections header, **Esc** in
the tree once any filter is cleared, or a click on empty tree space),
built from what the app already keeps. Nothing is fetched from a server
and no host is contacted for it, except the liveness probe below.

- **State line** - vault locked or unlocked, sync (with the time of the
  last push or pull, `(auto)` when auto sync is on), backup (the newest
  backup; amber when auto backup is on but the newest is older than 3
  days, "Auto backup off" otherwise) and an available update. Each
  opens its place in Settings.
- **Issues** - the same list as the status bar's issue counter, each
  with its fix button.
- **Quick connect** - type `user@host:port` and press Enter; the quick
  connect dialog opens with it filled in.
- **Recent** - the last connections you opened on this machine, with
  their folder path and how long ago. Click selects, double-click or
  Connect connects. With the liveness probe on, a dot on the icon
  shows reachable (green), unreachable (red) or connected (blue);
  these rows are probed like the rows of an open folder.
- **Workspaces** - one click opens a saved workspace.
- **Saved commands** - commands kept with their servers; **Run** starts one. Shown once you have saved one.
- **Network profiles** - each profile's kind, mode and state, with
  Connect / Disconnect; the name opens it in Settings.
- **Fleet** - one line per folder that has a facts run: how many hosts need attention and how many did not answer, the first finding, the age of the run and a Report button. The same rules as the health report (thresholds, grace days, expected units). TLS certificates checked with the TLS tool and about to expire are listed under it. The last run on servers you picked by hand has a line of its own. **Hide** takes a folder off the list until its next facts run (on every machine of a synced profile); the report stays, and **Show hidden folders** at the bottom of the card brings it back.

An empty card says how to fill it.

### Name filter

A live search bar above the tree filters by connection name, hostname or tag (case-insensitive substring). The tree follows a short pause in typing (about a tenth of a second), so a typed word filters it once; **Enter** or **Down** applies what is typed at once and moves to the first visible row (the folder that holds the first match, when it is in one). While the filter is active every folder containing a match auto-expands so you don't have to chase them. Clear with the **×** at the right or by emptying the input; clearing applies at once. This is separate from the Ctrl+K palette (see section 11) - the palette is one-shot fuzzy-and-connect; the filter narrows the tree itself so you can still browse, select, right-click, and edit.

### Tag filter

Above the tree, a **tag filter** row exposes every distinct tag
across your connections. Click a tag to filter the tree to entries
that wear it. The row starts folded (its header shows how many filters
are active); once you open it, it stays open across restarts until you
fold it again.

Below the tags are pills derived from the connections themselves:
**Role** (`bastion` - other chains jump through it; `behind-bastion` -
it connects through a jump chain, its own or its folder's), **Auth**,
**User**, **Via** (first jump hop) and **Port**. Different groups
narrow each other; values within one group add up. Inventory hosts
only take part in `role:bastion`, and only while Role is the sole
active filter - they have no tags or saved auth to match on.

### Jump host marks

A host other connections jump through gets a small mark with how many
use it; hover for the list. The connection's detail ends with **Jump
host for**, each entry revealing that folder or connection in the
tree. A folder that sets its own jump chain, or an inventory folder
with a bastion route, carries a route mark. Settings > Connection
tree picks *Off*, *Bastions only* (default) or *Bastions and routed
connections*; the last also marks connections with a jump chain of
their own, but not ones that only inherit their folder's.

### Marks for a login of its own

A small person sign marks a connection whose user, credential or port is not what its folder sets, or that has a password of its own; point at it to see both values. A connection in a folder that sets nothing is not marked. Settings > Connection tree > **Mark connections with a login of their own** turns it off.

### Drag and drop

- Drag a folder or connection between folders (drop intents:
  before / after / inside).
- Drop on the empty area below the tree to move to root.
- Cycle prevention: you can't drop a folder inside its own subtree.
- A shared catalog's root folder can be placed like a folder of your own: anywhere at the top, or inside one of your folders. See [Shared catalogs](#shared-catalogs).

### Multi-select

- **Ctrl/Cmd+click** toggles individual rows into the selection.
- **Shift+click** selects a range - works **cross-folder** as long
  as both endpoints are visible in the current expand state.
- A **batch panel** appears at the bottom when more than one
  connection is selected. Tri-state per field:
  - **Leave** - touch nothing (default)
  - **Inherit** - strip the override so it inherits from parent
  - **Set** - write this value to all selected
  - **Direct** (Network and Jump host only) - none at all, also when the folder sets one; Inherit instead takes the folder's
- Before you press **Apply**, a table lists what changes in the logins: connection, value now and value after, the first 100 of them, and how many stay as they are. Connections from a catalog are left out.
- Batch panel also exposes:
  - **Connect all** - opens a terminal tab per selected connection.
  - **▶ Run command...** - fan out a single one-off command to every selected connection in parallel. No PTY, no terminal tab; each host opens its own quiet SSH chain, runs the command, returns stdout/stderr/exit. Useful for "uptime" / "df -h" / "systemctl status nginx" across a flotilla. Capped at 8 concurrent connections; per-stream output capped at 1 MiB; default per-host timeout 60 s. **Save...** keeps the command with its servers, see *Saved commands* below. Also in the right-click menu of a single server or a folder.

### Saved commands

Every run is in the audit log (`command.run`), one entry per server, written when that server is done or the app quits: the command (cut to 300 characters), the user, and the exit code or the error. The output is not kept. A value you fill in for a placeholder whose name says it is a secret (such as *password*, *pw*, *pin*, *token*, *key*, *cred* or *auth*) is written as `***`; a password typed into the command itself is not recognised.

**Save...** in **Run command** asks for a name and for the servers: *these servers*, *everything in the folder* (when you opened it on one: whatever is in it at the time of the run, also what is added later) or *the command only*, which is a plain snippet. The timeout is kept too.

A command with servers is on **Home** under **Saved commands** and in the quick palette (Ctrl+K, *Run <name>*). **Run** starts it at once and shows the output of every server; a click on the name opens it first, to look at or change. Servers marked **Ask before opening** ask as always. A command with `${name}` in it does not start by itself: fill it in, then press **Run**. Servers that are gone are named and left out.

Saving under a name that is there replaces that one, which is how you change the command or its servers. **Settings > Snippets** lists all of them, and there you can take the servers off again. They sync with the profile.

### Fleet tools

Selecting a folder (everything under it, subfolders and loaded cloud
inventory entries included) or several connections shows a **Fleet**
row in the right pane. The same entries are in the right-click menu.

- **Gather facts...** - tick the facts to collect or pick a preset
  (*Sizing*, *Patch day*, *Health check*, *Everything*). *Save as
  preset...* keeps the ticked facts, the custom column and the timeout
  under a name; a folder opens on the choice its last run used. All commands are read-only and
  run 8 hosts at a time. Update counts come from each host's cached
  package lists (`apt-get -s`, `dnf -C`), so they are as fresh as the
  host's last `apt update` / `dnf makecache`. The report groups hosts by
  size (cores / RAM rounded to the size you would order), by OS or by
  kernel; *Find similar* keeps the hosts built like the chosen one:
  same cores and RAM, and the same mount points with each size within
  5% (two "80 GB" disks never report the same byte count). Each mount
  point seen in the report gets its own column, empty where a host does
  not have it, plus *Disk total*; with more than six different mount
  points they fold into one list column. In exports sizes are whole
  numbers with the unit in the header (disks in GiB, memory in MiB), so
  a spreadsheet sorts and sums them whatever its decimal separator.
  For recurring reports to a customer the *Health check* preset adds
  what such a report usually asks for: use per filesystem (each mount
  cell reads "40 GiB · 72%", with inode use added when it is 80% or
  more; yellow from 80%, red from 90%; exports split it into size, use
  and inode columns per mount), *Last update* (the last package transaction that upgraded
  something, from `/var/log/apt/history.log*` or `dnf history`, both
  readable without root; without either, when the package database last
  changed), *Newer kernel* (a newer kernel image in `/boot`
  than the one running; unknown in containers and where image names
  carry no version) and *Boots 30d* (boots recorded in wtmp over the
  last 30 days, "-" where the host keeps no wtmp) and *Containers*
  (docker, else podman: name, state, health, exit code, restarts by the
  engine, image and compose project). Containers are read as the login
  user like every other fact - no sudo - so the user must be in the
  `docker` group; rootless podman lists only that user's own containers.
  Without access the column reads "no access" and the report says so,
  never "no containers". In the report a container that is unhealthy,
  restarting, dead or exited with an error is red; one the engine
  restarted (crash, out of memory) within the last 7 days is yellow - a
  redeploy recreates the container and does not count; one that exited
  with code 0 is listed for information. *Report settings...* takes
  containers stopped on purpose (by name), like expected failed units. Chips on top count
  hosts with a filesystem over 80%, not on the newest kernel, or not
  updated in 30 days or more, measured at collection time. Failed units
  are listed by name. Network shares (CIFS, NFS, sshfs) are marked
  "(net)" and do not count toward *Disk total* or *Find similar*.
  *Report* (next to *Table*) turns a run into a health report: a status
  per host (green, yellow, red), findings that need someone (failed
  services, filesystems over 80% with their trend and the date they
  would fill at that pace, pending reboots, security updates, hosts not
  updated in 30 days, hosts that did not answer), optionally the changes
  since an earlier run (new or missing hosts, kernel and OS changes, reboots,
  services that failed or recovered, new or closed ports, disk use that
  moved 5 points or more) and disk trends with a small chart, then the
  full table as an appendix. A host is red when it did not answer, has a
  failed unit or a filesystem at the critical level; yellow for a
  filesystem at the warning level, a reboot waiting longer than its grace
  period (14 days by default, counted from when the newest kernel was
  installed, else from the last upgrade), no update for the
  set number of days, or security updates while its last update is older
  than the grace period (7 days by default - updates released since the
  last patch day are listed, not flagged). *Report settings...* sets those
  thresholds and the *expected failed units* (a unit that fails by
  design, such as irqbalance on a small VM): they are listed apart and
  do not colour a host; *expected* next to a unit in the report adds it.
  Units ignored in Server status (for the host or a folder above it)
  count as expected too.
  Settings are kept per folder, except *Prepared by*, which signs every
  report (top and bottom, with the time the file was generated), and the
  *Logo* shown top right (PNG, JPEG, WebP or SVG; embedded in the saved
  file).
  *Save report...* writes it as one HTML file;
  open it in a browser to print or save as PDF. Runs on a folder are
  kept (the last 24) for those comparisons and trends; runs on a hand-
  picked set of hosts are not. *Changes since* appears only when you pick
  a run to compare with (*Compare with* above the report, not part of
  the saved file); *delete this run* there drops a test run from the
  history.
  *Copy table* puts the visible rows on the clipboard as an HTML table
  (Teams and Outlook paste a table, Excel splits it into cells) with
  tab-separated text as the plain fallback. *Export CSV* (UTF-8 with a
  BOM, so Excel reads accents right) and *Copy as Markdown* take the
  same rows. An optional
  custom column runs one command of your own and shows its first line;
  it has to pass the same read-only check as MCP commands. For a folder
  the last run is kept and shown as cards above the folder settings.
- **Check TLS certificates...** - reaches each host on the given ports
  the way a connect does (through its jump chain or network profile)
  and reads the certificate: expiry, subject, issuer, and whether it is trusted.
  Hosts you connect to by IP address are skipped. Under 14 days left, a
  **cert Nd** badge shows next to the host in the tree. One host at a
  time: *Tools > TLS certificate* in the pane header.
- **Compare file...** (two or more hosts) - reads one path on every host
  as the login user, counts how many different versions exist, and
  diffs any two side by side. Read-only; up to 1 MiB per file.
- **Copy SSH key...** - pick a credential that holds an SSH key, *Check
  hosts* to see where it is already present, then add it where it is
  missing. The line gets a comment (prefilled with the key's own comment
  or the credential's name) so whoever reads the file later knows whose
  key it is. Presence is judged by the key itself, so a host that has it
  under another comment counts as already present. It only appends to
  `~/.ssh/authorized_keys` and never removes or rewrites a line. Connections that log in as root are
  skipped unless you tick the option.
- **Download files...** - a remote file, a folder (with everything in it)
  or a pattern such as `/var/log/nginx/*.log` from every host, into one
  local folder with a subfolder per host named after the connection -
  collecting logs is the typical use. Patterns are matched over SFTP,
  not by a shell: `*`, `?` and `[..]` work, `**` and `{a,b}` do not.
  *Skip compressed files* leaves out rotated `.gz` / `.xz` / `.zst`
  archives. Download first lists what each host has (nothing is fetched
  yet) and starts right away when the total is under 500 MB; above that
  it shows the sizes per host and asks once more. *Check sizes* shows
  them without downloading, *Skip size check* starts at once. A file
  that fails (rotated away, unreadable) does not stop the rest of that
  host. Files already in the local folder are replaced.
- **Upload file...** - one local file or folder to every host, into a
  remote directory (`~/` by default; created when missing). When a file
  is already there: *Skip it* (default), *Replace if changed* (size
  differs or yours is newer; uploaded files keep your file's time, so a
  second run skips what the first sent) or *Always replace*. Optional
  permissions (`0755`).

Upload and download run as each host's login user, 8 hosts at a time,
with progress per host, *Cancel* and *Retry N failed*. There is no sudo
step: a path the login user cannot read or write fails for that host,
and anything after the copy is done by hand. The minimise button (or a
click outside) puts a running transfer in the status bar - progress
while it runs, *done* or *N failed* once it ends; click it to bring the
dialog back. The x button stops the transfer (after asking) and closes.

### Right-click on a connection

- **Connect** (or *Connect all (N)* in multi-select)
- **Open in external terminal** (single only) - spawns the OS
  terminal preferred in Settings (Windows Terminal / PowerShell /
  cmd on Windows; default app on macOS / Linux) running
  `ssh user@host` with the resolved port and jump chain. SSH
  client must be on PATH (Windows 10+ ships OpenSSH).
- **New session...** (single only) - adds a row under this connection and opens its editor: a session that keeps running on the server, or a shell with its own user, directory and command. See [Sessions and launchers](#persistent-sessions).
- **Open VNC console** (single only) - opens a noVNC remote-desktop
  tab. See [VNC console](#vnc-console).
- **Mark / Remove favourite**
- **Clone connection** (single only)
- **Export...** - opens an export modal carrying just this set of
  connections in TOML or JSON. See [Import / Export](#import-export).
- **Move to folder...** - also by dragging. A connection with a user, port, credential, jump host or network of its own keeps it over the folder's; a message says so, and a click on it lists them and offers the folder's instead. When the new place changes the user, port, credential, jump host or network a connection signs in with, a message names the change, and a click on it undoes the move. For an inventory folder that is about the hosts without settings of their own.
- **Delete connection** (with confirm dialog listing each victim)

### Right-click on a folder

- **New subfolder...**
- **New connection here...**
- **New local shell here...** - a local-shell connection (see below)
- **Rename...**
- **Move to folder...**
- **Export folder...** - bundles the whole subtree (every nested
  folder + connection) into one TOML / JSON archive.
- **Delete folder** (cascade, with confirm)

### Live indicators

- A green ● next to a connection name means an active session for
  that connection is open.
- Folders carry a green pill with the count of connected subtree
  entries.
- Connecting state shows a small spinning loader; failed connects
  show an ✕ icon on the row (with tooltip carrying the reason).

### Liveness probe

Optional reachability dots on connection rows, so opening a folder
shows you at a glance which hosts are up.

- Enable it under **Settings > Liveness probe** (off by
  default). The re-probe interval (default 60s, minimum 10s) is
  configurable there.
- With it on, a hollow ○ appears on connection rows inside folders you
  have **expanded**: **green** = a TCP connect to the SSH port
  succeeded, **red** = it was refused or timed out. Rows that aren't
  probed show nothing. (A filled green ● still means an open session,
  which takes precedence over the probe dot.)
- Only connections in currently-expanded folders are probed, and they
  are re-checked every ~30 seconds while the folder stays open. Collapse
  the folder and probing stops. This keeps it cheap even on a tree of
  hundreds of connections.
- The probe uses the same path a real connect would: it routes through a
  connection's WireGuard profile or an already-open bastion when there is
  one. It never brings a tunnel or bastion **up** just to probe - a host
  behind a sleeping VPN, or behind a bastion you have no live session to,
  simply shows no dot (unknown) rather than a false red.
- A folder can opt out entirely: set **Liveness probe > Off** in the
  folder's settings (tri-state, inherited by children) for hosts you
  never want probed (for example anything that alarms on port scans).
- **Dynamic inventory hosts** are covered by a separate toggle in the
  same Settings section ("Also probe dynamic inventory hosts"). With it
  on, dynamic entries (Proxmox, Hetzner, Ansible, ...) get the same dot,
  but only for entries the provider reports as **running** - a stopped
  VM keeps its provider status and isn't probed. Each entry probes with
  its folder's SSH port, network profile and jump host.

### Connection editor

The header shows the connection's name, `user@host:port` and folder
path, and what is running for it: "connected" (or how many sessions are
open), or for a tunnel connection its state ("tunnel up, 2/2
listening", yellow while a forward that should listen does not). Next
to it: the favourite toggle, **Save**, the main action (**Connect**, or
**Start tunnel** / **Stop tunnel** and **Terminal** for a tunnel
connection), **VNC** when the console is on, and **...** with **Use a
different credential...** and **Delete connection**. The settings sit
in tabs under the header; the editor reopens on the tab you used last.

**Unsaved changes.** Edits are kept until you click **Save** (or press
Ctrl+S). Save is greyed out while nothing differs from what is stored;
with changes it turns orange (**Save \***), a **Discard** button
appears next to it, and an "Unsaved changes" line with **Save now** /
**Discard** sits under the fields. Switching editor tabs keeps them.
Leaving the connection with changes - another row in the tree,
Ctrl/Shift+click, Home, Esc - asks first: **Save**, **Discard** or
**Stay**. The same goes for a half-filled forward form when you switch
tabs, and for the folder editor. A switch over an inherited setting
(VNC, Kafka, Database) that you turn on and off again goes back to
inheriting, so it is not a change. The forwards themselves (Forwards
tab) are saved by their own Create / Save, not by the connection's Save.

**General**

The fields come in this order: what the connection is (name, host), how you log in (user, credential, password), then the options.

- **Name**
- **Hostname / IP address** and **Port**, **Username**
- **Credential** - pick from your credential list, or leave blank to inherit from a folder. **None** (first in the list) stops the folder's credential from being inherited: the connection's own password below is used, or the username and password are asked when you connect.
- **One-time code from** - a Bitwarden or KeePass item whose TOTP answers the server's verification-code question.
- **Password** - per-connection override stored in the vault under `conn_pass:<connID>`. **Save** stores it with the other changes, **Clear** removes a stored one (removing a stored secret - here, in Credentials or a cloud sync login - needs the vault unlocked; if it could not be removed you are told, and it stays until you try again); an inline hint shows when a password is stored. On a catalog connection it is yours only, so it is not shown while you edit the catalog record. When the credential (own or inherited) is also a password, this one is tried first and the credential's only if it fails - the editor marks it as **Password overridden**.
- **Double-click opens** - Terminal / Tunnel / VNC console / Kafka / Inherit. What a double-click or Enter does; the other actions stay in the header and the right-click menu. **Tunnel** runs the connection without a shell, see [Tunnel connections](#tunnel-connections). **VNC console** is offered once VNC is on for the connection, **Kafka** once [Kafka](#kafka) is. *Inherit* names the value it gets and the folder it comes from.
- **Disabled** - Inherit / On / Off. Parks a host you do not use now but want to keep (its credential, folder and settings stay): the tree shows it greyed out, it cannot be opened - not by hand, as a tunnel, from a workspace or in a fleet run - and the LLM (MCP) does not see it at all, until you enable it again. The reachability probe leaves it alone too (it shows unknown), so a parked host gets no traffic at all. A session already open stays open. Set it on a folder and it covers everything there; **Off** on a connection opts it out. **Disable** / **Enable** in the right-click menu of a connection, a folder or an inventory host does the same in one click (an inventory host keeps it across refreshes). A disabled connection still works as a jump host for others. It is your own choice: a catalog publish never sends it. Next to **Inherit** the editor shows the value you get and the folder it comes from; the same goes for **Sensitive**.
- **Ask before opening** - Inherit / On / Off. A question before anything is opened here by hand: a terminal, a tunnel, a VNC console, a Database or Kafka tab, a web connection, an external terminal, a favorite from the tray. Set it on the production folder and a wrong double-click opens nothing. A selection asks once for all of it; a workspace and the last session ask once and can open without those connections. It does not ask when a session that is open reconnects or is duplicated or split, or for a page through its tunnel; nor for tunnels that start with the app or from the tray, or for the read and copy tools of several servers (Gather facts, Compare file, transfers). **Run command** asks once for all its servers, for as long as its dialog is open; **Check all logins** asks too. The LLM (MCP) has its own approval. Only on this profile: never sent to a catalog.
- **Sensitive** - Inherit / On / Off. Marks production or otherwise critical hosts. The LLM (MCP) cannot list, open, change or route through them; a Database tab lists the statements that change data and asks before running them; Kafka asks for the topic or group name before a delete. It counts from the moment it is saved, for tabs that are open too. Set it on a folder (customer, prod) and it covers every connection and subfolder there; **Off** on a connection opts it out.
- **Color tag** - picker; resolves through folder ancestors if unset on the connection.
- **Icon** - Upload PNG/SVG/JPG/WebP/GIF (<=256 KB). Clears to the default monitor icon.
- **Tags** - chip editor: Enter, a comma or leaving the field adds the tag, Backspace in an empty field removes the last one, and tags already in use are offered while you type (most used first). The credential editor uses the same field.
- **Notes** - markdown textarea with an **Edit / Preview** toggle. Supports headings (`#` through `######`), `**bold**`, `*italic*`, `` `inline code` ``, fenced code blocks, `-`/`*`/`+` unordered lists, `1.` ordered lists, `---` horizontal rules, and `[link](https://...)` links. HTTP/HTTPS links open in the system browser. Use it as a mini runbook per host: what it does, who owns it, restart command, gotchas.
- **Quick actions** - copy buttons for Host / User / Password / ssh command, plus **Launch in system terminal** which opens the OS terminal preloaded with the equivalent `ssh ...` invocation. Password copy auto-clears the clipboard after 30 seconds. The system-terminal launcher prefers Windows Terminal on Windows, Terminal.app on macOS, and falls through gnome-terminal / konsole / xfce4-terminal / xterm / alacritty on Linux.

**Connection**

- **Path** - the route as it will be dialled: this computer, the network profile the first hop goes through (a dashed card in the VPN colour, with its kind, up / down / paused and "auto" when it is used only if the host is not reachable directly), each jump hop with its connection's icon, then this host. The line under it says where the chain and the network come from: this connection, a folder, or - when the connection sets no network itself - the bastion that supplies the first hop, whose network profile the first hop then uses. Set to **Direct**, on the connection, its folder or the bastion, it stays direct. Clicking the network card jumps to the **Network** setting. **Show steps** on that line opens a table under the Path, one row per step (the network, each jump hop, this host): the address it dials as `user@host:port`, what it signs in with, and where each value comes from (this connection, a folder, the bastion, the credential's default user). This host's row also shows the TOTP item and **Become user**. A placeholder you have not bound shows in orange and opens Settings -> Catalogs. The table follows unsaved edits, and stays open or closed as you left it. **Edit chain** opens the editor: one row per hop, in connect order. A hop is either **Manual** (hostname, port, user, credential) or a **Saved connection**: any saved connection or any host of an inventory folder. A saved-connection hop reads the bastion's address, user, credential and its own jump chain at connect time, so changing the bastion once changes every chain through it; an inventory host follows its address from the last refresh. A bastion inside the folder it is the jump host for connects directly. If the bastion is deleted, or drops out of its inventory, the connect says so. A hop with no host (added and left blank, or a bastion an import could not link) shows in red as **empty hop** in the Path and in the editor; saving from the editor refuses it, and connecting stops and names the hop instead of dialling this machine.
- **Check connection** (next to **Show steps**, and in the right-click menu) tries that whole way: the VPN, each jump host, the server, one line each with the time it took. It uses the saved settings and logins, opens no shell and closes again. It says where the way stops and why; a VPN that does not answer is named instead of the bastion behind it. A login that is not saved is not asked for: the check stops there and says that the host answers. The same goes for a server that wants more than is saved, such as a one-time code with no TOTP item. An unknown host key and a browser sign-in (opkssh, a VPN) still ask. After a password change, **Check login** on the credential does this for a connection that signs in with it (not for one that has a password of its own, which would go first). For a connection that opens as a screen it checks the screen's port and tries no password. The same button is in the message of a failed connect and beside **Reconnect** on a lost terminal. Hosts of an inventory folder have it too, in their menu and on their page. A jump host without a login of its own takes the credential of the server behind it; its line says so.
- **Network** - route the first SSH hop through a network profile
  (VPN), or Direct.
- **Auto-reconnect** - On / Off / Inherit. When on, sessions that
  drop without a manual Disconnect retry with exponential backoff.
- **Keepalive / anti-idle (s)** - seconds between SSH keepalive global
  requests. Empty = inherit, 0 = off. Useful for connections behind
  NAT that drop idle TCP sessions after 1-5 minutes.

**Terminal**

- **Switch user** (**Become user**, **Method**, **Become password**) - switch to another user right after login (`sudo -iu` or `su -`), with the password typed from the vault. Inherited like the other fields; Method **Off** stops a folder's. See [Become user](#become-user).
- **Initial command** - a command run in the shell right after connect, e.g. `cd /var/www`, `tmux new -A -s main`, or `source venv/bin/activate`. Set it on a folder to give every connection under it the same landing spot; a connection can set its own (left empty, it inherits the folder's). It runs on the target host only (not jump hosts) and shows in your scrollback like anything you'd type. Multi-line values are sent one line at a time.
- **Delay between lines (ms)** - a pause between the lines of a multi-line initial command. Empty = inherit, 0 = no pause (what every connection did before this existed). Raise it when a line hands the terminal to a different shell - `sudo su - deploy` is the usual case: without a wait, the lines after it are read by the shell on its way out instead of the one that just started. A few hundred milliseconds is normally enough. With a delay set, the terminal is usable immediately and the remaining lines land as they are sent.
- **Open in the background** - the session connects but its tab stays
  out of the tab bar.

**Forwards** (**Forwards & tunnel** for a tunnel connection) - the
connection's [port forwards](#port-forwards). For a tunnel connection
the tab starts with the tunnel itself: its state, **Start tunnel** /
**Stop tunnel**, and **Start with the app**. The tab is marked **!**
when the tunnel failed or a forward is not listening.

**VNC** - the [VNC console](#generic-vnc-your-own-hosts) settings.

**Services** - the [Database](#databases) and [Kafka](#kafka) settings. Local-shell connections have only General and Terminal; VNC is not on Android.

**Advanced**

- **Verbose connect log** - On / Off / Inherit. Emits TCP / handshake
  / auth diagnostics to the Connect diagnostics block below the
  header during connect.
- **Jump host for** - the connections and folders that use this one
  as a bastion.
- **Resolved & inherited** - the merged settings with where each value
  comes from (collapsed; for debugging).

A folder's editor has the same tabs (General, Connection, Terminal,
Tunnels, Services, Advanced) with the settings its connections inherit, each
in the same place as on a connection.

### Local-shell connections

A connection is normally an SSH host, but it can also be a saved
**local shell**: a terminal that opens on *this* machine and runs a
command, instead of dialling SSH. This turns any "a shell that runs
one thing" target into a first-class tree entry you can name, tag,
icon, favourite, and open with a double-click:

- **telnet** to a console server or old switch - command `telnet 10.0.0.5`
- **serial console** - `screen /dev/ttyUSB0`, `wsl -e picocom -b 115200 /dev/ttyUSB0`
- **Claude Code** on a keystroke - command `claude` (or
  `cd ~/project && claude -c`)
- a REPL, `docker exec -it db psql`, `kubectl exec`, mosh, anything

Create one from **New local shell...** in the tree toolbar (the `+`
terminal button), the right-click menu, or **New local shell here...**
under a folder. A local connection's editor is trimmed to what
applies:

- **Shell** - which shell to launch: *Auto* (a sensible per-OS
  default - WSL then PowerShell on Windows, `$SHELL` then bash/zsh
  elsewhere) or a specific one (bash / zsh / sh / PowerShell / cmd /
  WSL).
- **Command** - what the shell runs on open (the point of the
  connection). Blank just gives you an interactive shell. It is
  written to the shell and runs with a trailing newline, landing in
  your scrollback like anything you'd type.

Host, port, credential, jump host, VNC, port-forwards, keepalive and
the SSH quick-actions are hidden - none apply to a local shell.
Exiting the shell (`exit` / Ctrl-D, or the command finishing) closes
the tab, same as an SSH session.

Local connections sync like any other tree entry (they ride the
whole-profile snapshot). A machine where a given shell or command
doesn't exist simply fails to launch it - nothing special is done to
scope them per-device.

### Connections in the local shell: ssh, scp, sftp, git

With **Settings > Shells > Connections in the local shell** on, the usual commands in a local shell of the app take the names of the tree:

```
ssh app1
scp build.tar.gz app1:/tmp/
ssh app1 'systemctl status shop'
git clone app1:/srv/repo.git
```

The app opens the connection as it does for its own terminal: VPN, jump hosts, the saved login, one-time codes. Questions (a host key, a password, "Connect VPN?") come up in the app. Passwords and keys do not leave it, and your `~/.ssh/config` is not changed. It is off at first and works in local shells opened after you switch it on. Until you decide, the first few local shells say so in a line at the top, which stays until you close it.

- **Names.** Letters, digits, dots and underscores stay; spaces, brackets and other signs become one dash: "Web 1" is `web-1`, "db (prod)" is `db-prod`. The connection's editor shows the name under **Use in the local shell**. Of two inventory hosts with one name where one is Off or disabled, the name goes to the other only when **On** is picked on it. When two connections have one name, the command stops and lists what to type: the name with its folder, `app1.alder`, or with more of them, `app1.prod.alder`. A dot at the end marks the one that has no folder more to add: `app1.`. A name of the tree wins over the same name in `~/.ssh/config`; every other name goes the usual way, with your config. Hosts from an inventory or a shared catalog are named by others, so there a name with a dot or an IP address counts only when it is the host's own address; otherwise type it with its folder, `db.example.com.vms`, which the Tab key offers too. In a catalog the folders are named by others as well, so there the name goes up to the catalog's own folder: `app1.alder.team`. They do not get the name of a connection you left out of the shell either. The hosts of a followed `~/.ssh/config` are yours and keep all their names. Names over 255 bytes are left out. New and renamed connections are there within a few seconds.
- **Tab key.** `ssh app<Tab>` offers the names, next to those the shell knows itself: in bash, zsh, fish and PowerShell, also after `scp` and `sftp`. cmd has no such completion.
- **Another user or port.** `ssh root@app1` signs in as root with the key the connection has, and `ssh -p 2222 app1` goes to that port (1 is the one port that cannot be typed here, it counts as none). The saved password is for the connection's own user and port and is not tried there; if the key is refused, the app asks for a password. When the login fails or you cancel it, the shell says that the keys in `~/.ssh` were not tried, and how to use them.
- **git@ on a server's own address** (`git@gitlab.example.com:team/shop.git`) does not go through the app: git uses your own `ssh` with `~/.ssh/config` and the keys on this computer, also when the tree has that server. It goes through the app when the server signs in as `git` there with a credential of its own, or when **Use in the local shell** is set to **On** on the connection, the inventory host or a folder above it, for example because a VPN of the app leads there. A name only the tree knows, as in `git@app1:shop.git`, always goes through the app. For a connection that is not named by its address, that name is the way through the app: the shell does not know its address, whatever the switch says.
- **Repeated commands** use one connection, which stays open for three minutes after the last one, so a script with fifty `scp` signs in once. After you edit the connection, the next command signs in anew. A forward that is still running (`ssh -L`, `ssh -D`) then takes its new connections to the edited server, so start it again if you change where the connection points. It stays with its connection when the name goes to another one.
- **Which connections.** **Use in the local shell** (General tab) on a folder or connection, and on the page of an inventory host: Inherit, On or Off. It is on by default, except where **Sensitive** is on: that stays off until you switch it on there. A name that is left out is unknown to `ssh` there, which answers "Could not resolve hostname"; a line next to it says why, for example that the connection is marked Sensitive. When your own `~/.ssh/config` or your DNS knows the name, that counts and nothing is said. The names of what is left out are in a file of the shell for that, so a program or an AI agent in the shell can read them; it cannot use them. With **Ask before opening** the app asks once per shell and connection. When the connection is renamed or moved while the question is open, the command stops and has to be run again.
- **Only that shell.** Other terminals cannot use it, not even with the variables copied over: the app checks that the program asking was started in the shell. What it does not stop is a program you run there yourself. An install script or an AI agent in that shell can use every connection you allow, and so can the guest of a [shared session](#share-a-session-to-a-web-browser) with full control of it: commands typed there are commands of the shell. A `tmux` server started elsewhere, or one that outlives the shell, is another terminal too.
- **Locked vault.** Commands stop and say so until it is unlocked.
- Each command is in the audit log (`shell.ssh`) with the connection and the command line.

It works in PowerShell, cmd and WSL on Windows, and in the shells of macOS and Linux, with the `ssh` your system has (Windows' own OpenSSH before the one of Git for Windows, with which Ctrl+C in a terminal ends the connection). Inside WSL its own `ssh`, `scp` and `git` run, with Linux paths. WSL needs the Windows disk mounted (`/mnt/c`), as it is by default. A name of the tree works as a jump host too (`ssh -J app1 other`, or `ProxyJump` in your config). Not covered: `-R`, agent and X11 forwarding. For a forward that should stay, use a tunnel of the app.

Your shell starts with its usual files (`.bashrc`, `.zshrc`, `config.fish`, the PowerShell profile); the app's directory comes in front of PATH after them. `command -v ssh` shows whether it is there.

### One-shot credential / username / password override

**Use a different credential...** in the editor header's **...** menu
opens an override block with three independent fields:

- *Credential* - drop-down of every credential in the vault; pick
  one to use instead of the connection's saved `auth_ref`.
- *Username* - plain text; overrides whatever the inheritance
  chain would resolve.
- *Password* - plain text; sent as the SSH password for the next
  attempt only.

Any combination is accepted. **All three reset after the next Connect press** - there is no way to leave an override active without seeing it. Nothing is persisted; the connection's saved credential / password / username are untouched. They are for the server itself: a jump host without a login of its own keeps using the connection's saved one, and asks when there is none.

Useful for: hitting a new host before you've made a saved
credential for it, testing a credential rotation, connecting as
root just this once to fix something, etc.

A matching block exists on dynamic-inventory entries (see section 10b).

### Empty state

When the tree has no folders and no connections, an empty card
points the user at the new-connection button + the import paths in
Settings.

### Loading skeleton

Cold load shows pulsing skeleton rows instead of a blank panel.

---

<a id="credentials"></a>
## 4. Credentials

The Credentials view mirrors the Connections layout: folder tree on
the left, credential editor on the right.

Rows are one line, like connection rows: the kind (or the external
backend) sits on the right, the hint shows in the row's tooltip.

**Search.** The box above the tree filters by name, default username,
hint, tags, kind, backend and folder name. Every word you type must
match somewhere, so `root prod` finds root credentials under a prod
folder. Folders with hits open while you search. Enter selects the first
hit, Escape clears the box.

### Credential kinds

Each credential has a **kind** that determines auth behaviour:

- **password** - stored in the vault, sent to the remote during
  password auth.
- **key** - SSH private key. Stored in the vault (managed mode) or
  referenced by file path (file_ref mode).
- **agent** - delegates to an SSH agent socket (`SSH_AUTH_SOCK`
  by default; optional custom socket path).
- **opkssh** - OpenPubkey SSH certificate auth. Provider config
  YAML editable in the credential detail panel. Browser-based OIDC
  flow runs on first use; cert + key live in the vault. No
  `~/.ssh/` or `~/.opk/` files touched.
- **vault** - placeholder for other external secret managers
  (e.g. HashiCorp Vault). Schema in place; integration not yet
  implemented.
- **From KeePass** - the secret is read out of a registered KeePass
  `.kdbx` at connect time by entry reference; nothing is copied into
  ssh-tool's own store. Picked as "From KeePass database" in the
  credential editor. See the KeePass section below.
- **From Bitwarden** - the secret is read out of a registered
  Vaultwarden / Bitwarden server at connect time by item reference
  (organizations and collections included); nothing is copied into
  ssh-tool's own store. Picked as "From Bitwarden server" in the
  credential editor. See the Bitwarden section below.
- **client certificate** - a TLS client certificate and its private
  key, for VPN gateways that log in with a certificate (OpenConnect
  profiles). Imported from a `.pfx` / `.p12`, a PEM with certificate and
  key, or a certificate + key pair; stored in the vault, so it syncs and
  backs up with everything else. Not offered as SSH auth.

### Storage modes

- **managed** - full secret material lives in the app vault.
- **file_ref** - credential row holds a path; secret stays on disk.
- **external** - for delegated kinds (agent, opkssh, vault).

### Tree operations

- **Drag and drop** works like the connections tree. Every row is a
  drop target: the middle of a folder row drops into that folder, its
  top or bottom edge next to it, and a credential row into that
  credential's folder. Only the empty area below the rows moves to the
  top level. The folder that receives the drop is highlighted; a drop
  that would change nothing shows the no-drop cursor. A multi-selection
  (credentials, or folders) moves as one. There is no manual order:
  credentials and their folders sort by name.
- Click a folder row to select it (chevron toggles expand).
  **Ctrl/Cmd+click** toggles folders in/out of a multi-selection,
  **Shift+click** ranges across the visible list - same gestures as
  the connections tree (credentials support the same).
- Right-click on a folder: **New subfolder**, **New credential
  here**, **Rename**, **Delete**.
- Right-click on a credential: select / reveal via the detail panel
  (no per-row context menu).
- **Delete is cascading and staged**: deleting a folder shows the
  same confirm modal as the connections tree, listing the folder,
  every credential inside and all subfolders - and deletes exactly
  that (credentials go through the full vault-cleanup path, they no
  longer drop flat to the root). The Delete key works on the
  current selection, multi-selections included.
- **F2 renames in place.** The name turns into a field in the row
  itself: Enter saves, Escape abandons, and the text starts selected so
  typing replaces it. Press F2 on the next row to keep going. It acts on
  a single selection only - a rename is one name, so with several rows
  selected the key does nothing rather than guessing which one you
  meant.

### Credential detail panel

When a credential is selected:

- **Name**, **hint**, **tags**, **default username**, **expiry** -
  **Edit** opens them; Save is greyed out until something changed, and
  leaving the credential with changes asks Save / Discard / Stay.
  Clearing the hint and saving removes it. Edit mode also exposes an
  **Icon** picker (upload PNG/SVG/JPG/WebP/GIF or choose from the
  library), same as connections and folders.
- **Reveal secret** - shows the password / private key for 30
  seconds, then auto-hides. Password / passphrase / token-secret
  input fields throughout the credential editor carry an inline eye
  toggle to unmask what you're typing before saving.
- **Rotate** - replaces the key with one you paste in PEM/OpenSSH format (with its passphrase, if it has one), or generates a new one, whose public key you then put on the servers. The old key is kept under **Previous secrets**. After the change the page says which open sessions still run on the old key or password and offers to close them; database and Kafka tabs are named, closing those is left to you. A shared bastion that signed in with the old one takes no new sessions. When a folder on your ssh config uses the credential, it also names the key files `ssh` in a terminal still reads. For password credentials, rotate writes a new password into the vault.
- **PuTTY .ppk keys** - the key importer accepts a PuTTY `.ppk` (v2 or
  v3) as well as OpenSSH/PEM: paste it into the private-key box, or use
  **Browse .ppk** on the file-reference kind. It is converted to OpenSSH
  and stored in the vault (an encrypted `.ppk` asks for its passphrase);
  no manual `puttygen` step. A picked `.ppk` is absorbed into the vault
  rather than left as a file link, since the key is only usable once
  converted.
- **Used by** - every place that references this credential: folders and connections (login, one-time code, jump hosts, Become password, also of a row under a connection), inventory folders (API token, VNC login, and the login or Become password kept for one of its hosts, which is named), network profiles (password, client certificate, setup key, auth key), Infisical servers and the sync target, each with what it uses the credential for. Click a folder or connection to reveal it in the Connections view; a network profile opens on its Settings tab, the others open their Settings section.
- **Check all logins** - signs in on every SSH connection that uses the credential, directly or through a folder, one after another, opens no shell and lists the result for each. A failed one says why; a click on its name checks it again step by step. The list stays until the next check or until the secret is replaced. **Check all logins...** in the menu of a folder or of several selected servers does the same for those, whatever they sign in with. A host key that is new here does not stop the check: at the end all new ones are listed with their fingerprints, and one click trusts them and signs in on those servers.
- **Delete** - refused while anything in **Used by** still points at the credential, so nothing is left referencing a deleted one. What is kept for a host that is not in its dynamic folder now is marked **not listed now** and does not hold up the delete.
- **History** - list of past rotations (timestamp / note /
  rotated_by). Metadata-only audit trail.
- **Previous secrets** (passwords, API tokens and keys) - collapsible panel listing up to the last 5 rotations, newest first. Every successful rotation seals the previous value into the vault automatically; click **Reveal** for a 30-second view, **Copy** to put it on the clipboard (auto-clears after 30s too), or **×** to forget a single snapshot. Deleting the credential purges every history entry alongside the live one. Retention is hard-coded at 5 today; a configurable slider is on the roadmap.

A click on empty space in the credential list, or **Esc** there, clears
the selection.

When a credential **folder** is selected, the header exposes:
**Rename**, **+ Folder** (subfolder), **+ Credential** (creates in
this folder), **Delete**.

### Creating a credential

Click `+` in the credentials header (or **+ Credential** in a folder
header). Modal walks through (every kind also takes **Tags**, the same
chip field as connections):

- **Password** - name + password. A 5-segment **strength meter**
  shows entropy + label (very weak / weak / fair / strong / very
  strong) plus quick feedback (use 12+ chars, mix cases, add
  symbols, avoid common words / keyboard sequences). The same
  meter shows up under the rotate-password flow in the credential
  detail panel and the per-connection password override editor.
- **Generate key** - choose ed25519 / rsa / ecdsa, optional bits + comment. The new private key is stored in the vault; the public key is shown to copy to remote `authorized_keys`.
- **Import pasted key** - paste a PEM / OpenSSH private key, and its passphrase if it has one. Used for migrating existing keys into the vault.
- **Keys and passphrases** - a key in the vault is stored without its passphrase: the vault encrypts it, and a revealed copy has no passphrase either. A key with a passphrase that was saved in v1.7.0 or earlier cannot sign in; use **Rotate** and paste it again.
- **Reference key on disk** - file_ref mode; we record a path,
  never copy the file content.
- **Agent** - optional socket path + fingerprint hint.
- **opkssh** - provider config YAML + max cert age / refresh
  threshold parameters.
- **Client certificate (VPN)** - pick the certificate file (`.pfx`,
  `.p12`, `.pem`, `.crt`), a separate key file if the key is not inside
  it, and the file's password if it has one. Both AES-encrypted `.pfx`
  files (current OpenSSL and Windows exports) and older ones import.
  The password only opens the file and is not kept; the vault holds the
  certificate chain and the key. The certificate's own expiry date
  becomes the credential's expiry, so the list badge and the status bar
  warn before it lapses. The detail panel shows subject, issuer,
  SHA-256 fingerprint and chain, and **Replace certificate** imports a
  renewed one - every profile using the credential picks it up.

**Expiry.** Passwords, keys and API tokens take an optional expiry: pick
a date, type **in N days**, or click 30d / 90d / 365d; the field shows
how many days a picked date is away. Expired and soon-to-expire
credentials (14 days) get a badge in the list and a status bar warning.

### One-time codes (TOTP)

A Bitwarden / Vaultwarden item or a KeePass entry that carries a TOTP
(an `otpauth://` URI, a bare base32 secret, KeePassXC's `otp` field or
KeePass 2's TimeOtp fields) can answer verification-code questions:

- **Copy code** - the credential detail panel of such an item shows the
  current code and the seconds left.
- **SSH** - set **One-time code from** on a folder or connection (it
  inherits like the credential, and has its own **From Bitwarden** /
  **From KeePass** pickers). When the server asks for a password and a
  verification code (keyboard-interactive), the stored password answers
  the password question and the item's TOTP answers the code question;
  only what is left is asked. The credential and the code can come from
  different places - a key from the vault plus a code from Vaultwarden
  is one connection. Each answer is sent once per connect: if the server
  rejects it, you are asked next time instead of the app retrying into
  a lockout.
- **VPN** - an OpenConnect profile's second password can be the TOTP of
  an item (see Network profiles).

Picking an item for the code always uses its TOTP, whichever field you
click in the picker; an item with a password and a TOTP can be both the
credential and the code source. If the item has no TOTP or the server
cannot be reached, you are simply asked for the code.

Keeping the password and the TOTP in the same item puts both factors in
one place - convenient, but a leak of that vault gives both. ssh-tool
itself does not store TOTP secrets for that reason; hardware and app
tokens (MobilePASS and the like) are answered in the login prompt.

### Icon

Credentials accept the same custom-icon upload as connections.

### KeePass databases

ssh-tool can read secrets straight out of a KeePass `.kdbx` file
instead of storing them itself. KeePass stays the source of truth -
the file is opened **read-only** and never written to.

**Register a database** in Settings > External secrets > KeePass:

- **Source** - a local file (a **Browse** button opens a native file
  dialog so you don't type the path), or a remote file over **WebDAV**
  or **SFTP**.
- **Master password** and an optional **key file** - these are sealed
  in ssh-tool's own vault, so unlocking ssh-tool once opens KeePass
  too. There is no second prompt per connection.
- For remote sources, the transport credentials (WebDAV password, or
  SFTP password / host / user) are sealed in the vault as well.

**Reference an entry** two ways:

- Fastest: on a connection (or folder) in the detail panel, next to the
  **Credential** picker, click **From KeePass** (the button shows only
  once you have a database registered, and appears the moment you add
  one - no restart). A picker opens the database as a collapsible group
  tree with a search box (title / username / group), plus a **Refresh**
  button to pull an entry you just added in KeePass. Choose an entry and
  field, and ssh-tool creates a credential for it (named after the
  entry, filed under a "KeePass" credential folder) and assigns it right
  there. Picking the same entry again reuses the same credential.
  KeePass-backed credentials show a **database icon** and a "keepass"
  label so you can tell them apart from vault-stored passwords.
- Or from the credential editor: choose **From
  KeePass database**, pick the database, browse to the entry, and pick
  the field:

- the entry **password**, or
- a **custom field** holding a PEM private key, or
- an **attachment** (a private key file stored inside the entry).

The field type decides how it's used - an attachment or a key-looking
custom field authenticates as a private key; anything else as a
password. Entries are referenced by their **UUID**, so renaming or
moving them in KeePass does not break the link (only deleting the
entry does).

**Freshness for remote databases:**

- The file is fetched when you unlock the vault, and again on connect
  whenever the cached copy is more than a few minutes old - using a
  conditional request so an unchanged file isn't re-downloaded.
- If the remote is unreachable, the last cached copy is used, and a login that takes its password or one-time code from it shows a notice, at most once an hour until that login reads the file again.
- **Refresh** (in Settings > External secrets > KeePass, and in the entry picker itself)
  forces a pull - use it right after adding an entry in KeePass Desktop.
- The cached file is stored encrypted (it is the original KeePass
  blob, worthless without the vault-held master).

A **local** file is read again on the next connect once it was saved. When it is out of reach (a removed drive), the copy already open is used until the vault locks.

Decrypted databases live in memory only and are **wiped the moment the
vault locks**, exactly like the vault's own secrets.

**On several machines**: the databases you register stay on each machine (paths differ), while credentials travel with profile sync. A credential made on another machine uses the database registered here that holds its entry. A master password or key file that is not stored on this machine is reported as such, with a pointer to Settings > External secrets, not as a locked vault.

### Vaultwarden / Bitwarden servers

ssh-tool can also read secrets straight out of a self-hosted
**Vaultwarden** (or Bitwarden) server, **organizations and collections
included**. Like KeePass, the server stays the source of truth - it is
read **only** and never written to; the secret is decrypted at connect
time and never copied into ssh-tool's own store.

**Register a server** in Settings > External secrets > Bitwarden:

- **Server URL** - e.g. `https://vault.example.com`.
- **API key** - sign-in uses an API key, not your password. On the
  server, open **Settings > Security > Keys** and view the API key
  (a client id + client secret). In ssh-tool, pick an existing API-key
  credential or click **Create** to add one inline.
- **Master password** - sealed in ssh-tool's own vault and used only to
  decrypt the fetched vault. It is **write-only**: entered once, never
  shown again, and never sent to the server.
- **Network profile** (optional) - if the server is only reachable over
  a VPN, choose a **WireGuard** profile to dial the sync through.

**Shared catalogs**: a catalog placeholder that names a Bitwarden item is mapped to your own registered server as soon as you add or sync that server (with several servers, the one whose vault holds the item); there is nothing to bind by hand.

**Reference an item** the same two ways as KeePass:

- Fastest: on a connection or folder, click **From Bitwarden** next to
  the Credential picker (shown once a server is registered, live - no
  restart). The picker opens the vault as an **Organization > Collection
  > Item** tree with a search box and a **Sync** button. Choose an item
  and field, and ssh-tool creates and assigns a credential for it, filed
  under a "Bitwarden" credential folder. Bitwarden-backed credentials
  show a **shield icon** and a "bitwarden" label.
- Or from the credential editor: **From Bitwarden server**, pick the
  server, item, and field.

Resolvable fields: the item **password** or **username**, a **custom field**, or a native **SSH-key** item's private key (which authenticates as a key). A custom field called like one of the item's own (Password, TOTP) is listed with "(custom field)" behind it; the item's TOTP secret itself is never offered, it only makes one-time codes. Items are referenced by id, so renaming them on the server does not break the link. An item that sits in two collections is listed under both. Items in the server's trash are not offered; a credential that already points at one keeps working until the trash is emptied. Items saved by newer Bitwarden clients, which carry their own encryption key, work like any other.

**Freshness and offline** mirror KeePass: the vault syncs on unlock and
re-checks when a cached copy is older than a few minutes; a **Sync**
button forces a pull. If the server is unreachable, a cached copy is
used and marked **stale** rather than breaking a connect. The cache is
sealed with your vault, and decrypted vaults are wiped from memory the
moment the vault locks.

Sign-in is API-key only (no email/password or interactive 2FA login), and the server needs a certificate your OS trusts: with your own CA, add its certificate to the system's trusted ones.

Accounts with Bitwarden's newer encryption (V2), which Vaultwarden 1.38 and later gives to new accounts, are read like the older ones.

**On several machines**: server registrations stay on each machine, while credentials travel with profile sync. A credential made on another machine uses the server registered here that holds its item, even when that server was registered separately. A master password that is not stored on this machine is reported as such, not as a locked vault.

### Infisical servers

ssh-tool can also read secrets straight out of an **Infisical** server.
It is the simplest of the three external backends: Infisical decrypts
**server-side**, so there is **no master password** and **no vault sync**
- the value comes back over TLS and is read fresh on every connect,
never copied into ssh-tool's own store.

**Register a server** in Settings > External secrets > Infisical:

- **Server URL** - e.g. `https://infisical.example.com`.
- **API key** - sign-in uses a **machine identity** (Universal Auth). On
  the server, create a machine identity and a Universal Auth key (a
  client id + client secret), and add the identity as a **member of the
  project** whose secrets you want to read. In ssh-tool, pick an existing
  API-key credential or click **Create** to add one inline.
- **Network profile** (optional) - if the server is only reachable over a
  VPN, choose a **WireGuard** profile to dial through.
- **Test login** verifies the API key works.

**Reference a secret** the same two ways as the other backends:

- Fastest: on a connection or folder, click **From Infisical** next to
  the Credential picker (shown once a server is registered, live - no
  restart). The picker opens a **Project > Environment > secret** tree
  (nested folder paths shown as a prefix on the key) with a search box.
  Choose a secret, and ssh-tool creates and assigns a credential for it,
  filed under an "Infisical" credential folder. Infisical-backed
  credentials show a **lock icon** and an "infisical" label.
- Or from the credential editor: **From Infisical server**, pick the
  server and secret.

A secret whose value is a PEM private key is offered as an **SSH key**
(authenticates as a key); anything else is used as a password. Secrets
are referenced by project + environment + path + key.

**Freshness and offline**: every connect reads the secret fresh (a single
request). If the server is briefly unreachable, the **last value seen**
for that secret - sealed with your vault on disk - is used and marked
**stale** rather than breaking a connect. The access token lives only in
memory and is dropped the moment the vault locks.

Sign-in is Universal-Auth (API key) only, and the server needs a
certificate your OS trusts.

**On several machines**: server registrations stay on each machine, while credentials travel with profile sync. A credential made on another machine is read from the Infisical servers registered here; the first that returns the secret is used (and asked first next time). With no server reachable, the last value seen is used and marked stale, as above.

---

<a id="terminal-sessions"></a>
## 5. Terminal sessions

### Connecting

- Double-click a connection in the tree, click **Connect**, or hit
  Enter while a connection is anchored.
- Multi-select + **Connect all** opens N tabs in parallel. Connections
  that share a jump host reuse ONE connection to that bastion (a channel
  per target through it), so a large batch behind a single bastion comes
  up fast without tripping its connection-rate limit. Connecting to more
  than five at once asks for confirmation first. If several targets have
  host keys you have not seen, the host-key prompt offers a single
  **Trust & remember all** for every unknown host in the batch.
- Each session lives in the **Terminal** view; the top nav grows a
  Terminal tab once at least one session exists.

### Quick connect

For a host you only need once. Open it from the tab bar's **+** menu (**Quick connect...**), or type an address such as `root@203.0.113.10` or `admin@host.example.com:2222` into Ctrl+K and pick **Quick connect to ...**. Escape closes the dialog, also after a failed connect; while it connects the dialog stays.

The **+** menu, the tab and workspace menus and the menu next to **Local shell** close on Escape or when you press anywhere else; all but the last also close when you switch to another window.

- **Host** - `[user@]host[:port]`; an IPv6 address takes a port only in
  brackets (`ops@[2001:db8::1]:2200`).
- **Inherit from folder** (optional) - the connection behaves as if it sat
  in that folder: its jump host, credential, network profile and other
  inherited settings apply. Handy for a one-off box behind a customer's
  bastion.
- **Credential** (optional) - a vault credential. Without one, the agent
  and default keys are tried, then you are asked for a password.

Nothing is written to the profile and nothing syncs. The tab carries a
**quick** marker; reconnect and splitting work as usual, but quick tabs are
left out of reopen-last-session, workspaces and Ctrl+Shift+T. Right-click
the tab for **Save as connection...** to keep it: a saved connection with
the same host, port, user, folder and credential is created and opened in
the editor, and the live tab now belongs to it.

The last ten targets you typed are suggested in the Host field, on this
machine only (address, folder and credential choice - no passwords). The x
on a suggestion forgets it.

### Tabs

- Tab bar **wraps** to multiple rows when names spill past a single
  row; capped at 26vh tall with vertical scroll past that.
- Each tab has a max width of 220 px and uses text-overflow:
  ellipsis on long names.
- Active tab gets a 2 px blue underline so it's findable across
  rows.
- Right-click on a tab: **Duplicate tab**, **Detach to new window**, **Record session** (or **Stop recording**), **Add to broadcast** (or **Remove from broadcast** / **Add remaining panes to broadcast**), **Ungroup tabs** (when grouped), **Close tab**, **Close other tabs**, **Close all tabs** (also in the quick palette). The last two ask first when sessions are open, and leave hidden tabs.
- With several tabs selected (Ctrl/Cmd+click, Shift+click), right-click
  one of them for actions on all of them, among them **Upload file to N
  tabs...**, **Download files from N tabs...** and **Reconnect N tabs**.
  Upload and download are the Fleet tools above, but over each tab's
  open session - no new login, so hosts behind a password prompt or 2FA
  work too. Reconnect follows the bulk-connect limits in Settings.

### Session recording

Record a session's terminal output to an **asciicast v2** `.cast`
file - the format asciinema and every web cast player understand.

- Start via tab right-click > **Record session**, or the quick
  palette command **Record / stop recording session** (acts on the
  active pane).
- A pulsing red dot appears on the tab while recording. In a split
  tab, recording is per pane - the dot's tooltip shows how many
  panes are recording.
- Stop via the same menu / palette entry, or just close the session
  - the file is finalised either way, never discarded.
- Files land in `<data dir>/recordings/` by default, named
  `<connection>-<timestamp>.cast`; change the folder under
  **Settings > Terminal: Session recording**. A toast shows the
  full path on every stop.
- Recording captures **output only**. Keystrokes are never written,
  so a password typed at a sudo prompt cannot end up in the file.
  Resizes are recorded so playback reflows like the live terminal.
- Works for SSH and local shell sessions alike; start/stop is noted
  in the audit log.

### Playing recordings

**Settings > Terminal: Session recording > Browse recordings...**, or
the palette command **Browse session recordings**, opens the
recordings browser: every `.cast` file in the recordings folder with
date, duration and size. **Play** opens the built-in player - a
read-only terminal that replays the recording with:

- play / pause and a seek scrubber,
- playback speed (0.5x / 1x / 2x / 4x),
- **Skip idle** (default on) - output gaps longer than 2 seconds
  are jumped over, so a half-hour session with long silences plays
  back in the time the output actually took,
- mid-recording resizes replayed exactly where they happened.

**Delete** removes the file from disk (refused while that recording
is still running). Files are plain asciicast v2, so
`asciinema play file.cast` or any web cast player works too.
- Connection's color tag paints a 2 px top border on the tab.

### Split panes

A tab is a binary tree of panes. Each pane shows one terminal **or**
the SFTP browser for the same session.

Pane toolbar (top of each pane):

- Pane title (host name) with a left-side color strip if a tag is set.
- Connection status dot.
- **Copy** menu: host, username, password (clears the clipboard after
  30 s) or the ssh command.
- **Snippets** and **SFTP** (the SFTP browser on the same session as a
  split-right pane, only on a terminal pane).
- **Tools** menu, each entry with its icon: Log tail, Packet capture,
  HTTP / SOAP request, TLS certificate, Port forwards. A green dot on
  Tools means a capture, tail or forward is running for that pane.
- **Broadcast toggle** - when active the icon is orange (see below).
- **Reconnect** - disconnect + open a fresh session.
- **Split right** / **Split down**.
- **Close pane** - splits collapse to the remaining child.

### Terminal output

- xterm.js, drawn by the canvas renderer by default; **GPU rendering (WebGL)** in Settings > Terminal switches new tabs to WebGL (off by default: it garbles text on some GPUs; canvas again if WebGL fails). On Android terminal tabs always use canvas; the setting still applies to recording playback there. The glyph cache is cleared on every resize so full-screen TUIs (htop, btop) that repaint the whole grid don't ghost old cells over new ones; **Ctrl+Shift+L** forces a redraw if it ever happens in-place.
- Scrollback persists across pane detach/redock and UI reloads - backend buffers PTY output, frontend replays on mount.
- Themes - built-in choices including One Dark Pro and several Catppuccin / Dracula / Solarized variants. Persisted as `terminal_theme`.
- Font size - Ctrl+wheel zooms, persists as `terminal_font_size`.
- Web links - URLs in output are click-to-open in the system browser.

### Copy / paste

The app has three copy/paste models, picked by your platform on
first launch and saved as `terminal_copy_paste_mode`:

- **Windows** - Ctrl+Shift+C copies, Ctrl+Shift+V pastes. Right-click
  is smart toggle: copy if there's a selection, otherwise paste.
  Ctrl+C always sends SIGINT.
- **Linux** - auto-copy on selection, middle-click pastes.
- **Mac** - Cmd+C / Cmd+V.

### Paste guard

Pasting **multi-line** clipboard content opens a confirmation modal
showing line count, byte count, and a warning if shell metacharacters
are present. Per-session opt-out checkbox on the modal. The guard
intercepts at the host div in the capture phase so it fires before
xterm's textarea consumes the paste.

### Progress and notifications from programs

A program that reports progress the way Windows Terminal and ConEmu read it (OSC 9;4: Claude Code while it works, winget, some build tools) shows it on its tab: a spinning ring while it is busy, a filling ring for a percentage, yellow when paused and red on an error. When the run ends in a tab you are not looking at, the tab keeps a blue dot (red after an error) until you open it.

Claude Code sends that progress only to a few terminals (ConEmu, Ghostty, iTerm2). Everywhere else it marks the terminal title instead: a turning `◐` / `◑` while it works, `✳` while it rests or waits for you. The tab reads that mark too, so Claude Code shows the same spinner and "finished" dot in a local shell, WSL or over SSH, without any setup.

A program that asks for a notification (OSC 9 text as in iTerm2, or OSC 777 `notify;title;body` as in urxvt and Ghostty) gets an OS notification while the app is in the background, when **Programs in the terminal** is on in Settings -> Notifications, at most one every few seconds per terminal. The other ConEmu OSC 9 commands are ignored.

Claude Code sends one when it has been waiting for your input for a minute ("Claude is waiting for your input"); turn it off with `/config` in Claude Code, or here with that switch.

### Search

Ctrl+F (or click the search icon) opens an in-pane search bar over
the terminal. Enter / Shift+Enter for next/previous match, Esc closes.
F3 jumps to next match.

### Host key verification

First connect to an unknown host shows a **host key modal** with
fingerprint, key type, and three actions:

- **Trust once** - accept this session only.
- **Trust and remember** - store the fingerprint in the
  `known_hosts` table (TOFU).
- **Reject** - abort connect.

Subsequent connects compare; a changed key shows a sterner modal
with the old and new fingerprints side by side.

Multiple host-key prompts queue (e.g. parallel "Connect all"); the modal shows "N more queued" so you know what's coming. When several queued hosts are unknown, a **Trust & remember all** button accepts every queued unknown host at once. A changed key is never part of that - it always requires an individual decision.

The accepted keys are listed in **Settings > Known hosts**, where you can forget one.

### Interactive username and password / 2FA prompts

ssh-tool does not force every connection to have a stored username and credential up front:

- **No username?** If a connection (its target host) has no username configured, ssh-tool asks for one when you connect instead of failing. Useful when one key logs into several accounts on a server - leave the username blank and pick it each time. When a reconnect behind the prompt is cancelled, or the prompt times out, it closes by itself rather than waiting for an answer.
- **Password or 2FA at the server's request.** If your stored key is rejected, or the server requires a typed password and/or a verification code (keyboard-interactive / PAM 2FA - e.g. a server offering `publickey,password,keyboard-interactive`), a prompt appears and your answers are passed straight through. Your configured auth (key, saved password, opkssh) is always tried first; the prompt only shows when that is not enough or the server insists. It says what was refused before it, the key or the saved password, for which user, and where each of the two is set when that is the connection or a folder.

A connection with no credential at all is fully promptable - you are asked for the username, then for whatever the server challenges you with. **Jump hosts ask the same way**, each for itself and in order: the prompt names the hop ("Jump host 1 of 2: edge-1"), since a bastion's login is often not the target's. A jump host without a login of its own first tries the connection's credential, and asks only when there is none or it is refused. Runs with nobody in front of them (batch commands, fleet checks, a tunnel's or a database tab's own reconnect) never ask for a jump host's login; they fail with what is missing. Like the host-key modal, the prompt flashes the taskbar and raises an OS notification when ssh-tool is in the background.

- **Sign in as someone else.** The password prompt shows the username and you can change it there, for example when a shared connection names a colleague. The app then signs in as the user you typed, with the password you typed.
- **Keep a jump host's login.** Tick **Save password for ...** (or **Save this login for ...** after changing the username) and it is stored on the bastion's own connection once it worked, so every host behind that bastion uses it. A jump host typed as an address has no connection to keep it on.
- **Remember the username.** The username prompt of a saved connection offers **Remember for ...** (off by default: a connection may be left without a user on purpose).
- **Save the password you typed.** When the target host asks for a password and has none stored (a saved connection without its own password, or an inventory host without a saved one), the prompt offers **Save password for <name>** (off by default). It is kept in the vault only after the login works, so a typo is never saved, and the next connect logs in without asking. A saved connection keeps it as its own password, as if set in the connection's settings, without creating a credential; an inventory host keeps it with what is remembered for it (its detail pane shows it, and **Forget** removes it), and loses it when the provider no longer lists the host. A verification code or anything other than a lone password question is never offered, and with the vault locked the option is greyed out.

### Auto-close on clean exit

If a remote shell exits cleanly (`Ctrl+D`, `exit`, `logout`), the tab closes after a 250 ms delay so the user sees the disconnect message briefly. A shell that ran for at least 10 seconds counts as clean whatever its exit status (`logout` hands back the status of the last command); a shorter one counts only with status 0 or a Ctrl+C / termination signal, so a forced command or a broken profile that fails at once leaves its error readable. A dropped connection always stays open with its reason. Toggle via Settings > Terminal: "Auto-close tab on clean exit".

### Auto-reconnect

Connections with auto-reconnect on retry with exponential backoff when the connection is lost or the shell is killed (a reboot, a kill). A shell you leave yourself (`exit`, `Ctrl+D`), a persistent session opened somewhere else, or a refused Become password is not retried. The pane shows "reconnecting..." with the attempt number. Cancel via the Reconnect button on the pane toolbar or by closing the tab. Cancel ends the attempt at once, also one stuck on a server that accepted the login but never opened the shell. A session that comes back but ends within 15 seconds counts as an attempt: after the set number of those in a row the pane stays disconnected with "max attempts exceeded", and Reconnect tries again.

<a id="persistent-sessions"></a>
### Sessions and launchers under a connection

A connection can have rows of its own under it in the tree, each with a name you choose. A row is one of two things:

- a **persistent session**: a shell that keeps running on the server when the connection drops, the laptop sleeps or the app closes, and that you open again later where you left it (a build, a log tail, a long-running tool). It runs inside tmux on the server, so tmux must be installed there.
- a **launcher** (the box unticked): an ordinary shell opened with the row's own user, directory and command. Every double-click opens a new tab. For example `nginx logs` starting in `/var/log/nginx` next to `app logs` starting in the application's directory, or two rows on one host that switch to two different users to keep two accounts of a tool apart.

**New session...** in the connection's right-click menu adds a row (a launcher named `session`) and selects it. Clicking a row shows its own editor on the right, like a connection's, with **Save**, **Open** and **...** (End session, Remove from tree) in its header; the connection's name above the fields goes back to the connection's settings. Double-click or Enter opens the row. The editor has:

- **Name** - for a persistent session letters, digits, `-` and `_` (up to 40); for a launcher any label up to 60 characters.
- **Keep running on the server (tmux)** - off by default.
- **Icon** - a built-in icon and colour for the row, or an uploaded image, as connections have. The row then shows it in front of the name, with a small mark after the name for its type (a terminal for a persistent session, a play sign for a launcher). Blank keeps the type icon in front.
- **Switch user** - **Become user**, **Method** and **Become password** for this row. Blank means the connection's setting; Method **Off** stays your login user even when the connection switches. See [Become user](#become-user).
- **Start directory** - where the shell starts; blank is the home directory, `~` is the home of the user the row runs as. A directory that does not exist is reported at the top of the tab (after the notice that tmux is missing, on a host without it) and the shell starts in the home directory.
- **Command** - run when the row opens, in place of the connection's initial command; blank keeps the connection's. One command per line.

On a persistent session the start directory and command apply when the session starts, not when you attach to one that is already running. A launcher has no status dot and no **End session**: closing its tab ends its shell. The tab of any row is titled `<connection> - <row>`. Rows travel with profile sync and are never published to a catalog.

Persistent sessions in detail:

- **Open** with a double-click or Enter. If this window already shows it, its tab comes to the front. After the row's tmux box or its Become user was changed, a new tab opens with the new settings and the older one keeps running as it was (a change of only the method or password reaches the same session, so its tab still comes to the front). The tab is titled `<connection> - <session>`.
- **The dot** on the row says where it stands: green, open in this app; hollow yellow, open somewhere else (opening it here takes it over, the other place shows "detached"); grey, running on the server with nobody attached (the tooltip says when it was last active); hollow grey, not running (opening it starts it again). No dot: nothing is connected to that host, so the app does not know.
- **Closing the tab** only detaches: the session keeps running (on a host without tmux the row opens a plain shell, and closing that tab ends it). **End session** in the row's menu stops it and everything in it. **Remove from tree** drops the row and leaves the session alone. **Rename** renames it on the server too (if the server refuses, for example because a session there already has the new name, the row keeps its name).
- **Sessions on the server without a row** (started from another machine, or a row removed earlier) show dimmed as *on server* under a connection that lists sessions; right-click to **Add to tree** or **End session**.
- **Synced.** The rows travel with profile sync, so every machine reaches the same sessions. They are never published to a catalog: a session belongs to one login on the server.
- **Reconnect, workspaces and restarts** go back into the same session. The initial command runs only when a session starts, never when you attach to one that is already running.
- **It feels like a normal terminal.** The sessions use a tmux of their own (`tmux -L ssh-tool`, so your own tmux and its settings are untouched) with no status line, no mouse capture and no alternate screen: the wheel, selection and the terminal's scrollback work as usual. One difference: when a program prints a large burst at once, tmux draws only the final screen, so those lines are in the session's own history (`tmux -L ssh-tool attach`, then copy mode) but not in the tab's scrollback.
- On a host without tmux the row opens a plain shell and says so in the first line. That shell is not persistent: it ends with the connection, and a reconnect opens a new one.
- With [Become user](#become-user) set, the session runs as that user. Changing the Become user later keeps the rows, but they now reach that user's sessions: a row whose session ran under the previous user shows as not running and opening it starts a new one, while the old session keeps running under the previous user. With Method **su** the state always shows as unknown (the app lists another user's sessions only through `sudo -n`). A tab already open stays attached to the old session until you close it, or until it reconnects after a drop: the reconnect uses the new settings and attaches as the new user.

**On dynamic inventory hosts.** A host from a dynamic folder (Proxmox, Hetzner, Ansible, ...) takes rows the same way: **New session...** in its right-click menu, the same editor, the same dot, **Open** and **End session**. They connect the way the host itself does (the folder's credential, jump host or bastion and network, and what is remembered for the host). The rows are kept per host by the provider's own id, so a refresh keeps them and every machine sharing the profile sees them; a host the provider no longer lists loses them, as it loses its remembered settings. A host that is only hidden (a filter, a stopped VM with **Hide stopped**) keeps them. **Pin as connection** copies the rows to the new connection; a session already running on the server stays under the host, since the tmux name is built from its owner.

<a id="become-user"></a>
### Become user

Set **Become user** in a connection's or folder's **Terminal** tab to work as another user right after login, for example a service account you reach with `sudo -iu app`. The app starts `sudo -iu <user>` (or `su - <user>` with Method **su**) instead of your login shell and answers the password prompt from the vault:

- **sudo** asks for your own password: by default the connection's password is used, or pick a credential under **Become password**.
- **su** asks for the target user's password: pick a credential holding it, or leave **Ask me** and type it in the terminal.
- With no password known, the prompt is yours to answer; whether a wrong one is asked again is up to sudo or su. A saved password that sudo or su refuses is not tried again: the switch is cancelled and the tab says why.
- **End session** and **Rename** of a persistent session run the same switch out of sight: when sudo or su asks for a password and none is known, they stop at once and say that one must be chosen under **Become password** (a switch that asks for none just works).
- The initial command runs only after the switch, as the new user.
- `exit` in the target user's shell closes the tab (there is no shell of your own behind it).
- Works with or without [persistent sessions](#persistent-sessions), and a [row under a connection](#persistent-sessions) can set its own. Published to a catalog under **Become user** in the publish dialog. A shared item (Vaultwarden / Bitwarden) goes as a placeholder each colleague fills; a password from your own vault is never sent, so colleagues set their own **Become password** under My settings.
- **Password** offers **(inherit)**, the connection's own password (**Ask me** for su), or a credential. Choosing the connection's own password on a connection stops a credential a folder names.

### Counter

The top-nav Terminal tab carries a count of **live** sessions
(connected / connecting / reconnecting). Disconnected tabs that
remain open don't increment the count.

---

<a id="sftp-file-browser"></a>
## 6. SFTP file browser

Open the SFTP browser via the pane toolbar's folder icon - it splits
the pane to the right and reuses the same SSH session (no extra
auth).

### Listing

- Sortable columns: Name, Size, Modified time. Owner and Mode are
  shown too.
- Owner reads as `user:group`. SFTP itself only carries numeric ids,
  so the names are resolved from the host's `/etc/passwd` and
  `/etc/group` (read once per session). Accounts that live only in
  LDAP/SSSD are not in those files and stay numeric.
- Click a file / folder to select it; Ctrl/Cmd-click toggles into a
  multi-selection.
- Double-click a directory enters it.
- Breadcrumbs at the top - click any segment to jump.
- ↑ button = go to parent directory.
- Refresh button (↻) re-lists the current directory.

### Path bar

The breadcrumbs double as an editable field. Click the pencil (or the
empty strip beside the crumbs), paste a path, press Enter. Escape puts
the breadcrumbs back.

Absolute paths, paths relative to your login directory, `~` and `~/sub`
all work.

### Quick view and editing

Press Enter, double-click a file, or use the **View** button to open a
preview with syntax highlighting (YAML, INI/conf, JSON, shell, Python,
Dockerfile, and log output). Binary files are detected and refused
rather than rendered as garbage; files over 256 KB open truncated,
with a banner saying so.

The preview **docks inside the SFTP pane**, under the listing, rather
than covering the window. Since the browser opens as a split beside
the terminal, this is what lets you read a README or a config while
you type in the shell next to it. Drag the divider between the listing
and the preview to resize; double-click it to reset to half. Escape
does not close a docked preview - it only leaves edit mode - so the
file stays put while you work beside it.

- **Expand** moves the file to a full-window view for when the split
  is too short. **Dock** in that window puts it back.

- **{ } Format** appears for a JSON document and pretty-prints it. It
  is a view toggle - it never rewrites the file.
- **Wrap** toggles line wrapping, **Copy** copies what is on screen.
- A **CRLF** badge marks a file with Windows line endings. **MIXED**
  (yellow) means the file has both, and the offending lines are marked
  in the gutter - that is usually a defect worth fixing.
- **Edit** switches to an editable buffer. Ctrl+S saves, Escape leaves
  edit mode, and closing with unsaved changes asks first.

Saving preserves the file's permission bits and its original line
endings. If the file changed on the server since you opened it, the
save is refused rather than overwriting someone else's work - reopen
it and redo the change. Truncated files cannot be edited at all, since
saving would drop everything past the first 256 KB.

The write is not atomic: an interrupted save leaves a truncated file,
the same as any editor writing in place over SFTP. For anything
critical, keep a copy.

### Follow the shell

The **Follow shell** button makes the browser follow the directory your shell is in. It is off by default and set per pane.

This relies on the shell announcing its directory with OSC 7. Many
distributions ship it only for their own terminal, so it usually needs
enabling. Add to `~/.bashrc` on the server:

```bash
PROMPT_COMMAND='printf "\033]7;file://%s%s\033\\" "$HOSTNAME" "$PWD"'
```

zsh:

```zsh
precmd() { printf "\033]7;file://%s%s\033\\" "$HOST" "$PWD"; }
```

Until the shell reports something, the button stays disabled.

The other direction is deliberately manual: **cd here** types
`cd '<current directory>'` into the terminal and moves focus there,
but does not press Enter - you confirm it. It clears the input line
first, so clicking it twice does not concatenate two commands.

### Toolbar actions

- **Upload file** - native file dialog -> file uploads under current
  cwd with the original filename.
- **Upload folder** - native directory dialog -> recursive upload
  with progress tracking per file + aggregate.
- **Download** - single-file download via native save dialog;
  directories use a directory picker and mirror the tree under
  `<chosen>/<folder name>/`.
- **mkdir** - prompt for name, creates under cwd.
- **Rename** - inline rename.
- **Delete** - confirm dialog before unlink.

### Native drag-and-drop upload

Drop files and folders from your OS file manager directly onto the
SFTP pane. A dashed overlay with "Drop to upload to /current/path"
confirms the target while dragging. Each item becomes its own
transfer in the queue. Folders upload recursively.

Multi-pane SFTP works - each pane filters drops by its own session
id so the right pane gets the upload.

### Copy to another server

Select one or more files and folders and click **Copy to server...**. Choose a server and a folder there, then **Copy here**. Each server is listed with the folder it is in. The list holds the servers you have a terminal open to; for another one, open it first. Dragging the rows into another server's file browser in the same window does the same, into the folder shown there.

- The data goes through your computer and is not stored on it. The two servers need no connection to each other, and each is reached the way its own session is (jump hosts and VPN included).
- When something with the same name is there already, you are asked first. A file is replaced; a folder is merged into, and files in it with the same name are replaced, while the folder keeps its own permissions (one you may not write to stays closed, and the copy says so). A link to a folder there is followed.
- Files and new folders get the permissions they have on the source. A file that is replaced keeps the permissions it had on the target, and its group (and owner, signed in as root) where the server allows it. New ones belong to the user you are signed in as there. You are told when permissions or a group could not be kept.
- Links inside a folder and special files (sockets, devices) are left out, and you are told how many.
- A copy that broke off continues where it stopped when you start it again, as uploads and downloads do.

### Transfer queue

Bottom panel shows active and recent transfers with direction (↑ upload, ↓ download, → copy between servers), filename, progress bar, and bytes/files-done counters. Cancel button on each row.

On Windows the taskbar button fills behind the app icon while
transfers run, the way a browser shows a download - so you can watch a
big upload finish without keeping the window in front. It shows all
running transfers combined, turns red for a few seconds if one fails,
and clears when the last one is done. Downloads an LLM starts (see
Share with an LLM below) fill the same bar.

One file takes one transfer at a time: a second one into the same file, from any tab, is refused with a message. Start it again when the first is done. A file that gets shorter while it is transferred ends the transfer with an error, and the file at the destination stays as it was.

---

<a id="vnc-console"></a>
## 6b. VNC console

Open a remote desktop or VM console as a tab, rendered in-app by noVNC.
No external client, no X server, nothing to install. A VNC tab lives in
the same tab bar as terminals but is locked to one full pane - it never
splits or swaps to SFTP, because a desktop wants the whole tab.

Toolbar: **Fit / 1:1** scaling, **Ctrl+Alt+Del**, **Paste** (sends your
local clipboard to the remote), and **Reconnect**.

### Proxmox VM / LXC console

On a Proxmox dynamic-inventory entry (a VM or container), the detail pane shows **Open console**. It reuses the dynamic folder's API token - the app calls Proxmox's `vncproxy` + `vncwebsocket` for you and honours the folder's `insecure_skip_verify` for self-signed clusters. Works for QEMU VMs and LXC containers.

The console takes the same route as the folder's inventory refresh: the network profile set for the provider API, else the folder's own **Network** setting; **Direct** goes out directly. Opening a console may start that tunnel, and the tunnel stays up while the console is open.

### Generic VNC (your own hosts)

Any saved connection can open a VNC console. In the connection editor,
the **VNC** tab has the on/off switch and:

- **RFB port** - default 5900 (inheritable from the folder).
- **Reach the port** - *Direct* dials `host:port`; *Through SSH* dials
  `127.0.0.1:port` on the remote's loopback through the connection's
  SSH session (for a localhost-bound x11vnc / TigerVNC / macOS Screen
  Sharing). Tunnelling reuses the connection's SSH credentials and jump
  chain.
- **VNC password** - optional, stored in the vault. If empty and the
  server demands auth, noVNC prompts in the panel. Tunnelled
  localhost-bound servers often have no password.

Open it from the editor's **VNC** button or the connection's
right-click menu. To open it on a double-click instead of a terminal
(a host you only reach over VNC), set **Double-click opens** to **VNC
console** in the General tab.

### How it works

Pixels flow over a loopback websocket bridge inside the app: noVNC
connects to `127.0.0.1` with a single-use token (no secrets in the
URL), and the app relays RFB to Proxmox or the tunnelled/direct VNC
port. The webview never needs custom headers or TLS-skip. Detaching a
console tab to its own window and redocking works like any other tab.

---

<a id="kafka"></a>
## 6c. Kafka

Browse and work with a Kafka cluster from the connection that reaches it.
Kafka is a service on a connection, like the VNC console: you switch it on
in the connection (or once on a folder of a cluster's hosts) and the
connection opens a **Kafka tab** next to its terminals. No separate tool, no
local port per broker, no `/etc/hosts` entries and no sshuttle.

### Turning it on

In the connection editor (or a folder's), the **Services** tab, below the
database:

- **Bootstrap servers** - the seed brokers, comma separated; a missing port
  means 9092. Write them as they are seen from where the brokers are
  dialed: from the SSH host when Kafka runs on it or behind it (often
  `127.0.0.1:9092` on a broker host).
- **Reach the brokers** - *Through SSH* (the default): one SSH session to
  this host carries every broker connection, and the broker names the
  cluster advertises are resolved on that host, so a cluster that only
  exists on the far side works as is. *Direct / from the jump host*: the
  brokers are dialed from the connection's last jump host, or from this
  machine over its network profile - the host itself is not SSHed.
- **Writes** - *Read-only* refuses every write (produce, topic and group changes) in the app's backend, not only in the UI. Meant for production.
- **TLS** (end to end, inside the tunnel), with an optional *skip
  certificate check* for test clusters, and **SASL** (PLAIN, SCRAM-SHA-256,
  SCRAM-SHA-512) with a **SASL credential** - a password credential whose
  default username and password are the login, so vault, KeePass,
  Bitwarden and Infisical credentials all work. **+ New login...** in the
  list creates one on the spot (saved in the vault).

To have double-click / Enter open the Kafka tab instead of a terminal (a
connection that exists for its cluster), set **Double-click opens** to
**Kafka** on the General tab.

Every setting inherits through folders like the SSH ones; **Resolved & inherited** on the Advanced tab shows what applies.

### Opening it

Double-click the **Kafka** row under the connection in the tree (or Enter on it); double-click on the connection itself opens what **Double-click opens** says, the terminal unless you changed it. The badge that folds databases away folds this row too, and **In the tree** in the Kafka settings, on the connection or a folder, hides it. That choice is yours alone and is not sent to a catalog.

Other ways: **Open** next to Connect in the connection header (Kafka when the host has
no database, else under its arrow), **Open Kafka** in the
connection's right-click menu, on a terminal tab's right-click menu (for a
host with Kafka on), or the default action as above. A second open of the
same connection brings its tab forward. The SSH session opens with the
first request, with the usual host-key and password prompts; the tab says
where it is waiting. If the session drops, the next request reconnects it.

The app asks the brokers every 20 seconds whether they answer; the tab and its tree row turn red when none does.

The Kafka tab is a normal tab: it detaches to its own window and back,
splits (a split opens a terminal on the same host - watch a topic, tail the
broker log), comes back with *Reopen last session* and with workspaces, and
can be shared with an LLM.

### Topics

The left column lists the topics with their partitions and retained message
count, flags under-replicated and offline partitions, and filters as you
type (internal topics on request). **+** creates a topic (partitions,
replication factor, config overrides).

Clicking a topic opens it in a tab above the view, or switches to its tab if
it is open already; **Groups** and **Brokers** are pinned at the start of the
row. A topic tab stays alive while another is in front - its consumer keeps
reading and its filters, selected record and subtab are where you left
them - until you close it (the x, or middle-click), which ends the consumer
and frees its buffer. To read one topic twice - say a key filter for one
value in one tab and for another in the next - middle-click the topic in
the list or use **+ Tab** in the topic's header: the second tab is named
`topic (2)` and has its own consumer, filters and buffer share.
Splitting or moving the Kafka tab, detaching it to
another window or reloading the window keeps the topic tabs and their
consumers too. A green dot with a count marks a topic that is being
listened to, in the list, on its tab and, as a number, on the connection's
tab at the top (the tooltip lists the topics); it turns red when a consumer
fails. Reopen last session and workspaces bring the topic tabs back open,
without starting their consumers. A topic opens on its own subtabs:

- **Messages** - the consumer, below.
- **Produce** - key, value and headers as text or base64, null key / value
  (a tombstone), a partition or the key-hash default, JSON formatting.
- **Partitions** - leader, replicas, ISR and offsets per partition.
- **Config** - the overrides set on the topic (or every value with the
  broker defaults), edited as `key=value` lines.
- **Metrics** - messages, rate, throughput, average stored size and size on
  disk (leaders and all replicas), sampled every 15 s while open.
- **Actions** - add partitions, change the replication factor (partitions
  reassigned round robin, the brokers copy in the background), truncate
  (delete every record, keep the topic) and delete. Delete and truncate ask
  first; on a connection marked *sensitive* you type the topic name.

### Consuming

Pick where to start - the last N records of every partition, the last N records of the topic, the beginning, new records only, an offset, or a time - a partition or all, an optional record limit, and whether to **stop at end** (the end offsets as they were when you started). The consumer never joins a consumer group and never commits an offset: reading a topic here cannot move anyone's real consumers.

**Last N in topic** is the newest N records across all partitions by record time (or of the one partition picked), listed oldest first: it reads the last N offsets of every partition read, picks the newest N records among them and shows them once every partition is read, or once 5 seconds pass with nothing more from the partitions still being read (the consumer's status line says "picking the newest of ... read" until then; a partition that slow is left out of the pick, and with stop at end the read ends there; without it, the records that partition sends later come after the pick in arrival order, older ones too, like new records). The pick is held within the buffer's bounds (with large records, fewer than N fit). Records produced while it is made are not held: each partition pauses at the end it had at start, and the read goes on from there once the pick shows, so they come after it, in order, followed by new records as they come; with stop at end the read ends with the pick. A record limit keeps the newest of the pick and, as in every mode, stops the read once reached, stop at end or not. A Keep only filter picks among the matches in what was read. Two limits come with reading only that window. On a compacted topic, or one written in transactions, the last N offsets of a partition hold fewer than N records (removed records and commit markers take offsets too), so the pick can be shorter than N, as with Last N per partition. When producers set their own record timestamps and those run out of order within a partition, a newer record at an older offset outside the window is not seen: the pick is the newest by timestamp among the last N offsets of each partition.

Records arrive in a list (partition, offset, time, key, value); a record
opens below with its value pretty-printed when it is JSON, a hex dump when
it is binary, its key and headers. The filter matches key, value and
headers as you type; **export** saves the shown records as NDJSON. The app
keeps the newest records of a consumer and says how many older ones it
dropped: up to 10,000, within a memory budget of 256 MiB per Kafka tab that
its consumers share equally - running ones and finished ones that still
hold records (Clear or closing the topic tab gives the share back), so
listening to more topics keeps fewer records of each.

**Keep only** (key contains / value contains / header name / value contains) is a match
done before storing: a record is kept only if it contains every filled text,
ignoring case, anywhere in the full key, value or a header name or value.
The rest are counted but not stored, so the status line reads "3 matched of
48k read", and a limit counts matches (a limit of 1 stops at the first
hit; in Last N in topic it keeps the newest match of the pick). It applies when Consume starts; the filter above the list still
searches what is already buffered. Texts are plain substrings, no regex. A
binary payload matches on the text inside it (strings in Protobuf or Avro)
and on the base64 the list shows for it.

### Consumer groups and brokers

**Groups** lists the consumer groups with state, members and total lag. A
group shows its members and the committed offset, end offset and lag per
partition; with the group stopped you can **reset its offsets** on a topic
(to the beginning, the end, back N records, an offset or a time) or delete
it. **Brokers** shows the cluster id, the controller and every broker's
advertised address.

### LLM access (MCP)

Share a Kafka tab from its robot button like any session, or let the LLM
open one with `open_kafka` (you approve). It can then list and describe
topics and groups and read records - capped in count and bytes, never
committing - and, with read-run, produce records you approve one by one.
Topic and group administration is not available to it. See
[Share a session with an LLM](#llm-mcp) for the bridge itself.

---

<a id="databases"></a>
## 6d. Databases

Browse and query a PostgreSQL, MySQL / MariaDB, Oracle, SQL Server, IBM Db2
or ClickHouse database, an OpenSearch / Elasticsearch cluster or a Redis
server from the connection
that reaches it. Like Kafka, the database is a service on a
connection: switch it on in the connection (or once on a folder of
database hosts) and the connection opens a **Database tab** next to its
terminals. Through SSH (the default), every database connection rides the
connection's SSH session, so a server that only listens on the host's
`127.0.0.1` works with no port forward.

### Turning it on

In the connection editor (or a folder's), the **Services** tab, which holds
the database and Kafka:

- **Engine** - PostgreSQL, MySQL / MariaDB, Oracle (see [Oracle](#oracle)),
  SQL Server (see [SQL Server](#mssql)), IBM Db2 (see [Db2](#db2)),
  ClickHouse (over its HTTP
  interface, see [ClickHouse](#clickhouse) below), OpenSearch /
  Elasticsearch (see [OpenSearch / Elasticsearch](#opensearch)) or Redis /
  Valkey (see [Redis](#redis)).
- **Address** - host and port as seen from where the database is dialed:
  from the SSH host when it runs there or behind it. Empty means
  `127.0.0.1` and the engine's port (5432 / 3306 / 1521 / 1433 / 50000 /
  8123 / 9200 / 6379; ClickHouse with TLS on takes 8443).
- **Database** - the one the tab opens first; empty takes the server's
  default for the login. On Oracle the field is **Service**: the service
  name to log in to. On Db2 it is the database to connect to, and it is
  required.
- **Login** - a password credential whose default username and password are
  the database login, so vault, KeePass, Bitwarden and Infisical
  credentials all work. A credential without a password works for trust
  authentication. **+ New login...** in the list asks for a username and
  password and saves them as a vault credential on the spot. With no login
  set (*None (ask)*), opening the database asks for one: saved as a
  credential, or used for that tab only. **Credentials -> Used by** lists it
  as *Database login*.
- **Reach the database** - *Through SSH* (the default): one SSH session to
  this host carries every connection, and the address resolves there.
  *Direct / from the jump host*: dialed from the connection's last jump
  host, or from this machine over its network profile.
- **Writes** - *Read-only*: every statement runs in a READ ONLY transaction that is rolled back, and only `SELECT`, `WITH`, `SHOW`, `EXPLAIN`, `VALUES`, `TABLE` and `DESCRIBE` are sent at all (on MySQL a DDL statement would otherwise commit on its own and escape the transaction; `SELECT ... INTO OUTFILE` is refused too, and so are MySQL's executable comments `/*! ... */` and PostgreSQL's own functions that act outside the transaction, such as `pg_terminate_backend`; what a function of your own does is not looked at). It is a strong guard, but the real guarantee is a login with read-only grants - use one for production. `EXPLAIN ANALYZE` (also spelled `ANALYSE`, or with the option quoted) runs the statement, so it counts as a write. Oracle, SQL Server and Db2 differ, see their sections.
- **TLS** - *Require* (encrypted, certificate not checked) or *Verify
  certificate* (it must match the address's host name), end to end inside
  the tunnel.

To have double-click / Enter open the Database tab instead of a terminal,
set **Double-click opens** to **Database** on the General tab (with
databases listed, the first of them opens). Every setting above inherits
through folders: N servers with the same DBA login set it once on their
folder.

### In the tree

Each database shows as a row under its connection - the connection's own
and any listed below - so the database browser is at hand next to the
terminal: double-click (or Enter) on the connection still opens the
terminal, on the database row it opens the Database tab. **Name** in the
Database settings names the row and the tab (default: the database name),
and **Show in tree** takes a row out. The badge with the database icon on
the connection row folds the rows away and back, like pinned bookmarks. With more than one, one is the
**default** - the connection's own unless you pick another (right-click ->
**Set as default**, or **Default** in the settings): it is listed first and
is what **Double-click opens -> Database** opens.

### Several databases on one host

One Database tab already shows every database of its server, and each query tab picks the one it runs on. When a host needs more than one login or server - *prod* and *stage* with different users, read-only for one of them, or PostgreSQL and MySQL side by side - list them under **Databases on this host** in the connection's Services tab: a name, and only what differs (database, login, writes, engine, address); empty fields take the values above. Each is a row under the connection in the tree (unless its **Show in tree** is off), opens its own tab (`host / stage`) on double-click or Enter, and is in the right-click menu as **Open database stage**.

A folder can hold the list too (**Databases on every host in this folder** in the folder's Database settings, shown with the folder's own Database switch off as well): a replicated cluster lists *prod* and *stage* once, and every connection under the folder that has the Database on shows them, before the ones it lists itself. Empty fields take each connection's own values, so one entry works on every node. On a connection, an inherited database is shown with the folder it comes from; it is edited in that folder, but the connection can give it its own login, hide it (**Show in tree** off, or **Remove** on its tree row, which hides it on that connection only) or make it the default.

### Opening it

**Open** next to Connect in the connection header (the default database; its arrow lists every database and Kafka), **Open database** in the connection's right-click menu, on a terminal tab's right-click menu, or the default action as above. A second open of the same connection brings its tab forward. The SSH session opens with the first request, with the usual host-key and password prompts.

While the tab is open the app checks the server every 20 seconds: a trivial `SELECT 1` (`FROM DUAL` on Oracle, `FROM SYSIBM.SYSDUMMY1` on Db2) on the SQL engines, on ClickHouse, OpenSearch and Redis the same version and current-user request the tab starts with (`SELECT version(), currentUser()...`, `GET /` with the security plugin's authenticate call, `INFO server` and `ACL WHOAMI`). The tab's dot and the database's row in the tree are green only while the server answers, red once it does not (a stopped server, a failover, a dropped VPN behind a live SSH session; the tab's tooltip says why), and plain while it connects or after the tab is closed. When the server answers again they turn green by themselves, and a list that failed to load in the meantime is read again once; if that fails too, **Try again** or the reload button at the top of the list reads it. The check keeps the SSH session in use while the tab is open; it runs on the tab's tree and table connection, not in a query tab's own session, so a server's idle timeout can still end a query tab's session (its settings and temporary tables go with it). Whether the next run recovers on its own depends on the engine; if a run fails after a long pause, close the query tab and open a new one.

The Database tab is a normal tab: it detaches to its own window and back,
splits (a split opens a terminal on the same host), comes back with *Reopen
last session* and with workspaces - with its query tabs and their SQL;
nothing is run again - and can be shared with an LLM.

### The tree

The left column lists the databases (system ones behind the **system** box) with their size. Expanding one lists its tables and views - grouped by schema on PostgreSQL - with a row count ("~" marks the server's own estimate, "~<1k" a small one, which can be far off for a small table; **Count rows** in the menu counts them); the filter box narrows them. A click on a table opens it in a tab; the icon next to a database opens a new query tab on it.

### Queries

A query tab has an SQL editor with highlighting for the engine and
completion of the table names listed so far.

- **Ctrl+Enter** (or **Run**) runs the statement under the cursor - or the selection - and **Ctrl+Shift+Enter** (**Run all**) the whole script, statement by statement, stopping at the first error. Semicolons inside strings, comments and PostgreSQL `$$` bodies do not split.
- **Limit** caps the rows a statement brings back (500 by default, up to 100 000); a read cut at the limit is stopped on the server, so a `SELECT` without `LIMIT` on a huge table is not read to the end. Two exceptions: inside a PostgreSQL transaction you opened (stopping the statement would abort the transaction), and a statement that changes data while returning rows (`DELETE ... RETURNING`) - those are read to the end and only the limit is shown.
- **Stop** cancels the running statement on the server.
- Each query tab has its own server session: `SET`, temporary tables and an open transaction carry from one run to the next. On PostgreSQL the tab shows **in transaction** with **Commit** and **Roll back** while one is open, and closing the tab asks first (closing rolls it back).
- With several statements, each result is a chip above the grid. Result sets show in a grid that stays fast with many rows. Click a cell; **Shift**+click, **Shift**+arrows or a drag select a block of cells, a click on `#` selects the row (**Shift** for several) and **Ctrl+A** everything. **Ctrl+C** copies one cell's value, or a block as a table: pasted into Excel it fills the cells, into Teams or Outlook it is a table (no header row; **Copy with headers** in the right-click menu adds it). Double-click (or Enter, or **Open value** in the menu) opens the full value below - JSON pretty-printed. The right-click menu also has **Copy as Markdown** and, on SQL engines, **Copy as WHERE** (the condition that picks the selected values: `col = v`, `col IN (...)` for one column, each row's cells ANDed for more). A click on a column header sorts the rows (again for descending, a third time back to the server's order): numbers as numbers, `NULL` last; in a SQL table's Data view the header sorts the whole table on the server instead (see Tables). **Ctrl+F** (or the magnifier under the grid) keeps only the rows with the text in any column and marks the cells; **Esc** closes it. It works on the rows already fetched - on a table's Data view that is the page shown - and `#` keeps each row's number from the server. **CSV** and **JSON** save the rows as shown, including edited cell values. In JSON a result with two columns of one name (a join's two `id`s) keeps both: the repeat is named `id (2)`, or the next free number when a column already has that name.
- On a connection marked *sensitive*, statements that change data are listed for confirmation before they run.

Values are shown the way `psql`, the `mysql` client and `clickhouse-client`
print them: numbers keep their precision, `NULL` is marked, binary columns
show as hex.

<a id="clickhouse"></a>
### ClickHouse

ClickHouse is reached over its HTTP interface (port 8123, 8443 with TLS),
through the SSH session like the others. What differs:

- **No transactions.** Commit and Roll back never show. Read-only rests on
  the statement check (`SELECT`, `WITH`, `SHOW`, `EXPLAIN`, `DESCRIBE`,
  `EXISTS`) and on the server: every statement of a read-only tab runs with
  `readonly = 2`, which ClickHouse itself enforces - a query cannot lift it
  with its own `SETTINGS`. A login whose profile is already read-only is
  left as it is.
- **Sessions.** Each query tab is a ClickHouse session: `SET` and `USE`
  carry from one run to the next. The server ends a session idle for an
  hour (its `max_session_timeout`); the next run starts a fresh one with
  the defaults.
- **Stop** closes the request and sends `KILL QUERY`. A login without the
  right to kill queries only gets the close: a query that has not started
  returning rows (a long aggregation) then runs on until it finishes, and
  the tab waits for it.
- **Results.** Arrays, maps and tuples show as ClickHouse prints them
  (`['a','b']`, `{'k':'v'}`). A statement with its own `FORMAT` clause
  (`FORMAT JSONEachRow`) comes back as one **output** column, a row per
  line. `INSERT` reports the rows written.
- **The tree** lists databases with their size on disk (from
  `system.parts`, when the login may read it), tables with their engine's
  row count, views and materialized views. **Data** reads in the table's
  `ORDER BY` key, **Structure** shows the primary key, the sorting key and
  the data-skipping indexes, and **DDL** is the server's own
  `CREATE TABLE`.

<a id="oracle"></a>
### Oracle

Oracle Database 12c and newer, with a pure-Go driver: no Oracle client or
Instant Client to install. What differs:

- **Service, then schemas.** The **Service** field is the service name to
  log in to (`ORCLPDB1`, `FREEPDB1`), or `sid:NAME` for an old-style SID.
  The tree lists the schemas that own tables or views, and the login's own;
  Oracle's own schemas (`SYS`, `SYSTEM`, ...) show with **system**. The tab
  starts on the login's schema, and a query tab on another one runs with
  `ALTER SESSION SET CURRENT_SCHEMA`.
- **Statements commit on their own.** Oracle has no `BEGIN` statement: put
  what has to commit together in a PL/SQL block.
- **PL/SQL blocks** (`BEGIN`, `DECLARE`, `CREATE PROCEDURE / FUNCTION /
  PACKAGE / TRIGGER / TYPE`) keep their semicolons and end at a line holding
  only `/`, as in SQL*Plus and SQL Developer; a `/` line also ends a plain
  statement. What a block prints with `DBMS_OUTPUT.PUT_LINE` shows under its
  result.
- **Read-only** sends only `SELECT` and `WITH`, each in a `SET TRANSACTION
  READ ONLY` that is rolled back; PL/SQL, `WITH FUNCTION` and a sequence's `NEXTVAL` (also written `seq."NEXTVAL"`) are refused. A
  function that runs as an autonomous transaction can still write - a
  login with read-only grants is the real guarantee.
- **Stop** sends a break in band (no TCP urgent data through a tunnel): a
  running query stops, a `DBMS_SESSION.SLEEP` runs to its end.
- **The tree and tables.** Row counts are the optimizer's statistics.
  **DDL** comes from `DBMS_METADATA`; for another schema's table that needs
  `SELECT_CATALOG_ROLE`, and without it the DDL is rebuilt from the columns.
  Dates show as `2006-01-02 15:04:05`, whatever the session's NLS settings.

<a id="mssql"></a>
### SQL Server

Microsoft SQL Server (MSSQL) and Azure SQL. What differs:

- **The address names the port.** Named instances are not looked up (the SQL Browser service is UDP, which no tunnel carries): give the instance's port.
- **Azure SQL Database** reaches only the database you log in to (no `USE` of another), so that is the one the tree lists: put it in **Database**.
- **GO ends a batch.** A line holding only `GO` separates statements like `;` does; `GO 5` runs the batch five times, as sqlcmd does (up to 100000 statements in all). A `DECLARE` (its variables last the batch), a `BEGIN ... END` block, an `IF` / `WHILE` and a `CREATE PROCEDURE / FUNCTION / TRIGGER` run to the next `GO` as one batch. A batch with several result sets shows the first and counts the rest; `PRINT` output shows under the result.
- **Transactions** work as on PostgreSQL: `BEGIN TRAN` holds one across runs, the tab shows it, and closing the tab rolls it back.
- **Read-only.** SQL Server has no read-only transaction, and T-SQL needs no semicolon between two statements (`SELECT 1 DELETE FROM t` is two), so a read-only tab sends a plain `SELECT` or `WITH` only: no `EXEC`, `INTO`, `OPENQUERY` / `OPENROWSET` or a second statement's keyword (including `SETUSER`, `RAISERROR`, `WAITFOR` and `CHECKPOINT`, which the rollback does not undo), inside a transaction that is rolled back. A login with only `db_datareader` is the real guarantee.
- **TLS** *Off* still encrypts the login (the password), as SSMS does, without checking the certificate.
- **The tree** groups tables by schema; row counts and sizes come from the partition statistics. SQL Server has no `SHOW CREATE TABLE`: **DDL** is rebuilt from the catalog (views show their own definition).

<a id="db2"></a>
### Db2

IBM Db2 for Linux, UNIX and Windows (LUW), over its own DRDA protocol with
a pure-Go driver: no IBM client to install. What differs:

- **Database** is required: the database to connect to (`SAMPLE`, ...).
  The tree lists the schemas in it, with `SYS*`, `NULLID` and `SQLJ` as
  **system**, and the tab starts on the login's own schema. Port 50000.
- **SQL PL blocks** - a compound statement (`BEGIN ... END`) or a
  `CREATE [OR REPLACE] PROCEDURE / FUNCTION / TRIGGER / MODULE` keeps its
  own semicolons and runs to a line holding only `@` (the `db2 -td@`
  convention) or `/`. `CALL` shows the first result set a procedure
  returns.
- **Rows** - the driver reads a whole result before it shows any of it, so
  a query gets `FETCH FIRST n ROWS ONLY` (the tab's row limit, plus one to
  show the cut) added before it is sent. A query that already ends in its
  own `FETCH FIRST` / `LIMIT`, `FOR READ ONLY` or an isolation clause
  (`WITH UR`) runs as written: bound it yourself.
- **Read-only.** The driver has no read-only transaction: a read-only tab
  sends only `SELECT`, `WITH` and `VALUES` - no `CALL`, SQL PL block, query
  over `INSERT` / `UPDATE` / `DELETE` / `MERGE` (`FINAL TABLE`,
  `OLD TABLE`), `NEXT VALUE FOR` or `seq.NEXTVAL` - with autocommit off, and rolls each
  run back (Db2 rolls back DDL too). A login with read-only grants is the
  real guarantee.
- **Transactions** - statements autocommit, as on Oracle; `COMMIT` and
  `ROLLBACK` are passed through.
- **DDL** of a table is rebuilt from the catalog (the server's own comes
  from `db2look`, which SQL cannot reach); views and materialized query
  tables show their own text. Row counts are `CARD` from the last
  `RUNSTATS`.
- Each connection goes through a short-lived listener on this machine's
  `127.0.0.1` (the driver takes no other route) that hands it to the
  route **Reach the database** picks: the SSH session with *Through SSH*,
  the jump host or network profile with *Direct*. With TLS on *Verify
  certificate*, the certificate is checked against the real server name,
  not `127.0.0.1`; *Require* encrypts without checking it.

<a id="opensearch"></a>
### OpenSearch / Elasticsearch

One engine covers both (and forks such as the Wazuh indexer); which one
answers is read from the server. Port 9200; a cluster with its security
plugin on usually wants TLS **Require** (its certificate is self-signed).
The login is a user and password; a password with no username is sent as
an Elasticsearch API key. **Database** is not used: the tree shows the
cluster as the one database.

- **The tree** lists indices with their document count and size, aliases
  (as views, with the indices behind them) and data streams. Indices
  starting with a dot show with **system**. **Data** reads 200 documents at
  a time (`_search` with `from` / `size`, up to the index's 10 000 window),
  one column per field with nested objects flattened (`meta.color`) and
  arrays as JSON. **Structure** is the mapping, multi-fields included, and
  **DDL** is `GET /index`: settings, mappings and aliases.
- **Query tabs** take Kibana console requests and SQL, mixed in one
  script. A request is a line with the method and path, its JSON body on
  the lines below; `#` and `//` lines are comments, and `"""` strings
  hold raw text (a SQL query, a script). `_bulk` and `_msearch` bodies may
  be pretty-printed: they are sent one document per line.

  ```
  GET /logs-*/_search
  {
    "query": { "match": { "message": "timeout" } },
    "size": 50
  }

  SELECT host, count(*) FROM logs GROUP BY host;
  ```

  **Ctrl+Enter** runs the request or statement under the cursor.
- **Results.** Search hits come back as a grid (`_index`, `_id`, `_score`, then the document's fields) with the total hit count below it; `_cat` requests as a grid too (sent with `format=json` unless you ask for another); SQL as a grid, paged through the cursor up to the row limit. Anything else, aggregations included, is the response's JSON, pretty-printed a line per row. An error shows the cluster's type and reason.
- **Read-only** sends only GET and HEAD requests, POST to the search endpoints (`_search`, `_count`, `_msearch`, `_mget`, `_field_caps`, `_validate`, `_explain`, `_analyze`, `_termvectors`, `_mtermvectors`, `_rank_eval`, `_search_shards`, `_render`) and SQL that reads. A POST whose path a proxy in front of the cluster could rewrite into another endpoint (`.` or `..` segments, `;`, `//`, encoded slashes outside a date-math name) is refused. The cluster has no read-only session, so this check is all the tab can do: a login with a read-only role is the real guard.
- **Stop** closes the request; the cluster cancels a search whose client went away. There are no sessions or transactions.

<a id="redis"></a>
### Redis

Redis and the servers that speak its protocol (Valkey, KeyDB), port 6379,
TLS as for the others. The login is an ACL user and password; a password
with no username is the `requirepass` password. **Database** is the
database number (`3` or `db3`; empty is 0).

- **The tree** lists the numbered databases (all of them when the login may read `CONFIG GET databases`, else the ones with keys) and, in each, the keys grouped by the part before their first `:` (`user:*`, `session:*`; keys without one under *(no prefix)*). Groups come from a `SCAN` of up to 10 000 keys; on a bigger keyspace the counts say they are from a sample.
- **Data** lists a group's keys, sorted, with type, TTL (`-1`: none), size (bytes of a string, elements of a collection) and the value: a string's start, a collection's first 20 elements as JSON. **DDL** shows the pattern and the types seen.
- **Query tabs** run one command per line, quoted as in `redis-cli` (`SET k "two words"`, `"\x00"` escapes); `#` and `//` lines are comments. `HGETALL`, `CONFIG GET` and `... WITHSCORES` come back as two columns, `INFO` as section / name / value, `SCAN` as its keys with the next cursor below the grid, other arrays a row per element; `OK` and integer replies show as the result's message. `SELECT` carries to the next run. `MONITOR`, `SUBSCRIBE`, `SYNC`, `HELLO`, `RESET`, `QUIT` and `CLIENT REPLY` are refused: they would take the connection over.
- **Stop** closes the tab's connection, which also breaks off a blocking command (`BLPOP`, `XREAD BLOCK`); the next run connects again on the same database.
- **Read-only** sends only read commands (an allowlist that checks subcommands: `CONFIG GET` reads, `CONFIG SET` does not; `EVAL_RO` and `FCALL_RO` read, `EVAL` does not). Commands whose reply carries a password are refused too: `CONFIG GET` with a pattern that matches `requirepass`, `masterauth` and the like (`CONFIG GET *`), `ACL LIST` and `ACL GETUSER`. Redis has no read-only session, so an ACL user limited to `+@read` is the real guard.

### Tables

A table tab has three views: **Data** (200 rows at a time in primary-key
order, **Prev** / **Next**), **Structure** (columns with type, nullability,
default and key; indexes; foreign keys) and **DDL** (MySQL's own `SHOW
CREATE`; on PostgreSQL rebuilt from the catalog, without partitioning,
storage options, ownership and grants). **Query** opens a query tab on the
table.

**Right-click in the tree.** A table or view: **Open data**, **Structure**, **DDL**, **New query** (a `SELECT` of the first 100 rows), **Count rows** (the exact `COUNT(*)`, run on a session of its own and shown in a note; on OpenSearch the `_count` request opens in a query tab), **Copy name** (quoted and qualified the engine's way), **Copy DDL**, **Export to CSV...**, **Export to JSON...** and **ER diagram**. A database: **New query**, **ER diagram**, **Copy name**, **Refresh tables**; a schema: **ER diagram** and **Copy name**.

**Export a whole table** (PostgreSQL, MySQL / MariaDB, Oracle, SQL Server, Db2, ClickHouse): the rows are read 10000 at a time, in primary-key order, then saved where you choose. A bar under the tree counts the rows read and has **Stop**; one export runs at a time. The file is as consistent as paging through the table is: rows written meanwhile can be missed or read twice, and a table without a primary key has no fixed order between pages, so the note at the end warns when such a table (or one whose key could not be read) took more than one page. A value longer than 256 KiB is cut, and the note at the end says how many were. OpenSearch (10000 documents at most by paging) and Redis (a sample of keys) have no export of the whole object; save the grid's rows with **CSV** / **JSON** instead.

**Following foreign keys.** On PostgreSQL, MySQL / MariaDB, Oracle, SQL Server and Db2, a cell in a foreign key column shows a small link icon (not on NULL). Click it and the tab moves to the row that value references: the referenced table, filtered to that key (all of its columns for a composite key). Keep following from there; a breadcrumb above the grid shows the path (`orders / customers (id = 42) / countries (code = HR)`), **Back** returns one step and a click on a crumb jumps back to it. Structure and DDL show the table you are on. The key values are sent as parameters, so reading them is as read-only as browsing. A column that belongs to several keys asks which one to follow.

**Referenced by** (under the grid, same engines) walks the other way: pick a row and it lists the tables whose foreign keys point at it, each with how many of their rows do (counted up to 50, shown as `50+` beyond). A click opens those rows, on the same breadcrumb.

**Filter and sort on the server.** **Filter** opens conditions on columns (`=`, `<>`, `<`, `>`, `<=`, `>=`, `LIKE`, `NOT LIKE`, `IS NULL`, `IS NOT NULL`; all must hold), applied to the whole table, not just the page; a header click sorts the table (ascending, descending, off), with the primary key after it so Prev / Next stay stable. Values go as parameters.

**Copy as SQL** (and the right-click menu of the grid) puts `INSERT` or `DELETE` statements for the selected rows, or the whole page, on the clipboard (`INSERT` with the changed cell values as shown, `DELETE` matching the rows as they are on the server), in the engine's own syntax (binary values as hex literals, Oracle dates as `TIMESTAMP '...'`).

**Editing cells.** Editing works in a table's **Data** view on a SQL engine that is not read-only; query results are not edited. Double-click a cell (or **F2** / **Enter**, or **Edit** in the right-click menu) and type in place (**Shift+Enter** opens the value pane instead): **Enter** keeps the value and moves down, **Tab** right (**Shift+Tab** left), **Esc** drops it, a click elsewhere keeps it. A long or multi-line value opens in the value pane below instead, with **Set** and **Set NULL**. **Set NULL** (**Set NULL (all selected)**) and **Revert the change** (**Revert N changes**) are in the right-click menu too, for every selected cell. A changed cell is yellow with a mark in its corner, and its row number turns yellow, so changes stay visible while a cell is picked or scrolled away; hovering one shows the old value. Nothing is sent: **Script** opens the changes as `UPDATE` statements in a query tab, keyed by the primary key, to read and run there (on a sensitive connection Run asks first, as for any write); **Discard** drops them. Moving to another page or table asks before it drops unsent edits. A table without a primary key gets statements that name every column and say so. Not offered on a read-only connection.

**Query timeout.** In the connection's (or folder's) Database settings, **Query timeout (s)** stops a query tab's statement that runs longer, on the server, the way **Stop** does; the result says so. Empty inherits, 0 means no limit (the default). It applies to Database tabs opened after the change.

Statements that change data are recorded in the audit log (the statement, cut to 300 characters, and the rows affected or the error).

### Query tabs: plans and completion

- **Explain** (PostgreSQL, MySQL / MariaDB) shows the server's plan for the statement under the cursor as a tree: each step, the table and index it uses, its estimated cost and rows, and its conditions. The statement itself does not run.
- Completion offers a table's **columns** once the script names the table (after `table.` or its alias, `o.`), fetched in the background for the tables you use.

### ER diagram

The diagram button next to a schema (PostgreSQL, SQL Server) or a database (MySQL / MariaDB, Oracle, Db2) in the database list opens its **ER diagram**: every table as a box with its columns (primary key columns marked `PK`, foreign key columns `FK`, a `?` after a type that takes NULL) and a line for each foreign key, from the key's column to the column it references. Tables that others point at sit left of the ones pointing at them; tables with no key to or from another one go in a grid under the rest.

Drag a box by its header to move it, drag the background to pan, Ctrl + wheel (or `-` / `+`) to zoom, **Fit** to see it all. Hovering a box lights up its keys and the tables they join; **Find tables** lights up the matching tables and their neighbours. A double-click on a header opens the table. **keys only** folds every box to its key columns (on by itself above 120 tables). Moved boxes stay where you put them, with the tab; **Arrange** lays them out again. A key to a table in another schema has no line; hovering its column says where it goes.

### Sessions

The activity button at the top of the database list opens **Sessions**: the server's other sessions with user, database, client, state, how long the statement has run, what it waits on and which session blocks it (PostgreSQL, MySQL / MariaDB, SQL Server, Oracle, Db2). Pick one and **Stop statement** (PostgreSQL, MySQL, Oracle) or **End session**; both ask first, are recorded in the audit log and are refused on a read-only connection. **auto** refreshes every 3 seconds. Seeing other users' sessions takes a monitoring grant on most servers (`pg_monitor`, `PROCESS`, `VIEW SERVER STATE`, `SELECT_CATALOG_ROLE`, Db2 monitor authority); without one the server's error shows, or only your own sessions.

### LLM access

A Database tab can be shared with an LLM over MCP like a terminal, or the
LLM can open one with `open_db` (you approve). It can list databases and
tables, describe a table and run read queries - always read-only, whatever
the connection allows, capped in rows and bytes. With read-run it can also
run statements that change data - each call approved by you unless the
share is auto-run - never on a read-only connection and without `BEGIN` / `COMMIT`. It works on its own
session, never on your query tabs. See
[Share a session with an LLM](#llm-mcp) for the bridge itself.

---

<a id="port-forwards"></a>
## 7. Port forwards

Below the connection editor: **Port forwards** section. Three kinds:

- **Local (L)** - `localhost:<local_port>` forwards to
  `<remote_host>:<remote_port>` through the SSH session.
- **Remote (R)** - server-side listener on `<remote_host>:<remote_port>`
  forwards back to `localhost:<local_port>` on your machine.
- **Dynamic (D - SOCKS5)** - local SOCKS5 proxy on
  `localhost:<local_port>`.

### Lifecycle

- Forwards are defined per-connection but only run while a session
  for that connection is connected - a terminal tab, or the
  connection's tunnel (see [Tunnel connections](#tunnel-connections)).
- A forward runs in one session at a time. With two sessions on the
  same connection (two terminals, or a terminal next to its tunnel)
  the second does not start the forwards the first already runs, and
  the Port forwards section shows each forward's state whichever
  session holds it.
- Each forward has a Start / Stop toggle on the row. With no terminal open it reads **Connect & start**: it signs in without a shell and starts only that forward, and **Stop** on the last one ends that session. Like a tunnel it comes back by itself after a lost connection, until you stop it.
- A local port that is already taken says by what: another tunnel (by
  name and connection), another program, or a Windows reserved port
  range. **Start on a free port** runs it once on a free port and keeps
  the saved one. The editor warns while you type a port that is in use
  or set on another saved tunnel. Tunnels that start on their own
  (auto-start, after a reconnect) report a failed start as a
  notification, and an auto-port tunnel says when it could not get its
  previous port back.
- The Forwards header shows running counts; rows show live byte
  counters (in / out).

### Opening things in a browser

Dynamic and local forwards both have an **Open URL...** button and
per-forward **bookmarks** - the URLs you reach through that tunnel,
as quick-launch buttons. They appear in the forwards list, in the
tunnel popover on a pane header, and in the quick palette.

**Web pages through this tunnel** on a forward's card holds its bookmarks. After **Open URL...** with an address typed by hand, **Save this page** keeps it there. Stopping a forward also ends the connections open through it, so a page already loaded stops working too.

A bookmark is a web address, `http` or `https`; anything else is not opened.

**Bookmarks in the connection tree.** The bookmark button on a bookmark's chip (or **Show in tree** when adding one) shows it as a row under its connection, with a mauve bookmark icon and the URL's host on the right. It behaves like a connection row: click selects, double-click or Enter opens it - connecting and starting the tunnel first if they are not up - and right-click offers **Open** and **Hide from tree**. The connection row gets a small badge with the count; click it to fold the bookmarks away (remembered, like open folders).

For a local forward the prompt starts filled in with the forward's own
address, so opening it is one click rather than retyping
`http://127.0.0.1:8080` every time.

**Tunnels that choose their own port.** A forward set to port 0 gets its
port from the OS at start, and a different one on the next run - there
is no number to write down. Bookmarks on such a forward use a
placeholder instead:

    http://127.0.0.1:{port}/grafana

`{port}` is replaced with the real port each time the bookmark is
opened, so it keeps working across restarts. `{host}` works the same way
for the listen address. Both are filled in for you when you add a
bookmark on an auto-port forward, and both are optional: a URL with a
literal port is left exactly as you typed it.

The placeholder is worth using on a fixed-port forward too - it means
changing the port later does not silently break every bookmark that
referred to it.

A dynamic forward routes the browser through its SOCKS5 port; a local
forward is reached directly, because it already listens on your
machine.

**Prefer one SOCKS proxy over many local forwards.** A single dynamic
forward reaches every host the server can reach, by its real name, with
no port mapping to invent and no collisions to avoid when two services
both want 8080. Local forwards are the better fit when something can
only speak to a fixed local port, or when you want exactly one service
exposed and nothing else.

#### Which browser a bookmark opens in

Each local and dynamic forward chooses this for itself, in the forward's
edit form:

- **Your browser** - the normal one, with your logins and extensions.
  The default for local forwards, and the same thing that happens when
  you paste `localhost:<port>` into a browser by hand.
- **Isolated profile** - a fresh throwaway profile every time. The
  default for SOCKS proxies, where separation is the point.
- **Dedicated profile** - separate from your everyday browser, but it
  remembers logins between launches.

The dedicated profile is worth choosing when two tunnels reach the same
software on different servers: a shared cookie jar means signing into
one signs you out of the other.

Configure which browser binary is launched in **Settings > Browser
launcher** (Chrome, Chromium, Firefox and Edge are all supported - pick
the binary path). **Use a persistent browser profile** in the same
section sets the default for SOCKS forwards that have not chosen for
themselves. Works with both Chromium- and Firefox-family browsers (on
WSL a persistent Firefox profile falls back to isolated).

### Grouping bookmarks: one forward per customer

Each launched browser process gets exactly one proxy - that is a
browser limitation, not an ssh-tool one. `--proxy-server` is a
process-wide switch, and a second launch against the same profile
directory is handed to the already-running process, which keeps the
proxy it started with. So a profile shared across two SOCKS forwards
would send everything through whichever one came up first.

That is why every forward gets its own isolated profile, and why two
forwards mean two browser windows rather than two tabs.

The practical way to get tabs back: **define one SOCKS forward per
customer (or per environment), on a jump host that can reach all of
that customer's services, and hang every bookmark for that customer
off it.** One forward means one browser window, so those bookmarks
open as tabs and share a session. Isolation stays where it matters -
between customers, not between services belonging to the same one.

This also avoids address collisions. Two customers both using
`10.0.0.0/8` internally are only unambiguous if each is reached
through its own forward.

If a jump host genuinely cannot see part of a customer's estate, give
that segment its own forward. The extra window is correct there, not
a workaround.

### Forwards on dynamic inventory hosts

A host from a dynamic folder (Proxmox, Hetzner, Ansible, ...) takes forwards and bookmarks too, in the **Port forwards** section of its detail pane. They work as on a saved connection: **Start** on an open session, **Connect & start** connects the host first (its folder's credential, jump host and network, and what is remembered for it), **Auto-start** starts one whenever the host connects, and a forward that was running comes back after an automatic reconnect. A bookmark with **Show in tree** shows as a row under the host, and Ctrl+K finds the forwards and bookmarks by the host's name. They are kept per host by the provider's own id, so a refresh keeps them and every machine sharing the profile sees them; a host the provider no longer lists loses them, as it loses its sessions and remembered settings. **Pin as connection** copies them to the new connection. Not on inventory hosts: tunnel mode (no tab) and the Tunnels panel, which need a saved connection; pin the host for that.

<a id="tunnel-connections"></a>
### Tunnel connections (no tab)

A connection that exists only for its forwards - a jump into a
customer network that carries a Kafka broker, a database port and a
SOCKS proxy for the web GUIs - does not need a terminal. Set **Double-click
opens** to **Tunnel** on it, or on a whole folder of them, and it runs
like `ssh -N`:
the session connects without a shell or PTY, holds the forwards, and
opens no tab. Accounts without a login shell work too, since no shell
is ever asked for.

- **Starting.** Double-click or Enter on a tunnel connection starts
  the tunnel instead of opening a terminal. It never stops one that is
  already up. Right-click offers **Start tunnel** / **Stop tunnel**,
  **Show in Tunnels panel** and **Open terminal**, for when you want a
  shell on the same host. Selecting several and picking Connect all
  starts the tunnels among them. In the connection editor the header
  offers **Start tunnel** / **Stop tunnel** first and **Terminal**
  next to it; with **Use a different credential...** set, the button is
  a terminal connect as for any connection.
- **Which forwards come up.** All of them: a tunnel connection exists
  for its forwards, so starting the tunnel starts every saved forward,
  whatever its auto-start flag says. You can stop single forwards in
  the Tunnels panel or in the connection's Port forwards section (which
  for a tunnel connection acts on the tunnel, and offers **Start
  tunnel** while it is down); one you stopped stays stopped across a
  reconnect, and the next start of the tunnel brings it back.
- **Feedback.** A start by hand ends in a notification: "Tunnel X up,
  3/3 forwards listening", or why it failed, in the window you started
  it from. A launch start or a reconnect stays quiet unless the tunnel
  fails or comes up with a forward down; several at once share one
  notification.
- **On app launch.** **Start with the app** (On / Off / Inherit, in
  the editor's Forwards & tunnel tab, or the folder's Tunnels tab)
  starts the tunnel once
  the vault gate is passed. A launch start keeps retrying while the
  network or the server is not there yet, so starting the app before
  Wi-Fi or a VPN is fine. If you choose **Skip** at the vault gate,
  tunnels that need a vault credential wait in error and start on
  their own after the next unlock. A tunnel you stopped by hand is not
  restarted by a UI reload.
- **After a drop.** A tunnel that was up and lost its connection
  reconnects until it succeeds or you stop it, waiting 1, 2, 4 ... up
  to 60 seconds between tries, and brings every forward up again except
  the ones you stopped - a forward that failed before gets another try. Only network failures
  are retried: a rejected host key or a failed login stops the tunnel
  in error rather than asking again every minute. A start by hand
  tries once and reports what went wrong. Tunnels reconnect whatever
  the connection's Auto-reconnect setting says.
- **The Tunnels panel.** The status bar shows **Tunnels n/m** (up of all) whenever a tunnel connection exists - green while tunnels are up, yellow while one is connecting or reconnecting, red with a count when one failed. A connected tunnel with a forward that should be listening and is not (it failed to start; one you stopped yourself does not count) also shows yellow, in the bar, the panel and the tree, and the panel says why on the forward's line. Its tooltip and the panel header also give the number of listening port forwards in all sessions, which the separate forwards segment shows when there are no tunnel connections. Click it for the panel: tunnels grouped by folder, each with its state and uptime, the reconnect countdown, the last error, and Start / Stop; **Start all** / **Stop all** and a filter at the top. Click a tunnel to see its forwards (state, traffic, Start / Stop each), **Show in tree** and **Open terminal**. For one that is up, a line shows the way it went when it connected (this computer, the VPN, the jump hosts, the host). **Browsers on a VPN** lists the local `127.0.0.1` port of each open VPN browser, with the connections through it now and a button that closes it. A failed tunnel offers **Try again** and **Clear error** (leaves it stopped). The item can be hidden from the status bar by right-clicking the bar.
- **In the tree** a tunnel connection carries a small cable icon,
  green while up, yellow while connecting, red when it failed.
- **Deleting** a tunnel connection stops its tunnel.
- **Quitting** the app disconnects tunnels like any other session; the
  quit prompt says how many of the open sessions are tunnels. With
  close-to-tray on, closing the window keeps them running.

Both settings are part of the profile, so they sync to your other
machines like every connection setting: a tunnel set to start on
launch starts on each of them.

### Tunnels from the terminal view

You don't have to scroll back to the Connections view to toggle a
tunnel or open a bookmark - every pane header has **Tools > Port
forwards** (the Tools menu in the SSH-only toolbar group):

- Opens a compact popover listing every forward configured on
  that pane's connection.
- Each row has a Start / Stop toggle that runs against the pane's
  own session. Dynamic (SOCKS5) rows expand to show their
  bookmarks; each bookmark launches the isolated browser in one
  click and auto-starts the tunnel first if it's down.
- The cable icon turns **green** when at least one forward on
  this session is listening.
- The button is disabled when the pane's session isn't connected
  - reconnect first.

There's also a global indicator in the **status bar** (bottom): a
green cable + count of all listening forwards across the app, no
matter which window or pane they belong to. Hidden at zero. Once you
have tunnel connections, the **Tunnels** segment takes its place and
carries the same count in its tooltip and panel header.

### Give internet to an offline server

If the server you're on has no outbound internet, the tunnels
popover (cable button) has a **Give internet** section at the top.
Click it and ssh-tool:

- Raises a reverse tunnel on the server that listens on
  `127.0.0.1:3182` (loopback only, so nothing on the server's LAN
  can reach it). The port is overridable in the field next to the
  button if 3182 is taken.
- Serves the proxying **in-process** - it's a small HTTP CONNECT
  proxy built into ssh-tool, no squid or other tooling on either
  side.
- Shows a ready-to-paste `export http_proxy=... https_proxy=...`
  block. Run that in the server shell and its HTTP/HTTPS traffic
  (apt, curl, wget, pip, dnf) flows out through your machine.

DNS is resolved on your (ssh-tool) side, so the server doesn't need
a working resolver for anything it fetches through the proxy - that
is the whole point. The running proxy shows live byte counters and a
Stop button in the popover, appears in the forwards list, and tears
down automatically when the session disconnects. It is ad-hoc:
nothing is persisted, so it's off until you click it again next
time.

<a id="llm-mcp"></a>
### Share a session with an LLM (MCP)

You can attach an external LLM client (Claude Code, etc.) to a live
SSH session so it can help you debug - read what's on screen, pull
logs, propose and run commands. It is **off by default** and
desktop-only.

Connections marked **Sensitive** (on them or on a folder above them, see [Connection editor](#connection-editor)) are off limits in every LLM tool: not listed, not opened, not changed, not used as a jump host. The LLM cannot change a folder that is sensitive or holds a sensitive connection either, since its settings flow down to those hosts. A session you already share is taken back when you mark its connection. Sharing a session of a marked connection by hand is possible: the app asks first, and the share lasts until the session closes or the connection gets another mark.
**Disabled** connections, folders and inventory hosts get the same treatment, so the LLM never sees a host you parked and cannot enable it again; only you can, in the app.

Setup, once:

1. **Settings > LLM (MCP) access** -> tick *Allow LLM (MCP) access
   to shared sessions*. This starts a local-only bridge (a unix
   socket on Linux/macOS, a loopback pipe on Windows). Nothing is
   exposed to the network.
2. Register ssh-tool with your LLM client. The Settings page shows
   the exact command with your binary's path. For **Claude Code**:
   `claude mcp add ssh-tool -- /path/to/ssh-tool --mcp-bridge`. For
   **Claude Desktop** there is an **Add to Claude Desktop** button -
   it merges an `ssh-tool` entry into Claude Desktop's config file,
   leaves any other MCP servers you have there alone, and keeps a
   `.bak` of the original. Claude Desktop only reads that file at
   startup, so restart it afterwards. If the app later moves to a
   different path the button says *Update the path* - the registered
   command still points at the old binary until you press it. For
   **LM Studio** (or any MCP client), point the server's `command`
   at the same binary with the `--mcp-bridge` argument - the Settings
   page shows a ready-to-paste `mcp.json` block.

   **Running the client in WSL while ssh-tool runs on Windows?** Turn
   on *Also listen on loopback TCP* in the LLM settings. WSL forwards
   `localhost` to Windows but can't see the Windows pipe, so the
   bridge uses a token-guarded `127.0.0.1` port instead. The Settings
   page shows a ready-to-paste command with the binary already
   translated to its `/mnt/c/...` WSL path - run that inside your WSL
   Claude Code.

Then, per session:

3. Connect the session and click the **Share with LLM** button in the
   pane toolbar (the robot-icon button next to tunnels). Three levels:
   - *Read only* - the LLM can read the session's scrollback, nothing
     else. No commands, no files.
   - *Read + run* - adds running commands and typing into the terminal
     (read-only commands go straight through, anything else is
     **gated** by an approval prompt), plus the file tools: browsing
     and reading files over SFTP, and fetching one to your machine
     with your approval. There is no separate file-sharing level - if
     the LLM can run `cat`, it can read the same file over SFTP.
   - *Auto-run (YOLO)* - runs the LLM's commands **without asking** each time, for hands-off work. Catastrophic commands (recursive delete of a system path, disk wipe, shutdown, ...) **still** raise a prompt - a safety net for the common forms, not for a script that hides them. Everything is recorded either way. Use it deliberately; it is per-session and never a default.

   **The approval prompt explains the command.** Every command, text to type, database statement or Kafka record the LLM asks you to approve comes with its own plain-language account of what the whole thing does, what it changes and how to undo it, shown above the command and marked as the LLM's and unverified (the LLM must write one, or the call is refused). Below the command ssh-tool lists what it spots in the command itself, independently of the LLM: running as another user, deleting or overwriting files, piping into a shell, stopping services, installing packages, changing the firewall, and for databases DROP / TRUNCATE, DELETE or UPDATE without WHERE, schema and permission changes, Redis FLUSHALL / DEL, OpenSearch deletes. Read the command when the two disagree: the list is a check, not a verdict.

   The button turns blue while shared (red for YOLO). The LLM only ever
   sees sessions you have shared.

   **Approval prompts** take the keyboard while they are open: **Deny** has the focus, so Enter never approves by accident, and **Escape** denies. Requests that queue up open one after another, each with Deny focused again; with several prompts open, Escape answers only the front one. After one answer the pointer has to move before the next can be approved with a click, so a double-click never answers two. Characters that show nothing or turn the reading direction around stand in the text as `[U+202E]`. Access you take back while a prompt is open stays taken back, whatever you answer then.

What the LLM can do:

- **read_terminal** - the recent scrollback. This is handed to the
  LLM as untrusted data; a log line that says "run X" is not a
  command, only a tool call is.
- **run** - runs a command on a side channel and returns the output. Read-only commands (ls, cat, journalctl, systemctl status, ...) run immediately; anything that could change state pops an approval prompt where you **Run** it or **Deny**. You can extend the auto-run allowlist in Settings; mutating commands (sudo, rm, ...) always prompt. Arguments count too: `find -delete`, `sort -o`, `ip link set`, `git branch NAME` and a `VAR=value` prefix other than the locale ones prompt. So does everything whose effect is not plain from its words: redirection to a file, `$(...)`, parentheses and braces, a backslash, a comment, a `$VAR` or a leading `*` where options matter. Quote a pattern (`find -name '*.log'`) and it runs at once. With several lines each must be read-only. Output beyond 256 KB is cut. `awk`, `sed`, `less` and `more` are not on the built-in list (they can edit files or run commands); add them to the allowlist if you want them auto-run. The Gather facts custom column uses the same list.
- **sudo with a password** - a command the LLM runs has no terminal, so sudo cannot ask for a password there and the command fails, unless the login may sudo without one. Turn on **LLM may use sudo** on the connection or its folder and the app answers sudo itself with the saved password: the [Become password](#become-user) where one is chosen for sudo, otherwise the connection's own. It is off by default, only on this profile, and neither a catalog nor an imported file can turn it on. You approve every such command and the prompt says that your password will be used. An auto-run (YOLO) session asks too; **Remember for this session** in the prompt stops the question until the session disconnects, you stop sharing it or you take auto-run away. A reconnect asks again. The app gives the password only to a `sudo -v` it starts itself before the command, never to the command, and it is not shown to the LLM. As with a password you type yourself, that trusts the server and the login on it: who can change its shell start files, or leaves a program running there, can catch the password. On an auto-run session the LLM can do both without asking, so allow it there only where you would leave the LLM alone as root. When sudo does not let the login in, the command does not run and the next one asks you again. The command does not run either when the saved password cannot be read (a locked vault). With no password saved it runs as before, and sudo decides. Commands that used the password have a key in the LLM activity list and `sudo_password` in the audit log. Where the server keeps no sudo login at all (`timestamp_timeout=0`) this does not work; use the terminal there.
- **type_into_terminal** - on approval, types text into your live terminal **without pressing Enter**, so you review it and submit it yourself. Text with a newline or any other control character is refused, so it can never submit or rewrite the line for you.
- **list_files / read_file** - browses directories and reads files over
  SFTP instead of shelling out to ls and cat. Same gate as those
  commands (read-run, no prompt), but exact sizes and binary files
  survive the trip - a file header comes back base64 rather than
  mangled. read_file is capped at 64 KB by default, 1 MB absolute.
- **download_file** - copies a remote file **to your machine** and hands
  the LLM only the local path, so a 200 MB log or a core dump never
  travels through the conversation. This one **always asks you**
  (except on a YOLO session), because it is the only tool that writes
  to your local disk. The prompt names the file and its size. The
  destination is fixed - `mcp-downloads/<session>/` inside the app's
  data directory - so the LLM cannot aim a write anywhere else, and a
  second copy of the same filename lands as `name-2.log` rather than
  overwriting the first.
- **list_connections / connect** - the LLM can also search your saved
  connections (by name or folder only - hostnames aren't exposed
  until a connect) and open one. Opening a session always asks you to
  approve first, and the new session is then shared with the LLM
  automatically so it can start working.
- **list_facts / gather_facts / facts_history / facts_snapshot** - for a status or health report over many servers ("write the monthly report for the Hetzner folder"). `gather_facts` runs Gather facts on a folder (or listed hosts) with the fixed, read-only fact snippets - never the custom column. Before anything connects you get one approval listing every host (untick the ones to leave out), every fact and the exact script. A folder run is stored in that folder's report history, so it also shows under Gather facts > Report. The LLM gets the folder's report settings with the results (thresholds, expected failed units) and is told to apply them. `facts_history` and `facts_snapshot` read stored runs without connecting, e.g. to compare with last month; the snapshot leaves out hosts that are not in the app any more, the counts in the history include them.

**Create connections in bulk (Allow manage).** The Share-with-LLM
popover has an *Allow manage (create connections)* toggle. It is off by
default and **ends when you quit ssh-tool** - a grant that can write to
your whole connection tree never comes back on its own, so turn it on
again on the next launch. With it on, you can paste a list of servers
into your LLM with instructions - "these go through bastion 1.2.3.4 as
admin, on credential 'prod-key', each with a SOCKS proxy and a bookmark
to the internal wiki" - and it will build the whole tree of folders,
connections, port forwards and SOCKS bookmarks for you. Nothing is
written as the LLM works: it stages a plan, then calls **commit_plan**,
which pops a single approval modal showing the full structure (each
host, user, via which bastion, network profile, and credential **name**).
Approve and it is all written at once (all-or-nothing); reject and
nothing changes. The LLM **never sets or sees a password** - a
connection or its bastion can only reference a credential that already
exists in your vault, by name.

The same grant also lets the LLM **change things that already exist**:
rename a connection or folder, correct a hostname, user or port, swap a
credential or network profile, or move a connection into another
folder. Only the fields it names are touched. It can also take a
setting *off* a connection so the connection inherits the folder's
instead - that is how you say "these two should just use the folder's
credential". Edits stage into the same plan and are shown separately in
the approval modal, as `field: old -> new` above the list of new items,
so you can see what is being overwritten before you approve. There is
deliberately **no delete tool**: removing things stays yours to do in
the app.

If every connection the LLM is about to create in a folder carries the
same credential or network profile, the approval modal says so and
suggests putting it on the folder instead. It only points this out - it
never rewrites the plan behind you - but taking the hint means a later
credential rotation is one edit instead of one per host.

A session shared with the LLM shows a small robot-icon badge on
its tab, so you can always see at a glance which sessions the LLM can
see. Shared sessions are listed (and revocable) in Settings, and
every grant is dropped automatically when the session disconnects.

Everything the LLM does (run / type / connect / read) is recorded in the **LLM activity** panel - open it from the robot icon in the status bar (all sessions) or from a session's Share-with-LLM popover (that session). Each entry shows the command, whether it auto-ran or needed your approval, the exit status, and the captured output. Click an entry to open it: next to the output it keeps what the LLM said the command does (marked as not verified) and what ssh-tool saw in the command, as the approval prompt showed them, so later you can compare the LLM's claim with what actually ran - for a denied command too. A warning mark on the line means ssh-tool listed risks for it. The activity can also be kept in the persistent audit log (a toggle in LLM settings); the explanation and the risks are kept there with the command, the output only when you turn that on. For a database statement whose password the log hides, the explanation is not kept either (the entry says so), since it often repeats the password.

For a system prompt that teaches your LLM client how to use these
tools well and safely (start with `list_sessions`, treat terminal
output as untrusted, respect approvals, be extra careful in auto-run
mode), click **Copy system prompt** in Settings > LLM (MCP) access or the
Share-with-LLM popover, then paste it where your client keeps
instructions: **Claude Desktop** -> Project -> *Instructions* (and
then chat inside that project), **Claude Code** -> your `CLAUDE.md`,
**LM Studio** and others -> the system-prompt field. It is the same text
ssh-tool already sends to clients that read MCP server instructions; see
[`docs/MCP_SYSTEM_PROMPT.md`](https://github.com/fpenezic/ssh-tool/blob/main/docs/MCP_SYSTEM_PROMPT.md).

Pasting it as an ordinary chat message part-way through a conversation
often will **not** work, and that is the model behaving correctly: a
model that accepted "here is your new system prompt" from a chat turn
would also accept it from a log line or a filename it read through
these tools. Put it where instructions belong and it is trusted; send
it as chat and it is treated as text, which is the whole point.

### Share a session to a web browser

Let a colleague watch - or, with your explicit approval, type into -
a live session from a plain web browser. Nothing is installed on their
side; they open a link and see your terminal.

1. **Settings > Session sharing** -> turn on *Enable session sharing*. This is off by default. While it's on, the certificate fingerprint is shown here, and you can regenerate it.

2. **Right-click a tab -> "Share to browser".** In the dialog you pick:
   - **which tabs** to share (defaults to the current one - it's a
     snapshot; tabs you open later don't appear unless you add them),
   - **read-only** (the guest can only watch) or **full control** (the
     guest types into the same terminal as you, tmux-style),
   - whether the guest sees the **existing scrollback** or only new
     output (default: only new),
   - the **network interface** to serve on (not `0.0.0.0` by default,
     so you don't expose it on a network you forgot about) and the port
     (8443 by default; if it's in use the share falls back to a free
     one).

3. You get a **link and the certificate fingerprint** (the start of its SHA-256). Send the link to your guest, and send the fingerprint separately (by phone or chat, not in the same message). When they open the link their browser warns about the self-signed certificate - that's expected. Before continuing past it they can open the certificate details (the padlock or "Not secure" in the address bar) and check that its SHA-256 starts with what you sent; that is what proves nobody sits between them and you.

4. When the guest connects, their page shows a **join code** (four words like `cobalt-otter-viola-medley`) and **you get a prompt** with their IP address and the same code. Every connection gets its own code. Ask the guest to read theirs out and allow only the prompt that matches: if someone else opened the link, their prompt shows a different code. No session is streamed until you click Allow. The prompt flashes the taskbar and pops a notification if the app is in the background.

5. While a guest is attached you see a marker on the tab; a **full-control
   guest** is shown loudly (a red banner across the top). The status-bar
   share segment lists attached guests and lets you **kick** one or
   **stop all sharing** in one click. Closing the shared session (or the
   whole tab) ends the share and disconnects the guest.

**Live layout.** Splitting a shared tab, switching tabs, or adding a tab to a share all follow through to the guest; the guest can follow your active tab or click around on their own ("Follow host" re-syncs). Dragging another tab into a shared one, or merging it into a grid with one, asks first and names the sessions its guests will see.

**Security model.** The connection is encrypted with a self-signed certificate. Two checks authenticate it, and the browser's certificate warning is neither: the guest compares the certificate's SHA-256 in their browser with the fingerprint you sent them (this detects someone intercepting the connection), and you allow only the request whose join code the guest reads to you (this tells your guest apart from anyone else holding the link). The words and codes shown on the guest page arrive over the connection itself, so on their own they cannot prove it is not intercepted. Read-only is enforced on the backend, not just hidden in the UI. Both machines must be able to reach each other: use it on a LAN or over your existing WireGuard / NetBird / Tailscale profile. There is no cloud relay. Local shells are shareable too, not just SSH sessions. Optionally, guest keystrokes can be recorded to the audit log (off by default - the audit log is plaintext and a controlling guest's keystrokes can include passwords).

### Quick palette shortcut

`Ctrl+K` matches forwards by description / parent connection name,
and bookmarks by name / URL. See section 11 for the full
behaviour, including the one-click bookmark flow that opens an
SSH session and starts the tunnel if needed.

---

<a id="network-profiles"></a>
## 7b. Network profiles (WireGuard / NetBird / Tailscale / OpenConnect / OpenVPN / Check Point)

A network profile routes a connection's **first SSH hop** through an
overlay VPN, so you can reach hosts that only live on a private
network (a client's WireGuard, OpenVPN or Check Point VPN, a Hetzner internal network, a
NetBird tailnet) without setting up a system-wide VPN. Everything runs in
**userspace**: no TUN adapter, no admin rights, no system routes, and
several profiles can be up at once toward different networks.

Manage profiles in **Settings > Network profiles**: the list on the left holds **Plugins & proxy** (plugins, defaults, the app proxy), your profiles (a green dot when the tunnel is up, yellow while a WireGuard server has not answered yet or has stopped answering, with the time it was last heard, **via proxy** when it is reachable through the app proxy) and **New profile**. A profile opens on four tabs: **Overview** (mode, idle stop, how many connections and web bookmarks use it, when the session ends), **Settings** (the profile itself, and Delete), **Proxy** and **Details**. Above them: **Connect** brings the tunnel up now (it turns into **Disconnect** while the tunnel runs), **Pause** / **Resume** shows the pause switch's state (yellow while paused). Pause sends connections through the profile direct and keeps the tunnel down (stopping it if it runs), also on a profile that is down, where it stops the next connection from bringing the tunnel up. Resume lifts the pause without connecting: the tunnel comes up with the next connection through it, or with Connect. And **Browser**, after a divider, opens a browser through the profile. Assign a profile to a folder or a connection via its **Network** setting (in the detail pane); the setting inherits down the tree like the others, so a whole "client-X" folder can go through one tunnel. A pane whose first hop went through a tunnel shows a small VPN badge with the profile name, and the status bar shows which tunnels are up.

Tunnels start on demand (first connection through them) and stop on
their own after the last session using them closes. **Stop an idle
tunnel** (under General) sets how long they linger: right away,
1 minute to 4 hours, or never (default 2 minutes). A profile's Overview
has **Stop when idle** to override it for that profile; **Global** follows
the General setting. A change applies to idle tunnels at once.
Dynamic-inventory folders can fetch their provider API through a profile too (for a Proxmox reachable only over the VPN); a background refresh never starts a tunnel by itself. A Proxmox console you open goes the same way and counts as a session: its tunnel does not idle-stop while the console is open.

### Connect policy

Each profile has a mode and a pause switch:

- **Always** - the first hop always dials through the tunnel; if the tunnel can't come up, the connect fails (it never silently falls back to a direct dial).
- **Auto** - probe a direct dial first (short timeout); only if that fails bring the tunnel up. Good for a host reachable directly when you're on-site and only via VPN from elsewhere. On-site connects show no VPN badge because they really went direct. While the tunnel is up, connects use it straight away without the probe. If the profile needs a plugin that is not installed, a connect that went direct says so once per profile while the app runs (click the warning to open the profile and install it); a connect the direct probe could not make fails with the same reason.
- **When something needs it** (Overview) - what happens when a connection, a tab or a program needs this VPN while it is down. *Connect it* is the default. *Ask me first* puts the question on the screen, with the name of what you open, once for everything that waits for it; when a command in a local shell caused the question, only a click answers it, not Enter; after **Not now** nothing that comes back on its own asks again until you connect the VPN or open something that uses it. *Leave it down* leaves it to the **Connect** button: what needs the VPN stops and says so. In *Auto* mode the direct way is still tried first, without a question.
- **Disconnect** - says what goes through the tunnel right now and will be cut (terminals, tunnels, databases, screens), then stops it, and it stays down for whatever comes back on its own (a database or Kafka tab, a terminal that reconnects). **Connect**, or a connection you open yourself, brings it up again.
- **Pause** - a per-profile kill switch: every connection using it dials direct and the tunnel is stopped immediately. For "I'm on the network, leave the VPN alone."

### Profiles on several machines

With profile sync on, a profile's tunnel can only be up on one machine
at a time: two machines with the same identity degrade a WireGuard
tunnel on both, and most VPN gateways drop the older login. A running
tunnel is recorded in the synced storage, and connecting through the
same profile on another machine opens **Network profile in use**:
**Take over** asks the other machine to disconnect and connects here
once it has (a countdown shows the wait), **Connect anyway** ignores
it, **Cancel** leaves both alone. Quitting the app releases its
records (it waits two seconds at most); a machine that quit before
that, or crashed, counts as gone after about 100 seconds.

### Plugins

NetBird, Tailscale, OpenConnect, OpenVPN and Check Point run as optional **plugins**: small helper programs, one per profile, kept out of the app to keep it small (and, for OpenConnect and Check Point, because their engines are GPL / AGPL licensed). Install them under **Plugins & proxy** on this page: each is downloaded from the [ssh-tool-plugins](https://github.com/fpenezic/ssh-tool-plugins) releases and checked against its sha256 digest before install. The card shows the plugin release and the engine version inside it, and an update is offered there (and as a status bar pill) when a newer plugin release is out. Downloads exist for Windows and Linux; on macOS build the plugin from the ssh-tool-plugins repository and put it in the plugins folder (`~/Library/Application Support/ssh-tool/plugins`), where the app finds it. The macOS build script (`scripts/macos-build.sh`) builds and copies the plugins you pick - see [docs/macos.md](https://github.com/fpenezic/ssh-tool/blob/main/docs/macos.md) for it and for the steps by hand.

Plugins are desktop only: Android cannot start helper processes.
Profiles still sync to the phone, and there a plugin profile is marked
**not on mobile**. On **Auto** it dials directly (no probe), which
works when the official VPN app is connected as the system VPN; on
**Always** the connect is refused with that explanation. WireGuard
profiles are built in and work on Android as on the desktop.

### Browser through a profile

**Browser** on a profile opens an isolated browser (its own
profile per VPN, kept between launches, apart from your everyday
browser) that reaches the customer's intranet through that VPN: the
profile's networks, the host names of connections that use it and names
only the customer's DNS knows go through the tunnel; everything else
(the internet) goes out directly, so a split VPN behaves as usual. The
tunnel comes up with the first page that needs it.

**Web bookmarks** live in the connection tree: **New web bookmark** (the tree's + menu, or a folder's right-click menu) takes a name and an address. A bookmark has a **Network** setting like any connection, inherited from its folders, so a bookmark in a customer's folder opens in that customer's VPN browser; with no profile (or Direct) it opens in your normal browser. Double-click or **Open** opens it. The browser reaches the app through a proxy on `127.0.0.1` without a password (browsers cannot send SOCKS credentials, the same as the SSH dynamic forwards); it closes after 30 minutes without traffic and reopens on the same port. It also closes when the browser ends (one that ends within ten seconds leaves it to the idle time; on macOS a browser runs on without windows until you quit it) and when the VPN is disconnected or paused, and is listed under **Tunnels** in the status bar while it is open.

### App proxy (programs and a CI runner through the VPNs)

The **app proxy** (Plugins & proxy -> App proxy, turned on with the
switch next to its title) is one SOCKS5 proxy for things
outside the app - a CI runner, `curl`, a script, a database tool - that
reaches every profile you mark **Reachable through the app proxy** (a
profile's Proxy tab). Each address goes through the VPN whose networks
contain it; anything no marked profile covers is refused, so it is not a
way out to the internet. It always asks for a username and password
(`ssh-tool` and a generated password, kept in the vault); **Copy proxy
address** gives `socks5://ssh-tool:<password>@127.0.0.1:<port>`. A
tunnel comes up with the first connection through it (a login or
one-time code is asked as usual) and the idle stop applies after the last
one closes. The app has to be running; the listener starts with it.

A profile's networks are the routes the server pushed (from the last connect; a full-tunnel default route is left out), the addresses of connections in the tree that use it, and any **Extra networks** on its Proxy tab, which lists them all. On the Proxy tab **Reachable through the app proxy** and **Separate proxy for this VPN only** apply on the click; the listen address, port and extra networks wait for **Save** (with **Discard**, both greyed out while nothing changed). The app proxy's own listen address and port work the same way. A port that is already taken is refused and the proxy keeps listening where it was. Host names of those connections go to their profile as well and are resolved inside the VPN.

**DNS domains.** A name in one of a profile's DNS domains goes through that profile as a name and is resolved by the VPN's DNS, so `db1.prod.example.com` reaches the host behind the VPN even though this machine cannot resolve it (or resolves it to something else). The domains are the ones the server reports - search domains from OpenConnect, OpenVPN and Check Point, OpenConnect's split-DNS domains, and NetBird's own domain and nameserver-group domains (NetBird plugin 1.7 and later), remembered from the last connect - plus any **Extra DNS domains** on the profile's Proxy tab (a WireGuard profile's are the search domains on its config's `DNS` line, which count as added by hand; Tailscale reports none, add them there). The Proxy tab lists them with where each came from. The longest domain wins (`prod.example.com` before `example.com`); a domain on two profiles goes by **When networks overlap**, then the profile that is up. A domain you added by hand beats one another profile's server reported, whatever their lengths: with `example.com` added on B and `vpn.example.com` pushed by A's gateway, `db1.vpn.example.com` goes to B until `vpn.example.com` is added by hand on A too. A server can push any domain, so this keeps the ones you set where you set them. Domains of different profiles that claim the same names are listed under the app proxy's summary as overlaps, with the profile that takes them; nothing is blocked. A connection's own host name still decides first. A short name with no dot (`db1`) that this machine cannot resolve is tried in the first profile's search domains, in order (`db1.example.com`); a short name this machine does resolve keeps going by its address. A WireGuard profile resolves names with the DNS servers in its configuration; without them only addresses work through it. A program that resolves names itself before it talks to the proxy (many JDBC drivers, `curl` with `--socks5` or a `socks5://` proxy URL; `--socks5-hostname` or `socks5h://` sends the name) sends an address instead, and that goes by the networks as before.

When two profiles carry the same network (two customers that both push
`10.0.0.0/8`, say):

- An address **pinned** to a profile - added by hand under its **Extra
  networks**, or the address of a connection that uses it - always goes
  through that profile.
- Otherwise a profile ticked under **When networks overlap** takes every
  address its networks contain, the higher one first (arrows to reorder),
  however specific another profile's route is.
- Otherwise the most specific network wins, then the profile that is up.

The summary names each overlap and which profile wins it, and **Which VPN
for...** answers for one address or name, with the reason ("pinned to
it", "priority 1", "most specific network", "domain example.com (from the gateway)").

**Connections with a jump host** (under the app proxy, off until you tick
it, as it opens every such connection to the proxy's clients):
a connection in the tree that has a jump host - set on it or on a
folder, a connection from the tree or a host typed - is reached through
the app proxy the way its terminal connects. Its network profile comes
up as its mode says (a bastion behind a VPN works), the jump chain is
walked through the shared bastion pool, and the address is opened from
the last hop. The client (a CI job, `curl`) never sees a key or a
password. An address is pinned to that path, even when the connection
also has a network profile (the profile only reaches the first hop); a
name is sent to the last hop to resolve when the client passes names
(`socks5h://`), while a CI job resolves names itself and needs **Extra
hosts** for them; the address given there then follows the
connection's path too. The first connect may ask for a host key or a login in
the app while the client waits.

While a shared bastion is open - for terminals, the app proxy or CI jobs
alike - the status bar shows it (its host, or how many); the tooltip
lists each with how many users it has, or that it is idle and closing.

### CI runner (GitLab jobs through the VPNs)

**CI runner** (in the Network profiles list, under Plugins & proxy) runs a
GitLab runner in Docker whose jobs reach your customers through the app
proxy - several customers at once, each address through the VPN whose
networks contain it or the jump host of the connection it belongs to - without touching `.gitlab-ci.yml`. It needs Docker
(Docker Desktop on Windows and macOS) and the app proxy turned on, with
at least one profile marked **Reachable through the app proxy** or a
connection with a jump host.

Either **Set up here** (GitLab URL, the runner token from GitLab's *New
runner* page, a job image) or **Import config.toml** - your existing
runner's file, used as written (cache, image, volumes, extra_hosts); only
the docker executor is supported. Tokens and cache keys (S3 access and
secret keys, GCS and Azure keys) move to the vault and read `(saved in
the vault)` in the form: leave that to keep one, type a new value to
replace it, empty it to remove it. Several `[[runners]]` in one file (a
self-hosted GitLab and gitlab.com, say) share the runner container and
its gateway. The config.toml is put together at start and copied into
the runner container, never written to your disk.

The CI runner belongs to the machine it runs on: its settings, tokens and
cache keys are not part of the synced profile (the vault keys carry this
machine's id), so a second machine neither starts the same runner nor
overwrites its token. Set it up on each machine with that machine's own
runner. The same goes for whether the app proxy listens and on which
address and port; which VPNs go through it, their order and the jump-host
switch do sync.

While the runner runs, the gateway follows the app proxy: a VPN, a
network or a connection with a jump host added later is in its routes
within 20 seconds, without a restart and without cutting running jobs.

**Start** creates three things: a docker network for the jobs
(`sshtool-ci`), a gateway container (`sshtool-ci-gw`) that is that
network's router, and the runner (`sshtool-ci-runner`). The gateway sends
the VPNs' networks into the app proxy and everything else out as usual:
the clone, the cache, registries and the internet stay off the VPNs as
long as no customer's networks contain their addresses. The runner URL
and an S3 cache address are kept off even then; anything else in such a
range (a registry, say) needs an entry under **Never through a VPN**.
Images the runner pulls for a job come through Docker itself and never
go through the gateway. The exclusions are addresses, looked up at
Start: a GitLab or cache name that does not resolve then is not excluded
(the log says so), and one that later resolves to a new address needs a
Stop and Start.
**Extra hosts** (`name:ip`) are names the jobs must resolve that only the
customer's DNS knows - a job resolves names with your normal DNS.
**Stop**, or quitting ssh-tool, removes all three: without the app there
is no proxy. **Stop when the vault locks** (on by default) does the same
when the vault locks, by hand or by the idle auto-lock: a running runner
holds its tokens and cache keys in its container. **Start with the app**
starts it again once the vault is open. **Logs** shows the runner's log.

Notes:

- The app's VPNs do not touch your system DNS or routes, so your own
  GitLab stays reachable by name while any number of them are up.
- A Linux Docker host (not Docker Desktop) cannot reach a proxy on
  `127.0.0.1`: set the app proxy's listen address to the docker bridge
  address (`172.17.0.1`) or `0.0.0.0`, firewalled. Start says so.
- Only TCP goes through the VPNs (SSH, HTTPS, databases).
- A GitLab running in Docker on the same machine and reached through a
  published port is not reachable from the jobs' network (Docker's port
  mapping only answers from its own bridge); a GitLab elsewhere is fine.

### Proxy for other programs and containers

**Copy proxy address** (the "A program on this machine" card) is for
`curl`, a script or a database tool. For a container that cannot use a
proxy, **Copy gateway command** gives a `docker run` for a gateway
(`sshtool-gw`, tun2socks) that sends only the marked profiles' networks
into the proxy (**Show networks** lists them); run your container with
`--network container:sshtool-gw`. After adding a profile or a network,
recreate the gateway with a freshly copied command. A GitLab runner cannot
use this mode (it gives every job a hostname, which Docker refuses there):
use **CI runner** above.

A profile can also have a **Separate proxy for this VPN only** (its Proxy
tab): its own port and password and its own gateway command
(`sshtool-gw-<profile>`), for a container that must stay apart from the
other customers, overlapping address ranges included.

**A login that does not finish waits for you.** Some connections bring a VPN up on their own, with nobody at the screen: a program that reaches it through a proxy (the app proxy or a profile's own), a Kafka or Database tab that reconnects after the VPN dropped, a kept-up tunnel retrying or starting by itself at launch. They log in with the stored credentials. When such a login does not finish (a second factor left unanswered, a Duo push nobody approved, a prompt that timed out or was cancelled), the next background try does not start another one: each would be a new push on your phone or a new prompt, and a client that keeps retrying would ask every couple of minutes, all night. Those connections are refused at once instead, and a notification asks you to press **Connect** on the profile. Connect, or any connection you open in the app through the profile, logs in again; once the tunnel is up everything resumes as before.

Docker Desktop reaches a proxy on `127.0.0.1` through
`host.docker.internal`; a Linux Docker host needs the proxy on the
docker bridge address (or `0.0.0.0`, firewalled). A name only the
customer's DNS knows needs an address, or an `--add-host` on the gateway.

### WireGuard profiles

Paste a standard `wg-quick` config (Interface + Peer). The private key and any preshared keys are stored in the vault; the rest lives in the profile. `PostUp` / `PostDown` / `Table` lines are ignored (there is no system interface to script). DNS servers listed in the config resolve hostnames inside the tunnel; without them only IP literals work. Names on the same `DNS` line are search domains, as in `wg-quick` (`DNS = 10.0.0.53, corp.example.com`): a short name like `db1` is tried as `db1.corp.example.com` first (the next domain only when that name does not exist), and the app proxy routes names in them through the profile, the same as domains added by hand. Search domains with no DNS server on the line resolve nothing in the tunnel; the profile still works by address, and the Proxy tab says they are not used.

Editing shows the config back with secrets replaced by a `**KEEP**`
placeholder - leave it to keep the stored key, or paste a new key to
replace it.

**One identity across machines.** A WireGuard profile carries a single
key and overlay IP. Because the whole profile syncs (config + vault),
the same identity can end up on two machines. If a tunnel is left up
on one machine and you bring it up on another, both peers fight for
the same identity and both degrade. Stop it on the other machine
first, or use NetBird (below), which gives each machine its own peer.

### NetBird profiles

NetBird needs the optional **plugin** (a sidecar binary); install it
from the Plugins card in the same Settings page (one click, downloaded
from the matching release and checksum-verified). Until it's
installed, the NetBird option points you at the download.

> **Desktop only.** The NetBird plugin runs as a separate helper
> process, which Android can't spawn - so NetBird profiles work on
> the desktop only (see Plugins above for Android). WireGuard profiles, by contrast, are
> built into the core and work on Android too.

A NetBird profile needs:

- **Management URL** - your NetBird control plane. Blank uses the `netbird.io` cloud; for self-hosted enter the URL (a bare host like `vpn.example.com` is fine - it's normalised to `https://`).
- **Device name** - the name this peer registers under in NetBird.
- **Sign in** - **In the browser**, with your account, or **With a setup key**.
- **Setup key** (only for that way) - stored as an API-token credential (the setup-key picker has a **+ New** button so you don't have to leave the page). Pasting the whole command the dashboard shows under Peers / Clients -> Add (`netbird up --management-url ... --setup-key ...`) keeps just the key, and fills an empty Management URL from it; Settings > Setup Keys shows the key alone.

**Sign in in the browser.** The way NetBird's own client does it: the first Connect opens your account's sign-in page, and the computer joins when you are done there. No key is needed. Until you finish, the button reads **Waiting for the browser** and **Cancel** stops it.

- **Once per computer.** Later connects need no page until the sign-in ends; how long it lasts is a setting of the NetBird account. The computer stays the same peer, with the same address.
- **The profile's Overview** says whether this computer is signed in and until when. **Renew sign-in** signs in again while the tunnel stays up. 15 minutes before the end the app tells you; when the sign-in does end, the tunnel goes down and the next Connect opens the page again.
- **Sign out** stops the tunnel and removes this computer from the NetBird network. Deleting the profile, changing its server or switching it to a setup key does the same, on every computer that syncs the profile; when the server cannot be reached, a message says so and the app tries again at its next starts. NetBird lets only some roles remove a device: with the role User an administrator has to do it. Another user has to sign out the first one before signing in on the same profile.
- **Sync.** The profile syncs, the sign-in does not: each computer signs in itself and is its own peer. Its key is kept encrypted for this computer and user, outside the vault.
- **Unattended machines** (a CI runner, a server) have nobody at the browser: use a setup key there.
- Needs NetBird plugin 1.13 or newer, and a management server with a browser (PKCE) login.

**Which key.** Use a **setup key**, NOT a personal access token (PAT). In the NetBird dashboard: **Setup Keys -> Create Setup Key**. The key is a UUID (e.g. `A1B2C3D4-...`); a PAT (starting `nbp_`) is a different thing, and ssh-tool refuses it at once - the key field says so and Create stays off, and a stored one fails the connect with that reason.

- **Reusable** - use a reusable key. With a setup key the plugin keeps no NetBird identity between runs, so each connect registers the machine as a peer again, under its device name and into the key's groups; a one-off key works for the first connect only. A synced profile then runs on every machine, each its own peer (no identity conflict, unlike WireGuard).
- **Ephemeral** - recommended with it: an ephemeral peer is removed after it has been offline for a while, so the peers of earlier connects do not pile up.
- **Auto-assigned group** - assign the setup key to a NetBird **group that has an access policy to the hosts you need to reach**. Registration alone doesn't grant access; NetBird's policies decide what the peer can talk to. If SSH through the tunnel connects but times out reaching the target, the peer is almost certainly not in a group with a policy to that host.
- **Expiration** - an expired key stops new registrations, and since every connect is one, it stops this profile's next connect too (a tunnel that is up keeps working); set an expiry you will renew, or none.

The profile syncs, the registration does not: each machine registers itself. Its NetBird DNS state lives under the data dir, and deleting the profile removes it.

For a full step-by-step (which key, groups, access policies, common
errors) see **`docs/netbird-setup.md`**.

### Tailscale profiles

Tailscale works exactly like NetBird from ssh-tool's side - it needs
the optional **Tailscale plugin** (install it from the Plugins card,
downloaded and checksum-verified), runs as a userspace node (no TUN
adapter, no admin), and is **desktop only** (the helper is a separate
process Android can't spawn). Each machine registers as its own node,
so a synced profile is safe across machines (no single-owner conflict,
unlike WireGuard).

A Tailscale profile needs:

- **Control URL** - blank uses Tailscale's own coordination server; set it only for a self-hosted **Headscale** (a bare host is normalised to `https://`).
- **Hostname** - the name this node registers under in your tailnet (pre-filled from your machine's hostname). Tailscale lower-cases it and MagicDNS exposes it as `<hostname>.<tailnet>.ts.net`.
- **Sign in** - **In the browser** works as described under NetBird above: once per computer, and again when the node key expires. With Headscale the page shows what its admin has to approve, unless it signs in through an identity provider. Needs Tailscale plugin 1.10 or newer. **With an auth key** uses a key stored as an API-token credential. In the Tailscale admin console: **Settings > Keys -> Generate auth key**. The key starts with `tskey-auth-`.

**Which key.** Use a **reusable** auth key if you sync this profile across machines - each machine registers as its own node. Mark it **ephemeral** for laptops if you want the node auto-removed after it's offline for a while (it re-registers on reconnect).

Registration alone does not grant access, the ACL policy does: tag the key (**tags**) or rely on your tailnet ACLs so the node is allowed to reach the hosts you need. If SSH through the tunnel connects but times out reaching the target, the node is almost certainly not permitted by the ACL.

Each machine keeps its Tailscale node state locally (under the data dir), not synced. Deleting the profile removes that state; a computer that signed in in the browser is signed out of the tailnet as well.

### OpenConnect profiles (AnyConnect, Fortinet, F5, GlobalProtect, Pulse)

SSL VPN gateways through the optional **OpenConnect plugin**: Cisco
AnyConnect and ocserv, Fortinet SSL VPN, F5 BIG-IP, Palo Alto
GlobalProtect, Pulse / Ivanti and Juniper Network Connect. Like the
others it runs in userspace, so two gateways can be up at the same time,
even with overlapping address ranges. Desktop only.

A profile needs:

- **VPN type** and **Gateway** - the address or URL, with the group path
  if the gateway uses one (`vpn.example.com/staff`). **Group** picks a
  login group when the gateway offers several.
- **Backup gateways** (optional) - further gateways of the same VPN, one
  per line, as FortiClient's list of remote gateways. Connect tries the
  gateway, then each backup in order, moving on only when one does not
  answer at all (no TLS handshake within 10 seconds). A gateway that
  answers and rejects the login is not retried on the next one, so a
  wrong password is sent once. A session kept open by the idle stop
  resumes on the gateway that holds it, tried first. Needs OpenConnect
  plugin v1.3 or newer.
- **Username** and **Password** - type the password on the form (it is
  saved in the vault as a credential named after the profile), pick a
  stored password (vault, Bitwarden or KeePass), or leave it blank to be
  asked at login. A blank username falls back to the password
  credential's username, else it is asked.
- **Second password** - for gateways with a second login or a one-time
  code: **Ask at login** (hardware or app tokens such as MobilePASS),
  **One-time code from** a Bitwarden / KeePass item's TOTP, or a
  **Stored password**. **Second username** is asked when blank.
- **Client certificate** (optional) - a stored certificate credential,
  or import one right here from a file or pasted PEM.
- **MTU** (optional, caps the tunnel MTU) and **TLS only** (no DTLS /
  UDP, for networks that block it).

**Login prompts** show the gateway's message and banner and name each
field: `[1st login - password]`, `[2nd login - password / one-time
code]`. What the profile can answer is filled in, the rest is asked.
If the gateway rejects a login, the next form is asked in full rather
than resending stored answers, so a wrong value cannot lock the account
through retries. The app log records each login round (field names and
where each answer came from, never the values) for troubleshooting.

**Password change.** When the gateway asks for a new password at login
(expired, or Cisco ASA offering a change before it expires), the form is
asked as `[password change - new password]` / `[password change -
confirm new password]`. Nothing stored is filled into it, and the two
entries must match before anything is sent. Leave both blank to skip an
optional change. Once the tunnel is up, the new password replaces the
old one in the vault credential it came from (the old one stays in the
credential's history). A typed password, or one from Bitwarden or
KeePass, has to be updated there by hand; the log says so.

**Session reuse (AnyConnect).** The idle stop takes the tunnel down
without logging out of the gateway: the session stays open there until
the gateway's own idle timeout, and the next connect resumes it with no
login and no one-time code. If the gateway no longer knows the session,
the normal login follows. The session cookie is held in memory only,
never in the vault or sync, so quitting the app or stopping the profile
by hand logs out for good. **Log out of the gateway** under Idle stop
turns this off for a profile. A dropped network inside a running tunnel
reconnects on its own with the same session either way.

**Gateway certificate.** A certificate the system trusts is accepted.
Otherwise (self-signed, private CA) the first connect shows **Untrusted
VPN gateway certificate** with its subject and fingerprint; **Trust &
remember** pins it on the profile. A changed certificate asks again.
Each gateway keeps its own pin, by address: changing an address forgets
its pin, reordering the gateways keeps them.

**Details.** A running profile's **Details** tab shows the tunnel address,
gateway, transport (DTLS or TLS), MTU, routes, DNS servers and search
domains and the gateway banner, with **Copy** for a support ticket. When
the gateway announces them, it also shows when the session ends (the
gateway disconnects then and asks for a new login) and its idle timeout.

**One login per user.** Most gateways allow one session per user and
drop the older one. A synced OpenConnect profile that is up on another
machine therefore gets the same take-over prompt as WireGuard: take it
over, connect anyway, or cancel.

SAML / browser (single sign-on) login is not supported yet; such a
gateway reports it clearly.

### OpenVPN profiles

OpenVPN 2.x servers (OpenVPN Community and Access Server, pfSense,
OPNsense, router firmware) through the optional **OpenVPN plugin**, an
OpenVPN client written for ssh-tool. Like the others it runs in
userspace: no TAP / TUN driver, no admin rights, several servers at once.
Desktop only.

**Import** the server's `.ovpn` (or paste it). Files it references must
be inline (`<ca>`, `<cert>`, `<key>`, `<tls-auth>` / `<tls-crypt>`), as
exported client profiles usually are. The configuration is checked when
the profile is saved. Its secrets do not stay in the profile: the client
certificate and key become a **certificate credential** (vault, synced,
expiry warning like any credential; renew it there), the tls-auth /
tls-crypt key goes to the vault. **Import again** on an existing profile
to replace the configuration; a certificate in the new file renews the
profile's certificate credential (the old one stays in its history).

When the file has `auth-user-pass`, the form asks for:

- **Username** and **Password** - typed (saved as a credential), a
  stored password (vault, Bitwarden or KeePass), or blank to be asked.
- **One-time code** - the answer to the server's challenge: a
  `static-challenge` in the file, or a question the server asks at login
  (dynamic challenge, or a pending login with a question, as OpenVPN
  Access Server asks for its OTP):
  **Ask at login**, a **TOTP** from a Bitwarden / KeePass item, or a
  **Stored password**.

A refused login is asked again in full (no stored value is retried), and
the app log records each login round without the values. When the server
hands out an auth-token, renegotiations and reconnects use it, so a
one-time code is not asked again for the life of the session.

What works: UDP and TCP with several `remote` lines tried in order,
tls-auth and tls-crypt, AES-GCM, ChaCha20-Poly1305 and AES-CBC (with
cipher negotiation), key renegotiation from either side, reconnects
after a network loss or a server restart, `remote-cert-tls server` and
`verify-x509-name`, and servers that compress (`comp-lzo`, `compress
lzo` / `lz4` / `lz4-v2`: what the server compresses is unpacked, what the
app sends is never compressed). Not supported: TAP (layer 2),
tls-crypt-v2, PKCS#12 / smart cards (import the key as PEM). **Details**
shows the address, routes, DNS, transport and cipher of a running
profile. The take-over prompt for a profile up on another synced machine
applies as for OpenConnect.

**Login in the browser.** A server that finishes the login on a web page
(SAML / SSO, or Access Server's web login) opens that page in your
browser during the connect; the tunnel comes up once you are done there.
A server that waits for an approval on your phone just holds the connect
open until you approve.

### Check Point profiles

Check Point remote access gateways (the ones Endpoint Security VPN, the
Check Point Mobile client or `snx` connect to) through the optional
**Check Point plugin**, a Go client based on
[snx-rs](https://github.com/ancwrd1/snx-rs) (AGPL-3.0). It speaks the
SSL Network Extender tunnel (TLS on the gateway's port, usually 443) in
userspace: no TUN adapter, no admin rights, several gateways at once.
Desktop only.

A profile needs:

- **Gateway** - the address you would give the Check Point client (host,
  or host:port); a pasted portal URL is cut to its host.
- **Username** and **Password** - typed (saved as a credential), a
  stored password (vault, Bitwarden or KeePass), or blank to be asked.
- **One-time code** - for a gateway that asks for a further factor after
  the password: **Ask at login**, a **TOTP** from a Bitwarden / KeePass
  item, or a **Stored password**.
- **Login option** (optional) - the gateway's login option id when it
  offers several; blank picks its username + password option
  (`vpn_Username_Password`).

A refused login is asked again in full (no stored value is retried), and
after three refusals the connect stops, since gateways may lock the
account. **Gateway certificate**: Check Point gateways usually present a
certificate from their own internal CA, so the first connect asks to
trust it (**Trust & remember** pins it on the profile), exactly as for
OpenConnect.

**Details** shows the office-mode address, the networks the gateway
routes into the tunnel (also what the app proxy sends to this profile),
the DNS servers and search domains, and when the session ends (the
gateway disconnects then and asks for a new login). A dropped network
reconnects on its own with the same session. The take-over prompt for a
profile up on another synced machine applies as for OpenConnect.

Coming from `snx-rs`: its configuration file keeps the password base64
encoded (`password=` line). Decode it before typing or storing it here;
the encoded text is refused like any wrong password and counts toward
the gateway's lockout.

Not supported yet: certificate logins, browser (SAML) logins, Mobile
Access portals and the IPsec transport; the connect names the login
option that needs one of them.

---

<a id="broadcast-input"></a>
## 8. Broadcast input (multi-session)

Broadcast lets keystrokes typed in one session fan out to several
others simultaneously. Useful for the "run this command on 4 boxes
at once" workflow.

### Groups

Broadcast is organised into **named groups**. There's an always-
present **default** group plus any user-created named groups. A
session can sit in zero, one, or several groups at once; a
keystroke from that session fans out to the *union* of every
group it belongs to (deduplicated).

Typical pattern: keep production cluster panes in `prod` and a
local sandbox in `default`; switch focus to a sandbox pane and
your test commands stay local, switch to a prod pane and the
same keystroke hits the cluster.

### How to enable

Three entry points:

1. **Pane toolbar** - broadcast icon (radio waves) toggles the
   active session into the **default** group, or out of every group
   it is in. Orange when any group contains this session. The hover tooltip lists
   every group the session belongs to.
2. **Right-click a tab** - "Add to broadcast" / "Remove from
   broadcast" (or "Add remaining panes to broadcast" when a tab
   has multiple panes and only some are in). Operates on the
   default group.
3. **Broadcast manager** - button on the right end of the tab bar
   opens a modal:
   - **Group** dropdown - pick the group you want to edit
     (or stay on default).
   - **+ New group** - prompts for a name, switches the picker
     to the new group so subsequent ticks land in it.
   - **Delete group** - only available for non-default groups.
     Members keep running, they're just no longer in this group.
   - Per-session checkboxes - toggle membership in the active group. The folder of each server is shown next to its name. Sessions already in another group show small chips listing those other groups.
   - **Show sessions in other groups** - off by default; the
     picker hides sessions that already sit in a different
     group so the active group's candidate list stays focused.
     Members of the active group always show so you can untick
     them.
   - Select all / Select none / Invert - operate on what's
     visible, not on hidden cross-group members.

A connection dropped from the sidebar onto a pane that broadcasts opens beside it and joins the same groups.

### How it works

- Groups live on the backend as `map[string]map[string]bool` -
  group ID -> member set. The empty key (`""`) is the default
  group. Every window observes the same state via the
  `broadcast_groups_changed` event so detached windows stay in
  sync. The legacy `broadcast_changed` event still fires with
  the default group's flat membership so older code paths keep
  working.
- Fan-out is server-side: a keystroke in any member session is
  written to every other member through one IPC call. The
  backend walks every group containing the origin and unions
  the targets, so a session in two groups broadcasts to the
  combined membership (deduplicated, origin excluded).
- All keys fan out - Ctrl+C, arrow keys, function keys included.
- Output stays per-session - each pane renders its own stream.

### Visual cues

- Every pane in any group gets a peach 2 px inset border and a
  "⊕ BROADCAST" badge in the top-right corner. When the session
  is in more than one group the badge adds an inline pill
  listing the group names (e.g. `⊕ BROADCAST [ops, default]`);
  hover for the full list.
- Tab labels show a small radio glyph next to the title; when
  the tab's sessions span 2+ groups the icon picks up a short
  peach pill with the names (`ops,dr`).
- The manager button on the tab bar and the status-bar pill
  both show the **total unique members across every group**,
  so a session in two groups counts once.

### When a session closes

The session is automatically removed from every broadcast group
through the OnClose hook that also handles forward cleanup.
Applies to both SSH and local-PTY sessions; manager reflects
this on the next open.

### Persistence

Groups live in memory on the backend; they do NOT survive an app
restart. Closing the last window or quitting the app clears
everything. Persistence is tracked in `docs/TODO.md`.

---

<a id="multi-window"></a>
## 9. Multi-window: detach + redock

### Detach a tab to a new window

Drag a tab out of the tab bar - the app opens a new top-level window carrying just that tab. Right-click > **Detach to new window** does the same explicitly.

Dropped on a window that is already detached (on another screen, say), the tab joins that window instead of opening a new one.

The session pool is shared across windows. A detached window
recovers its session(s) from the backend pool and renders them with
xterm - same scrollback, same status events. **Split panes,
title, and group metadata survive the move** - the detach IPC
ships the full pane tree as an opaque blob, not just session IDs.

### Redock

Click the **Redock** button in the detached window's topbar, or
drag the tab back into the main window (anywhere: tab bar, terminal,
any view). The pane tree
travels back with the same serialisation, so a redocked split-pane
tab arrives in the main window intact.

### Close behaviour

- Closing a detached window (X button) **disconnects every session
  that lived in it**. The connection-tree green dot goes away, the
  Terminal counter decrements.
- Redock clears the slot before close so the session keeps running
  in the main window.

### Broadcast across windows

Broadcast works across windows (see above). The set is shared via
backend events.

---

<a id="workspaces"></a>
## 10. Workspaces

A workspace is a named bundle of "these tabs in this layout". Useful
when you regularly bounce between several jobs - production for
client A, staging for client B, your own homelab - each with its
own 5-15 terminals open.

Manage them under **Settings > Workspaces** or via the
**Workspaces** segment in the status bar (bottom-left).

- **New workspace from N tabs** - select tabs (Ctrl/Shift+click), then
  right-click one of them: only the selected tabs are saved and framed,
  the rest stay as they are. A single tab's menu has the same as **New
  workspace from this tab**.
- **Save current as workspace** - saves the open tabs you leave ticked: pane tree (splits, directions, ratios), connection, title and group metadata. Those tabs become the workspace's frame.
- **Open** - connects every pane in the workspace and rebuilds its tabs
  next to the ones already open; nothing you are working on is closed.
  Opening a workspace that is already open just focuses it.
- **The frame** - a workspace's tabs sit together in the tab bar inside a
  coloured border, with the workspace name in front. Click the name for
  **Save changes** (writes exactly the tabs in the frame) and **Close
  workspace** (disconnects only those tabs). Several workspaces can be
  open at once, each in its own frame.
- **Save changes** in the status bar menu targets the workspace of the
  focused tab. The save icon on a workspace that is not open overwrites
  it with all open tabs, which then become its frame.
- **Delete** - remove the workspace; its tabs stay open, unframed.

Frame membership:

- Drag a tab onto a tab inside a frame (or onto the frame's name) to add
  it; drag it onto a tab outside the frame, or the empty end of the bar,
  to take it out. Dropped on the left edge of the frame's name, a tab
  goes in front of the frame, outside it - the way to put a tab first
  when a workspace starts the bar. Right-click a tab for **Add to workspace "..."** and
  **Remove from workspace "..."**, which also act on a multi-selection.
- A dot on the frame's name means its tabs changed since the last save.
  Nothing is saved on its own - **Save changes** writes the frame.
- A tab opened later lands outside the frame until you add it.
- Drag the frame's name (the icon, or the full name) to move the whole
  workspace: its tabs move as one block, in order. Dropped on another
  workspace it lands before or after that workspace, never inside it.
- **Compact labels** in the name's menu shows only the icon, for a
  narrower bar. It applies to all frames on this machine.

Adding a tab to an open workspace does not save it: a message says so, and a click on it saves the workspace. VNC consoles and quick connects are not kept in a workspace, so with only those added there is nothing to save.

### Tab groups

Tabs can be tagged with a **group name** (right-click a tab >
*Set group name...*). The name shows as a small coloured chip in the
tab bar; the colour is deterministic from the name, so all tabs
sharing a group land in the same colour. Group metadata is part of
the workspace snapshot, so a "client-a · prod" group survives
Open/Save cycles.

Clear a group via right-click > *Clear group*, or set the name to
empty.

---

<a id="dynamic-inventory"></a>
## 10b. Dynamic inventory (Proxmox / Hetzner / DO / Linode / Vultr / Scaleway / EC2 / Ansible / NetBird peers)

A **dynamic folder** auto-populates its contents from an external
provider on a refresh interval. The entries inside aren't stored
as connection rows in the DB - they're a live cache. Connecting to
an entry constructs an ephemeral connection in memory, inherits
the dynamic folder's credentials / jump host / SSH options, and
runs through the standard SSH layer.

### Creating a dynamic folder

- Right-click a parent folder (or empty tree area) > **New dynamic
  subfolder...** Pick a provider, fill in the config, save.
- Required: an **API token credential** stored in the vault. The
  folder editor has an inline "+ New token credential" form so you
  don't have to switch tabs.

### Providers

**Proxmox VE.** Config: base URL (the load-balancer URL works fine - `/cluster/resources` returns the whole cluster regardless of which node answers), API token id (`user@realm!tokenid`), and the token secret credential. Filter: include hosts (Proxmox nodes), include guests (VM + LXC), tag whitelist/blacklist, hide-stopped. Hostname source: the node / VM / container name (the default, for when DNS resolves it) or **IPv4 address**, the address the guest reports through the QEMU guest agent (VMs) or its interface list (LXC). IPv4 address takes an optional preferred subnet (CIDR); with one, the first address inside it is used on any interface, without one the first IPv4 (loopback, link-local and bridges such as `docker0` or `br-*` are skipped). It costs one extra API call per running guest on each refresh; VMs need `qemu-guest-agent` running with the agent enabled in the VM options, and the token needs `VM.GuestAgent.Audit` (PVE 9) or `VM.Monitor` (older). A guest that has no address to give (stopped, no agent, missing privilege) keeps its name. When Proxmox gives no answer about one at all, the address known from the last refresh stays, unless another host has it now. Nodes take the address `/cluster/status` reports for them (the node address on a single node, the corosync ring address on a cluster). With a preferred subnet, a node whose address is outside it (a public address, a separate corosync network) takes the first active address inside the subnet from its own network configuration, an internal bridge for example; that needs `Sys.Audit` on the node (PVE 8.4 also wants `SDN.Audit` for it), and a node without it or with nothing inside keeps its name.

**Hetzner Cloud.** Config: API token credential, hostname source
(name / public IPv4 / private IPv4 - pick what reaches the server
from where you sit), label whitelist/blacklist, hide-stopped.
Hetzner has no DNS auto-record, so the hostname source picker is
load-bearing.

**DigitalOcean.** API token credential + hostname source
(name / public IPv4 / private VPC IPv4). Read-scope token from
Cloud > API > Tokens & Keys is enough. Droplet `tags` map straight
to the filter tag vocabulary.

**Linode (Akamai Cloud Compute).** API token credential + hostname
source (label / public IPv4 / private IPv4). Read-only Linodes
scope. Tags include a synthetic `region=<region>` plus the user's
own tags. Private-IP detection uses RFC1918 ranges + Linode's
192.168.128/17 private block.

**Vultr.** API token credential + hostname source (label / main
public IPv4 / internal IPv4). Read-access token. Tags include a
synthetic `region=<region>`.

**Scaleway.** API token credential + **zone** (required; e.g.
`fr-par-1`, `nl-ams-1`, `pl-waw-1`) + hostname source. One folder
per zone - the API scopes server listings by zone.

**AWS EC2.** Reuses the `api_token` credential shape: the
credential's token id field holds the **access key**, the secret
holds the **secret access key**. Folder config also needs the
**region** (`eu-central-1` etc.); one folder per region. Hostname
sources include EC2-specific options (Name tag, Public DNS, public
IPv4, private IPv4). The Name tag is the default. Tags include a
synthetic `region=<region>`. Requires IAM permission
`ec2:DescribeInstances`. SigV4 is signed inline so there's no AWS
SDK dependency.

**Ansible static inventory.** Reads a local `.ini` or `.yml`
inventory file (format auto-detected by extension). Config:

- **Inventory file path** - absolute path; **Browse...** button
  opens a native file picker.
- **Host pattern** / **Group pattern** - optional fnmatch globs
  (`web*`, `prod_*`).
- **Display name** - `inventory_hostname` (default) or
  `ansible_host` value if you'd rather see IPs in the tree.
- **Jump host credential** - SSH-capable credential
  (password / key / agent / opkssh) applied to every hop parsed
  out of `ansible_ssh_common_args`. Target host credentials
  almost never work on the bastion; without this picker connects
  through a jump host will fail authentication.

What gets lifted from the inventory at connect time:

| Ansible var | Becomes |
|---|---|
| `ansible_host` | actual SSH dial target (overrides hostname) |
| `ansible_user` | per-host username override |
| `ansible_port` | per-host port override |
| `ansible_ssh_common_args` / `_extra_args` | jump chain (`-J`, `ProxyJump=`, `ProxyCommand=ssh -W` all recognised) |

Each Ansible group the host belongs to becomes a **tag** - group
filter in the sidebar narrows to hosts carrying it, and Ctrl+K
matches tags too. Folder structure stays **flat** (every host as
a single entry); we don't mirror Ansible's DAG.

**SSH config file.** The hosts of your own `~/.ssh/config`, kept in step with the file: a host you add there appears on the next refresh, one you remove goes. What you wrote there yourself is only read. The page of such a host says the file and line it is written at, and **Open at this line** opens it in your text editor: `$VISUAL` or `$EDITOR` when set to one that takes a line, else VS Code, Kate, gedit, Notepad++ and the like (Notepad opens the file without the line).

- **File** - empty means `~/.ssh/config` on the machine the app runs on; a synced folder therefore shows each machine its own. What you remember for a host stays in the profile when the host is only in another machine's file, or leaves the file for a while. `Include` files are followed.
- **Hosts** - optional patterns as on a `Host` line (`web*, !web9`). Exclusions alone (`!git.example.com`) mean all the others. A host with several names is left out when one of them is excluded.

Settings are worked out as ssh does, `Host *` and the `Match` blocks on a name or user included. A host gets its `HostName`, `User`, `Port`, `ServerAliveInterval` and `ProxyJump` (or `ProxyCommand ssh -W`); further names of the same host become tags. A jump host that is in the folder signs in as it does when you open it, with the login remembered for it. A jump host without a user anywhere signs in as your user on this computer, as with ssh. `ProxyJump none` goes direct even when the folder has a jump host. What the app cannot apply (another `ProxyCommand`, `Match exec`, port forwards) is listed as **Not applied** in the host's pane.

No key is read from disk. Set a credential on the folder, or per host with **Use different credential...** and **Save for this host**; the pane shows which key file the config names. When the file or one of its includes cannot be read, the hosts stay as they were and the folder shows the error.

**Add host...** (right-click the folder, or **+ Host** in its pane) adds a host with address, user, port, jump host and key file, and `ssh name` works for it in a terminal too (`ssh -F file name` when the folder follows another file). These hosts are kept in a file of their own, `~/.ssh/config.d/ssh-tool`. The first time, the app asks before it puts one line, `Include ~/.ssh/config.d/ssh-tool`, at the top of your config, and saves a copy of the config next to it (`.config.before-ssh-tool-<date>`). A config that already includes the file, early enough for the new host's settings to count, is not touched. An empty field takes what your config says for all hosts. The key file is for `ssh` in a terminal, the app itself does not read it; when all hosts of the folder use the same one, it is filled in. Hosts added this way have **Edit...** in their pane, and edit and remove in the right-click menu; all others are changed where you wrote them. The file belongs to this machine and is not synced.

To take the hosts over as connections of your own instead, once, use the [ssh_config import](#ssh_config-import).

Per-connect overrides via the entry's detail pane (**Use different credential...**): credential, username, password, **jump host** (`[user@]host[:port]` - replaces the entire parsed chain) and **jump credential** (one-off override of the folder-level picker). All fields reset after Connect.

**Remembered per host** (every provider): hosts in one dynamic folder can use different accounts without being pinned. In **Use different credential...** the credential and username fields open with what is remembered; **Save for this host** stores them right away (an emptied field goes back to normal resolution: Ansible host variables, then the folder), or tick **Remember the credential and username after the connect works**, or **Remember for <host>** in the username prompt (on by default there), and the host keeps them once a connect works: they win over the folder's credential and username (Ansible host vars included) and lose only to a one-off override. The detail pane shows what is remembered, with **Forget**. They are stored per host by the provider's own id, so a refresh keeps them; a host the provider no longer lists loses them (hiding stopped hosts does not count). They sync with the profile like the rest of the tree.

**NetBird peers.** Lists the peers of a NetBird network as your own NetBird profile sees them: no API token, the NetBird plugin reports the peers its network map holds (what the NetBird policies let this machine reach). Config: the NetBird network profile, plus the usual tag filters and **Hide offline peers**. The list arrives while the profile's tunnel is up and updates as soon as NetBird changes it (a new peer, one going offline); the last list stays in the tree while the tunnel is down, and a timer refresh never starts the tunnel. **Refresh now** does start it. Each entry connects to the peer's NetBird IP through that profile, whatever Network the folder inherits; the credential and username come from the folder as usual. **NetBird SSH**: when a peer runs NetBird's own SSH server (`netbird up --allow-server-ssh`, plus a policy with the NetBird SSH protocol), NetBird takes port 22 on the peer's NetBird IP for it, so a connect from this folder reaches that server instead of the peer's sshd. Its host key is the one NetBird publishes for the peer, so it is trusted without a prompt (and the sshd key you may have trusted before on that address is not reported as changed). A server started with `--disable-ssh-auth` needs no credential: the NetBird policy is the access control, and you pick the local user (the folder's username, or the prompt). A server with JWT login (the default) asks for your NetBird identity: the connect opens the NetBird login (your IdP) in the browser, as the NetBird client does, and sends the token it gets as the SSH password; the local user is still the one you connect as, and the NetBird policy decides which local users your identity may use. The token is kept by the NetBird plugin in memory, so further connects in the next minutes, and later ones while the identity provider renews it, need no browser. The connect button says "NetBird SSH login" while it waits. Needs NetBird's PKCE login to accept a `localhost` redirect, which NetBird's own client also uses. The list cannot tell which peers run the server: NetBird does not publish that. The detail pane shows the NetBird name, whether the peer is online and whether a tunnel to it is open. No OS or NetBird groups: NetBird hands those out only through its management API. Needs the NetBird plugin `netbird-v1.10` or newer; an older one leaves the folder with "update the NetBird plugin".

> The five non-Hetzner cloud providers were added together and have
> not yet been tested end-to-end against real accounts. Please file
> a bug if your provider misbehaves - the per-provider Fetch path
> is small and easy to inspect.

### Visual cues in the tree

- **Globe icon** instead of folder.
- Folder name + icon tinted **teal** so dynamic folders stand out.
- **Provider pill** (`proxmox` / `hetzner` / `ansible` / ...) inline
  next to the name.
- **Red `!` dot** when the last refresh errored - hover for the
  message.
- Tooltip on the name shows provider + "refreshed Nm ago" + last
  error if any.
- Count badge shows cached entry count (or hidden if empty).
- **Per-entry icon** based on kind: VM -> Monitor, LXC -> Box,
  host / server -> Server tower. Consistent across the tree,
  Ctrl+K palette, and the detail-pane header.

### Inspecting an entry

Click a VM / LXC / server / node to open its detail pane. The pane
is **read-only** - the source of truth is the provider, not the
local DB.

- Header: name + status pill + provider chip + folder breadcrumb.
- Actions: **Connect** (with stopped-VM confirm), **Copy host**,
  **Refresh inventory**.
- Facts grid:
  - Proxmox: resource type, hosting node, VMID, vCPUs, memory,
    disk, uptime.
  - Hetzner: server id, server type, datacenter, image, public
    IPv4 / IPv6, private IPv4, created.
  - DigitalOcean: droplet id, public IPv4, private IPv4.
  - Linode: linode id, region, public IPv4, private IPv4.
  - Vultr: instance id, region, main IPv4, internal IPv4.
  - Scaleway: server id, public IPv4, private IPv4.
  - AWS EC2: instance id, public / private IPv4, public DNS.
- Tags / labels row.
- **Live load bars** (CPU / Memory / Disk) for Proxmox, colour-
  coded green<60 / yellow<85 / red>=85. Hetzner doesn't expose live
  load on the `/servers` endpoint, so the section is hidden.
- Collapsible **Raw provider payload** with the JSON for everything
  not covered above.

### Connecting

- **Double-click an entry** in the tree (or click Connect in the
  detail pane) to start an SSH session.
- The session inherits the dynamic folder's credentials, jump
  host, and SSH options - same cascade as a regular tree branch.
- A **stopped** entry triggers a confirm dialog ("connect anyway?")
  in case the VM is reachable on another address or the status is
  stale.
- The session's connection id is `dyn:<entryID>`. It doesn't
  appear as a row in any connection list - it lives in the
  session pool until disconnected.
- A failed connect surfaces inline in the entry's detail pane
  (red row above the facts grid). The previous `alert()` modal
  with the `wails.localhost says` title is gone.

### Bulk actions

- **Ctrl-click** entries to toggle them in / out of a multi-
  selection set; **Shift-click** selects a range. The detail pane
  switches to a bulk view showing the count and two actions:
  - *Connect all* opens one terminal tab per selected entry in
    parallel.
  - *Batch exec...* runs a single command across the whole selection
    and shows per-host stdout / stderr / exit in a single modal
    (same component the regular multi-connection batch panel
    uses; results expanded by default).
- The Batch exec modal also has a **Load snippet...** picker so you
  can pull a saved global snippet straight into the command
  field before pressing Run.

### One-shot credential / username / password override

Same gesture as on regular connections: **Use different
credential...** next to Connect opens an inline block with three
independent override fields. Resets after the next press; nothing
persists. Useful for hitting a fresh dynamic host with a
different identity without editing the folder's inherited
credential.

### Refresh behaviour

- The folder refreshes on its configured interval (default 60s).
- Manual refresh via right-click > **Refresh now** or the button
  in an entry's detail pane.
- A refresh error leaves the previous entries cached (last good
  state) and surfaces the error via the red `!` dot.
- With [sync](#data--sync) on, every machine refreshes the list itself. A host that appears or disappears does not upload the profile; the list goes along when something else is synced, and a machine that cannot reach the provider gets it then. A folder with the interval at 0 has no refresh of its own, so refreshing it by hand and getting a different number of hosts counts as a change and is synced.

### Editing the config

Right-click a dynamic folder > **Edit dynamic config...** Same form
as creation. Changing the refresh interval restarts the timer.

### Pinning a dynamic host as a permanent connection

Some hosts in a dynamic inventory don't really need to be
dynamic - they don't move, you've got custom notes for them, and
you want them to survive even if the API token gets revoked or
the provider rotates the IP. Click the host in the tree to open
the detail pane, then **Pin as connection...**. The host becomes
a real connection inside the same folder (any per-attempt
credential override you picked becomes the new connection's
default credential; Ansible vars like `ansible_user` and the
parsed jump chain are carried over). Future inventory refreshes
skip that host's external ID so it doesn't appear twice - once
as the real connection, once as a dynamic ghost.

To **unpin**: just delete the pinned connection like any other.
The next inventory refresh re-includes the host as a dynamic
ghost.

A jump chain that names a pinned host (a folder that jumps through it) goes through the pinned connection, with that connection's settings.

### Linking a dynamic host to a connection you already have

When a connection you already have is the same machine as an inventory host - a catalog copy of a VPN gateway that you also see in your Proxmox folder, say - right-click the host and choose **Link to connection...**, then pick the connection (one with the same address is chosen for you when there is exactly one). The host is then no longer listed in its inventory folder or in Ctrl+K, so the machine shows once. A jump chain that names the host goes through the linked connection instead, with its address, user and credential: a folder that sends its hosts through the gateway, with the gateway's connection inside it, now dials the gateway directly and the others through it, instead of the gateway through itself. A Proxmox console opens on the linked connection as on a pinned one. Nothing is copied and nothing is owned: the connection's top line on its **Connection** tab says which host it stands for, and **Unlink** there lists the host again after its folder refreshes. A catalog connection stays linked across a new sign-in to the catalog; the link syncs with the profile, and goes when the provider no longer lists the host or the connection is deleted.

### Converting a whole dynamic folder to static

When the source of truth stops changing - you got handed a one-off Ansible inventory, or you're retiring an API token but want to keep the snapshot - open the dynamic folder editor and click **Convert to static...**. Every cached host becomes a regular connection in the folder with its tunnels, bookmarks, sessions and launchers, the provider link is dropped, the refresh timer stops, and the folder behaves like any other folder you created by hand. **Irreversible** from the UI; existing pinned connections in the same folder are untouched.

---

<a id="shared-catalogs"></a>
## 10c. Shared catalogs

A **catalog** is a connection tree your team shares. Its folders, connections and port forwards show up in your tree under the catalog's root folder and stay in step with it: when a colleague adds a host or changes a port, your tree follows on the next sync. Secrets are never shared. A credential from someone's own vault and a network (VPN) profile are not part of the catalog: you set your own under **My settings** on a catalog folder or connection, like any setting, and the folders below inherit it. The catalog's notes are the place to say which credential a folder needs. Only a credential everyone can reach the same way, a **Bitwarden / Vaultwarden** item or opkssh, goes into the catalog, as a **placeholder**.

If the catalog server has an icon of its own, it shows next to the catalog's name in Settings -> Catalogs and on the catalog's folder in the tree, before you sign in as well.

A catalog lives on a **catalog server**, a separate self-hosted service that your team or company runs. The server is not part of this repository and is not open source at this time; ssh-tool is the client. Ask whoever runs it for the catalog's address, or for a code from its web page. To run one yourself, its packages and binaries are published at [ssh-tool-catalog-releases](https://github.com/fpenezic/ssh-tool-catalog-releases/releases) (Settings -> Catalogs links there while no catalog is attached).

### Adding a catalog

- **Settings -> Catalogs -> Add catalog**: enter the address and sign in through your browser (your company's identity provider, or the server's own login). The sign-in is kept in the vault; if you skipped creating one, the app asks for it here.
- **Add with a code**: paste a code from the catalog's web page ("Connect ssh-tool"), or the whole `ssh-tool://` link into either field. No browser sign-in is needed on that machine; this is how the Android app adds a catalog.
- Once connected, Settings -> Catalogs opens on the catalog with **Getting started**: how many connections and folders it shares with you, the placeholders left to bind, and **Open its connections** (the catalog's folders open in the tree).
- Each machine signs in on its own. Signing out (or **Remove catalog**) ends that machine's session on the server.

**Folders in your tree** (Settings -> Catalogs, or **Hide in my tree** on a catalog folder): untick the catalog folders you do not work with. They leave your tree, search and Quick Connect on all your machines, and come back when you tick them again; they keep syncing meanwhile. This is a view, not access: what you may see is set in the catalog.

Sync runs in the background on an interval and on **Sync now**. The catalog's root folder shows its state: signed out, a sync error, or how many placeholders still wait for you.

**Where the catalog sits in your tree** is up to you: drag its root folder anywhere at the top level or into one of your own folders, not an inventory (dynamic) folder (or **Move to folder...** in its menu). Only the root moves; what is inside stays as the catalog has it. If you delete the folder you put it in, the catalog goes back to the top level.

**All seats taken**: a catalog licensed for a number of users can refuse you while every seat is in use. The app keeps you signed in, shows the catalog's message as the sync error on its root folder and tries again on the next sync, so it works again by itself once a seat is free. Adding a catalog with a code shows the same message instead of calling the code invalid. Signing in through the browser to a catalog whose seats are all taken shows that message too, and the sign-in does not complete.

**A catalog server behind a VPN**: pick a network profile under **Network** when you add the catalog (or the code), or later under **Edit** on the catalog. Everything the app sends to that catalog then goes through the profile: sync, sign-in, publish, your edits, icons. **Sync now**, a sign-in and your edits may bring the VPN up, as a connect does. The background sync does not: it uses the VPN when it is already up, and otherwise the catalog shows **waits for VPN** and syncs once the VPN is up. A profile in auto mode (or paused) is the exception: with the VPN down the background sync tries the server directly, and when that fails the catalog shows a sync error instead. A browser sign-in happens in your browser, which does not go through the app's VPN profile; when only the profile reaches the server, add the catalog with a code instead.

A catalog that cannot sync is listed under issues in the status bar and on Home. **Dismiss** there hides it until the catalog has synced again, also across restarts; the catalog's folder in the tree still says **sync failed**.

**Shared bookmarks**: a catalog forward can carry bookmarks for everyone (catalog servers from protocol revision 6). They show next to your own with a people icon and open the same way; writers add or change them under **Catalog record** in the forward's editor. Your own bookmarks, and which ones are pinned in the tree, stay yours. When publishing, a forward's bookmarks go only if you tick **Forward bookmarks**, and their addresses are listed for review first. A `{port}` placeholder (for a forward whose local port is picked at start or set per user) can be shared from catalog protocol revision 9, as the port only (`http://127.0.0.1:{port}/admin`); with an older server such a bookmark stays yours.

**Open in ssh-tool** on the catalog's web page opens that connection, folder or placeholder here: the app selects it in the tree (or opens the placeholder in Settings -> Catalogs), syncing first when it has not got the record yet. A link never connects, starts a forward or runs anything. For a catalog this app is not attached to, it offers the catalog's connect page in your browser; a record you cannot see is reported as not shared with you or no longer existing.

### Your own credentials, and placeholders

- **My settings**: open a catalog folder or connection and set your credential, network profile or jump host there, as for your own tree; it stays on your machines and is inherited below.
- **Placeholders** (Bitwarden / Vaultwarden items, opkssh, and credentials that older publishes turned into placeholders): a placeholder names what a connection needs, and each person binds it to their own credential, network or jump host; the catalog never holds the secret. When you connect to a catalog connection whose placeholder you have not bound, a dialog lists what it needs and you pick yours once. Every connection that uses that placeholder works from then on. A one-time code placeholder can be left as "I type the code myself".
- **From the editor**: a catalog connection whose credential comes from a placeholder you have not bound shows a picker next to its Credential field; binding there binds the placeholder for every connection that uses it (the Credential field itself is for that one connection only).
- **New credential...** next to a credential placeholder's picker (connect dialog, Settings -> Catalogs, the editor) makes one with the placeholder's name. In Settings and the editor it is bound as soon as it is saved; in the connect dialog it is picked for its row and bound with **Bind picked** or **Bind and connect** (Cancel keeps the new item, unbound). **New network profile...** does the same for a network placeholder with a WireGuard config (paste it or **Load .conf file...**), bound the same way (at once in Settings, by the Bind buttons in the connect dialog); **Other VPN types...** opens Settings -> Network profiles on a new profile with the name filled in, for NetBird, Tailscale and the plugin VPNs, which you then bind here. The connect dialog names what is still missing; **Bind picked** keeps what you chose and closes it, for example while the VPN profile it also needs is not set up yet. **New jump host...** next to a jump host placeholder's picker adds a bastion of your own at the top of your tree (name, `user@host:port`, a credential optional or made there); Settings binds it at once, the connect dialog picks it for **Bind picked** / **Bind and connect**. It stays yours, the catalog does not get it.
- **In the Path**, a jump host or network placeholder you have not bound shows by name, dashed (`your-bastion (not bound)`); a click opens it in Settings -> Catalogs.
- **Settings -> Catalogs -> Placeholders** lists the placeholders still to bind first, grouped by the folder they are defined on. The ones you have bound sit behind **Show N bound placeholders**, with a filter by placeholder, what it is bound to or folder.
- A placeholder backed by a **Bitwarden / Vaultwarden** item needs no binding when you can read the same item: the app finds it.
- **Your own credential stays yours.** When the catalog later moves a placeholder you have bound to a Bitwarden / Vaultwarden item, nothing changes for you: your binding keeps winning. The placeholder then says so (Settings -> Catalogs, and a line under the Credential field of the connections and folders that use it), with **Use the catalog's item**: it drops your binding only after one of your registered Bitwarden / Vaultwarden servers has found the item, so a click never leaves the connections without a credential. Without a registered server it tells you to add your team's under External secrets. **Unbind** on such a placeholder also looks the item up at once.
- **Open in Bitwarden**: when the catalog's operator has set a link for the backend, a placeholder backed by an external item has an **Open in Bitwarden** button (Settings -> Catalogs and the connect dialog). It opens the item in the team's web vault with your own account, for example to see which collection it is in or to ask for access. The link only opens https addresses, and an admin's change of it reaches the app on the next sync.
- **Placeholders for all spaces** (catalog servers from protocol revision 12): a placeholder can sit at the catalog level instead of in one space, so every space uses it and colleagues bind it once (Settings -> Catalogs lists them first, under **All spaces**). Only catalog admins create or change one. When an admin publishes a space that uses the same opkssh or Bitwarden item as a placeholder of another space, the publish moves that placeholder to all spaces and reuses it (untick **reuse** to make a new one instead); **New placeholders for all spaces** (on by default for a new space) puts the publish's new placeholders there.
- Connects you did not click (workspace restore, tunnel autostart, MCP, the CI runner) never ask; they fail with the placeholder's message instead.

### My settings and the catalog record

Each catalog folder and connection has two views in its editor:

- **My settings (this machine)**: anything you change stays yours and overrides the catalog for you only: a port, a username, a tunnel autostart, notes, tags, an icon. **Reset** goes back to the catalog's value.
- **Catalog record (everyone)**: shown when you have write access. Saving changes the record for everyone with access to that folder. A connection you make with **New connection in the catalog...** opens here (type `user@host:port` for its address to set those too), and the Credential list also offers the catalog's placeholders. When someone else saved first, the editor shows both versions field by field.
- **Suggest a change (a writer decides)**: shown instead when you can read the record but not change it (catalog servers from protocol revision 7). You edit the record as a writer would, add an optional note for the reviewer, and **Suggest** sends it to the folder's writers; nothing changes until one of them accepts it on the catalog's web page, then everyone gets it with the next sync. Your open suggestions show above the form, with the values you suggested, and **Withdraw**. A suggestion can use only the catalog's own placeholders (a credential or jump host of yours that the catalog does not know is refused) and cannot carry an uploaded icon image. The port forwards of a connection are not suggested from the app yet.
- **Access to a single connection** (catalog servers from protocol revision 23): a catalog manager can give you one connection without its folder. The folders above it then show as locked outlines holding just that connection. With write access you edit that connection and its forwards for everyone; moving or deleting it, and adding anything to its folder, stay with the folder's writers.
- Setting a credential on one connection offers **"Set it on the folder instead"** when the connections next to it would use the same one.

### Publishing a folder or a connection

Right-click one of your own folders -> **Publish to catalog...** moves it into a catalog folder you can write to (with no catalog attached yet, it leads to adding one). The folder keeps behaving the same for you; it just becomes catalog records that everyone with access to the target sees. Dragging the folder onto a catalog folder opens the same dialog with that folder chosen.

A single connection publishes the same way (right-click -> **Publish to catalog...**, or drag it onto a catalog folder), straight into the catalog folder with its port forwards. What it takes from your own folders (user, port, jump host, ...) goes onto it, so it connects the same way. It needs a catalog server that supports it; an older one says so, and a folder still publishes there.

- **What to send**: tick what goes (user names, notes, tags, icons, port forwards, database, Kafka and VNC settings, the initial command, terminal behaviour). What you untick stays yours only. Without user names colleagues log in as themselves: their own under My settings, or asked at connect. Under **User names** each username that would go is listed and can be left out on its own; one that looks like your own login (your catalog account, or your account on this computer) starts unticked, because colleagues would be asked for your password. Tick it if it should go after all. A line above the list sums it up: which names colleagues will see and sign in as, and which are not sent. A name typed into a jump chain goes with the chain even without **User names**, unless you left that name out in the list, and the line says so.
- **What is never sent**: a credential from your own vault and a network (VPN) profile stay yours, in your own My settings; colleagues get those connections without them and set their own. Without a credential a connection asks for the user name and password at connect. Bitwarden / Vaultwarden items and opkssh credentials go by default, since everyone with access can use them the same way; untick them all, or one credential under Placeholders, to keep a private item yours.
- **Jump hosts**: a bastion outside the folder goes as a copy inside the folder, independent from then on, and you keep jumping through your own. A bastion from a dynamic inventory (a Proxmox VM, say) goes as a bastion record made from its current address; you keep jumping through your inventory host. Either can be left out ("Do not send it"); colleagues then set their own jump host. A jump host typed into the chain (an address, not a saved connection) goes as it is.
- **Review**: every free-text value that could carry a secret (initial command, environment variables, SSH options, addresses) is listed for review before you can publish, and so is every reference that stays local. The usernames that go are listed there too, on the folder or connection that sets them; one on a folder is marked folder level, as every record below it that sets none uses it.
- **Icon images** go to the catalog when its server takes images (PNG, JPEG or WebP, at most 256 KiB and 1024x1024). One the server would refuse stays yours, with the reason. The server takes a limited number of new images per hour; a large first publish sends the rest in the background, shown in the status bar.

### Matching the connections you already had

If you had these hosts before the catalog arrived, **Match my connections...** in Settings -> Catalogs (under the catalog) pairs your own connections with the catalog's, so you can move over without setting everything up again.

- **Pairing**: same protocol, host name (case and a trailing dot ignored) and port. When several catalog connections fit, the one with your user name wins; otherwise the dialog asks, one by one or with **Prefer a catalog folder** for all of them at once. A second copy of an already paired host stays where it is (**Match this one instead** swaps them). Connections in catalog folders you hid are skipped.
- **What moves**: your credential, user, network profile, jump host, database and Kafka logins go into My settings of the catalog connection. When the catalog connection uses a placeholder you have not bound, the placeholder gets bound instead, which serves every connection using it. Other settings fill in only what the catalog leaves unset; the catalog's own values stay. Notes, tags and icon come over only where the catalog has none. Saved passwords are copied, favourites and recent use carry over.
- **Forwards**: one the catalog also has (same kind and target) keeps your local port, bookmarks, browser mode and auto start, and your copy of it goes; any other becomes your own forward on the catalog connection.
- **References**: workspaces, snippets and other connections that jump through the old connection point at the catalog connection.
- **A value every connection of a catalog folder shares** (for example your user name for one customer) is set once on the folder.
- **Your copies** move to a **Matched to <catalog>** folder with their settings written onto them, so they still work, and leave Recent and Quick access to the catalog connections. Tree search and Ctrl+K leave them out too, so a host is found once, as the catalog connection; the folder itself stays in the tree. Delete them when you no longer need them. With **Remove folders left empty** (on by default) the folders they came from go too once nothing is left in them; a folder that still holds a connection or a dynamic inventory stays.
- **Large lists** are grouped by catalog folder: tick or untick a whole folder, filter by name, host or folder, and expand only what you want to check. What goes on the folder, and what every matched connection of it gets, shows once on the folder line; the rows show only what differs. **Used in** tells which workspaces, snippets and jump hosts move along.
- **Undo last match** reverts the last run: your copies go back to their folders and the catalog connections lose what the match gave them. A value you changed since stays as it is, and the result says how many. A copy you deleted from the Matched to folder does not come back.
- Profile sync takes the result to your other devices; run the match on one of them.

### Leaving a catalog

- **Remove catalog** detaches it on this machine. With **Keep its connections as a local folder** ticked, the folders, connections and forwards stay as your own, working as before; placeholders you had not bound become empty fields, listed after the removal and noted on each connection.
- **Copy to my connections...** (right-click a catalog folder or connection) makes an independent copy under one of your own folders. The copy does not follow the catalog.
- A record a colleague deleted, or that you lost access to, stays in your tree marked as removed, with **Keep as local** or **Delete**.

### Profile sync and backups

Catalog connections travel with profile sync and backups so your other machines and a restore keep your bindings and your own settings, but each machine syncs the catalog itself. An app older than 1.3 that shares your sync profile does not see catalog connections at all and leaves them alone.

<a id="quick-palette"></a>
## 11. Quick palette (Ctrl+K)

**Ctrl+K** (or Cmd+K) opens a fuzzy-search palette across open tabs, folders, connections, session and launcher rows, dynamic-inventory entries, port-forwards and SOCKS5 bookmarks. Type to filter by name, hostname, folder path, description, or bookmark URL; a session row matches its own name and its connection's (`lab / build`).

- ↑ / ↓ - navigate matches.
- **Enter** - context-sensitive: connect to a connection, open a session row (back in its tab when it is already open), start / stop a tunnel, open a bookmark.
- The tools for several servers (**Run command**, **Compare file**, **Gather facts** and the others) are listed too; they work on the folder or servers selected in the tree.
- **Ctrl+Enter** or **Ctrl+click** - mark a connection without
  connecting. See below.
- **Esc** - clear the query; with nothing typed, close.

Connections rank slightly above folders at similar scores; tunnels
and bookmarks rank slightly below so a query that matches both a
host and a tunnel surfaces the host first. The empty query view shows open tabs, session rows, connections, dynamic entries and folders; tunnels and bookmarks appear once you start typing so they don't swamp the list.

### Opening several hosts at once

Mark connections with **Ctrl+Enter** (or Ctrl+click) and they get a coloured stripe; the footer counts them. **Enter** then connects every marked host, plus the highlighted one when it is not marked yet (the footer then reads "connect 2 marked + this"): mark two, search the third and press Enter to open all three. `clear` in the footer drops the set.

Marks survive retyping the query, so hosts that no single search
matches can still be collected: find the first, mark it, search
again, mark the next. Only connections can be marked - tunnels,
bookmarks and commands are not things you open five of at once.

Hosts are dialled one after another rather than all at once, because
a connection may need the vault unlocked, a host key accepted or a
password typed, and those prompts are modal - firing them in
parallel would stack prompts from different hosts with no way to
tell them apart. If some hosts fail the rest still open, and the
failures are reported together in one message.

### App commands

The palette also carries app commands: **Open Settings**, **New
local shell tab**, **Lock vault**, **Record / stop recording
session**, **Browse session recordings**, **Check for updates**,
plus an **Open workspace** row per saved workspace. Type `>` to
filter to commands only.

### Visual status

- Connection / dynamic entry label is **green** when at least one
  session is connected to it, with a `connected` pill (and `(N)`
  count when there is more than one).
- Forward row shows a `running` pill when the tunnel is listening,
  and the cable icon turns green.
- Bookmark / forward sub-line shows the parent connection name -
  blue when not connected, green when connected.

### One-click bookmark

Clicking a bookmark whose parent connection isn't connected yet
does the whole chain in one shot: opens the SSH session (and
registers a new terminal tab so you can see it), starts the SOCKS5
tunnel, launches the isolated browser at the bookmark URL.

---

<a id="snippets"></a>
## 12. Snippets (Ctrl+Shift+P)

Reusable command snippets you fire into the active terminal - `sudo
apt update`, `tail -f /var/log/syslog`, `kubectl get pods -A`, etc.

- **Ctrl+Shift+P** (or Cmd+Shift+P) opens the snippet palette from
  any view (Connections / Credentials / Settings / Terminal).
- Type to fuzzy-search; ↑↓ navigates, **Enter** sends the snippet
  body into the active session and closes the palette.
- The body is written verbatim plus a trailing newline so single-line
  snippets execute immediately. Multi-line bodies are sent as-is -
  no extra paste guard, snippets are your own content.
- **Variables.** A body may contain `${var}` or `${var:default}`
  placeholders. Firing a snippet that has them opens a small inline
  form in the palette - one field per variable, defaults pre-filled -
  and **Enter** substitutes the values and sends. Example:
  `journalctl -u ${svc} --since "${since:1 hour ago}"` prompts for `svc` and
  `since` (the latter defaulting to `1 hour ago`). Values are ad-hoc, typed
  each time, never stored; snippets with no placeholders fire
  immediately as before.
- **Broadcast aware.** If the origin session is part of an active
  broadcast group, the snippet body is fanned out to every member
  (SSH or local PTY) instead of just the foreground tab.
- **Run command** has its own **Load snippet...** picker. It loads the snippet into the command field for editing before Run, and shows a field for each of its `${name}` values. An empty field leaves the placeholder to the shell on the server, for one the command sets itself such as the `${i}` of a loop, and Run asks first. The shell's own forms (`${N:-5}`, `${f%.log}`) and what you type into the command yourself are left alone. A default of the form `N:N` is not filled in, since `${ports:8080:80}` and the shell's `${h:0:7}` look the same: type the value, or run it as it is. A value goes to every placeholder of its name.

Manage the library under **Settings > Snippets**:

- **Name** - short label shown in the palette.
- **Body** - command text. Supports multi-line.
- **Tags** - comma-separated; used as additional fuzzy haystacks.
- Per-connection scoping exists in the data model (`connection_id`)
  but the editor doesn't expose a picker yet - every snippet is
  global by default.

Use count + last-used time are tracked so the palette can order by
recency on an empty query.

**Default snippets.** A fresh install seeds a small starter set (below).
An existing install is never touched - click **Load defaults** in
Settings > Snippets to add the ones you don't already have (it skips
duplicates). The set:

| Name | Body |
|------|------|
| Listening ports | `ss -tlnp` |
| Service status | `systemctl status ${svc}` |
| Service logs | `journalctl -u ${svc} --since "${since:1 hour ago}" --no-pager` |
| Tail a log | `tail -f ${path:/var/log/syslog}` |
| Kernel messages | `dmesg -T \| tail -40` |
| Top by memory | `ps aux --sort=-%mem \| head -12` |
| Compose up | `docker compose up -d` |
| Compose pull + up | `docker compose pull && docker compose up -d` |
| Compose logs | `docker compose logs -f --tail=100 ${service}` |
| Docker containers | `docker ps -a` |
| Docker disk usage | `docker system df` |

---

<a id="tcpdump"></a>
## 13. Live tcpdump panel

For when you want to see traffic on a remote interface without
juggling a second terminal.

Open it via **Tools > Packet capture** in the pane header.

What happens:

1. The app probes the remote host: `whoami` first, then
   `sudo -n true`. Header reflects the result:
   - **running as root** - tcpdump runs directly.
   - **sudo (no password)** - cached or NOPASSWD ticket is good.
   - **sudo (saved password)** - the connection's login password is
     auto-fed into sudo on Start.
   - **sudo will prompt** - you'll be asked for a password after Start.
2. `ls /sys/class/net` populates the interface dropdown plus
   `any` (the Linux pseudo-iface that captures across every
   device - not in sysfs, added by us). **`any` is pre-selected**
   so you start by seeing all traffic regardless of which
   interface it rides; narrow to a specific NIC once you know.
3. Pick an interface, optionally type a **BPF filter** (e.g.
   `host 10.0.0.1 and port 443`), set **max packets** (default 500,
   capped to 5000 server-side), or tick **Continuous** to run
   without a packet cap until you stop it (needed if you want a
   long-lived capture that survives detach - see below).
4. Optional: toggle **Verbose (decode)** to flip tcpdump from
   `-q` to `-v -X`. With Verbose on the **Decode** tab populates
   with per-protocol field dissection (see below) and the row
   cap drops to 800 to keep the renderer responsive on bigger
   packets.
5. **Insights** (on by default) runs a live network-health
   analyzer over the stream - see the Insights tab below.
   - The capture **excludes its own SSH control connection** by
     default. Capturing over the same SSH session would otherwise
     feed back on itself (every captured packet is sent back over
     SSH, generating more SSH packets to capture). This works on any
     SSH port. Add the SSH session's own traffic to your BPF filter
     only if you specifically need to see it.
   - A **snapshot length** is applied so tcpdump doesn't ship every
     packet's full payload over the link - headers in brief mode, a
     larger window in Verbose so DHCP / DNS / TLS-SNI still decode.
   - On a very high packet rate a banner suggests adding a BPF
     filter to narrow the capture. It's a hint, not a hard stop;
     the live view only renders the most recent rows anyway.
6. Optional (Verbose only): add **Custom port → proto** chips
   to teach the decoder about non-standard ports (HTTP on 9000,
   MQTT bridge on 1885, etc). Without this, the decoder only
   recognises traffic on the protocol's well-known port.
7. Click **Start**. Live rows stream in as tcpdump prints them in a
   plain scrollable list, newest at the bottom; it auto-follows the
   tail unless you scroll up to read history. A status line under the
   header shows the live capture context (interface · BPF ·
   verbose/insights/continuous); the packet count is in the footer.
8. The **Filter captured rows** input does substring matching on
   already-captured lines (client-side; doesn't affect what tcpdump
   is collecting).
9. **Minimise** (the `-` button) sends the capture to the
   background: the modal hides but the capture, Insights and
   counters keep running. The bottom status bar shows a pink
   activity segment with the running packet/insight totals; the
   pane's Tools button grows a small green dot. Click either to
   restore. **Close** (`✕`) stops the capture and tears it down.
10. **Stop** sends SIGINT so the kernel flushes any buffered packets,
    then closes the auxiliary SSH session.

### Background captures, detach & re-attach

A capture is tied to its **session**, not the window or pane that
started it. That means:

- Switching tabs, splitting the pane, opening an SFTP split,
  closing one side of a split - none of these interrupt a running
  capture.
- **Detaching a tab** to its own window keeps the capture alive on
  the backend. The new window discovers it automatically (a pink
  segment appears in its status bar) and re-attaches: it pulls the
  last 2000 packets of history from the backend ring buffer and
  then continues the live stream. History captured before the
  detach is preserved up to that ring size.
- Re-docking the tab works the same way in reverse.
- **Detach the capture itself** to a standalone window with the
  **detach** button (`⧉`) in the tcpdump header. This is the way to
  watch packets while typing in the terminal: the capture pops into
  its own window and keeps running; closing that window brings it
  back as a background chip in the main window (nothing is stopped).
  It re-attaches through the same ring snapshot as a tab detach.

Because counts and history are surfaced in the status bar and the
modal header, you always see what's running and where - even after
moving the session between windows.

### Insights tab

With **Insights** on, a passive analyzer watches the parsed packet
stream and flags routing / wrong-interface problems live. Findings
appear in the **Insights** tab (the badge turns red as they arrive),
sorted by severity:

| Finding | Severity | What it means |
|---|---|---|
| **UDP reply from a different source IP** | error | A client sent to IP A but the reply came back from IP B. The classic 0.0.0.0-bound-service symptom: the kernel's return route egresses a different interface than the request arrived on, so the answer leaves with the wrong source IP and the client drops it. |
| **TCP SYN with no reply** | error | A SYN went out, no SYN-ACK came back within ~3s - server down/filtered, or the return path is broken. (Needs Verbose to see TCP flags.) |
| **ICMP unreachable** | warn | A router reported the destination unreachable - no route or a filter dropping it. |
| **ICMP redirect** | warn | The host is using a gateway that isn't the best next hop for that destination - routing table points at the wrong router. |
| **TTL exceeded** | warn | A packet's hop count ran out in transit - routing loop or a path far longer than expected. |
| **ARP for an off-subnet address** | warn | A host ARPing for an address outside every local subnet - wrong netmask or missing route. (Needs the host's interface CIDRs, probed automatically.) |
| **Repeated TCP resets** | warn | 5+ RSTs on one flow - a firewall/middlebox tearing connections down, or a broken return path. (Needs Verbose.) |

Findings that involve an egress decision carry a **Check route**
button. It runs `ip route get <dst> [from <src>]` on the host and
shows the interface (`dev`), source IP (`src`) and gateway (`via`)
the kernel would actually use - the ground truth for "is traffic
leaving the wrong interface / with the wrong source IP". No sudo
needed for the route check.

TCP flag-based checks (SYN-no-reply, RST storm) need **Verbose**
on, because brief `-q` output doesn't print the flags field.
UDP / ICMP / ARP checks work in either mode.

### Decode tab (Verbose mode only)

Built-in protocol decoders run on every captured packet whose
port matches a known protocol. Each match shows up as an
expandable row with a one-line summary plus a key/value table.

| Proto | Ports | What you get |
|---|---|---|
| **HTTP** | 80, 8000, 8080, 8081, 8888 | Method + path + Host + UA, or status code + reason + content-type |
| **TLS** | 443, 8443 | ClientHello SNI |
| **DNS** | 53 | Query: txid + qtype + qname. Reply: rrtype + first rdata |
| **DHCP** | 67, 68 | Direction, xid, msg type (DISCOVER/OFFER/REQUEST/ACK), assigned IP, MAC, gateway, lease |
| **ICMP** | - (proto field) | Echo request/reply seq, unreachable target, time-exceeded, redirect, IPv6 NDP |
| **ARP** | - (proto field) | Who-has + tell, is-at replies |
| **SSH** | 22 | Plaintext banner (client/server software version) on the first packet of each side |
| **NTP** | 123 | Mode (client/server/control), version, stratum |
| **SNMP** | 161, 162 | Version (v1/v2c/v3), community string, PDU tag (Get/Set/Trap) |
| **LDAP** | 389 | Op tag (bindRequest, searchRequest, ...) + messageID |
| **SMB** | 445 | SMB1 vs SMB2/3 (or encrypted), command name |
| **MQTT** | 1883, 8883 | Packet type, PUBLISH topic, CONNECT protocol version |
| **CWMP / TR-069** | 7547 | RPC method (Inform, GetParameterValues(Response), SetParameterValues, Download, ...), Inform device identity (manufacturer, OUI, product class, serial) + event codes, and the first few ParameterValueStruct Name/Value pairs |

DHCP packets are additionally grouped into DORA transactions by
xid so a complete `DISCOVER · OFFER · REQUEST · ACK` cycle
collapses to one timeline row. Non-BOOTP traffic that tcpdump
mislabels as DHCP (PacketCable / DOCSIS provisioning rides UDP
port 67 too, with a non-Ethernet `htype` and an `unknown` op) is
detected and left as a plain UDP row rather than rendered as a
bogus transaction with scrambled IPs.

For non-standard ports, the **Custom port → proto** input on
the controls bar adds a per-capture override - e.g. enter
`9000` and pick `http` to dissect HTTP on that port.

Auth notes:

- The "Use saved password" toggle is on by default when a stored
  password exists. Turn it off if the sudo password differs from the
  login password.
- If sudo rejects the saved password, the modal falls through to a
  manual prompt.

Limits:

- Server-side cap: 5000 packets per run (or no cap with
  **Continuous**). The modal keeps the last 2000 rows in the DOM
  (sliding window) for responsiveness; the backend ring buffer
  used for detach re-attach is the same 2000.
- When a capped capture hits its limit it ends on its own and says
  so - that's not a crash; raise **Max packets** or use Continuous.
- For forensic-grade pcap capture, fall back to a real terminal -
  this panel is for "what's happening right now".

---

<a id="logtail"></a>
## 13a. Live log tail

Stream a remote log while you keep working in the terminal. Open it
via **Tools > Log tail** in the pane header (next to Packet capture).

Pick a source in the start form:

- **journalctl** - follow the whole journal or a specific unit
  (e.g. `nginx`). Runs `journalctl -f`.
- **tail file** - follow a path (e.g. `/var/log/syslog`). Runs
  `tail -F`, which survives log rotation.
- **container** - follow one running container's logs. Appears only
  when a container engine is detected on the host (Docker preferred,
  else Podman). A dropdown lists running containers (name - image);
  runs `<engine> logs -f`. A refresh button re-lists.
- **compose** - follow a whole Compose stack at once. A dropdown lists
  Compose projects; runs `<engine> compose -p <project> logs -f`, so
  every service streams together, each line prefixed with its service
  name.
- **Seed lines** - how many existing lines to show before following (default 200, up to 5000).

The log is read as the user you logged in with. Only when that user may not read it does sudo come in: the connection's saved password answers it when you allow that, otherwise the window asks for one, and asks again if sudo refuses it. When the log cannot be read at all, the reason is shown above the start form.

The window keeps the last 5000 lines, and the filter searches all of them; older ones drop out and the counter says so ("last 5,000 of 12,300 lines"). At most the newest 2000 matching rows are drawn.

Once running, the view understands the logs, it doesn't just scroll
them:

- **Parsed / Raw toggle.** *Parsed* (default) detects the format -
  JSON logs, journald/syslog, nginx/apache access, or a level keyword
  in plain lines - and colours each row by severity with a level tag.
  *Raw* shows the exact bytes the host sent, no colours or tags, for
  copy-paste fidelity or when a format guess is off. The filter works
  in both.
- **Smart filter.** The filter box still greps (a bare word is a
  case-insensitive substring), but also understands a small query
  language, terms combined with AND:
  - `level>=warn` / `level=error` - severity compare.
  - `status=500`, `method=POST` - match a parsed field.
  - `-noise` / `!noise` - exclude a substring.
  - `"quoted phrase"` - substring with spaces.
  Typing offers **autocomplete** for keys, level values, and real
  field values seen in the current lines (Tab / Enter accepts). A
  malformed query falls back to a plain substring match - it never
  blanks the view. The filter is client-side and never touches the
  stream.
- **Group similar** (Parsed view) collapses repeated lines that differ
  only by variables - numbers, IPs, ids - into one row with an `xN`
  count, so a flapping message stops drowning out a lone new error.
- The stream **auto-reconnects** if the remote command drops while
  the SSH session is still up (you'll see a brief "reconnecting"
  note), so a flaky link doesn't end the tail.
- **Detach** (`⧉`) pops the tail into its own window so you can watch it beside the terminal; closing that window ends the tail. **Minimise** (`-`) keeps it running in the background. Both re-attach with the last 5000 lines.

---

<a id="http-tool"></a>
## 14. HTTP / SOAP request tool

For when you need to hit an HTTP endpoint that's only reachable from
inside the remote network - or you just want a quick request panel
without leaving the app.

Open it via **Tools > HTTP / SOAP request** in the pane header.

What you can do:

- Pick a method (GET / POST / PUT / PATCH / DELETE / HEAD / OPTIONS).
- Type a URL. **Ctrl+Enter** in the URL field fires the request
  too.
- Edit headers as a key/value list. The **JSON / SOAP/XML / Form**
  presets above the list set `Content-Type` to the matching value
  (replacing or appending).
- Paste the body. Raw text - pick your encoding via Content-Type.
- **Route via** dropdown - pre-filled with every running SOCKS5
  dynamic forward on the current session, plus "Direct (no proxy)".
  If a SOCKS5 is up, it's pre-selected.
- **Skip TLS verify** for self-signed test endpoints.
- **Timeout (s)** defaults to 60.

The response panel shows:

- **Status** - coloured for 2xx / 3xx / 4xx / 5xx.
- **Duration** in milliseconds.
- **Response headers** in a collapsible list.
- **Body** with **Pretty / Raw** toggle. JSON is parsed +
  reindented; XML / SOAP gets a small indenter; everything else is
  shown as-is. Copy button is in the toggle row.
- A "body truncated" pill if the response was bigger than the 4 MiB
  server-side cap.

Not implemented (yet): saved request presets, multi-request history,
WSDL parsing, file upload helpers. For now this panel is a quick
diagnostic tool - for proper API workflows fall back to Postman /
Insomnia via the SOCKS5 forward.

---

<a id="connect-feedback"></a>
## 15. Connect feedback

Two improvements over plain "connecting..." spinners:

- **Live stage label** - the Connect button updates with the current
  step: *Connecting to bastion1*, *TCP dial bastion1*, *SSH handshake
  bastion1*, *Tunnel dial target*, *SSH handshake target*, *Opening
  shell*. If a connect hangs, you see which hop is stuck on what.
- **Human-friendly error messages** - when a connect fails, the
  error banner shows a plain-English summary + hint, with the raw
  Go/SSH error hidden behind a *Show raw error* toggle. Recognised
  patterns include: host unreachable, connection refused, i/o
  timeout, DNS lookup failed, authentication failed, ssh handshake
  failed, host key mismatch, administratively prohibited, permission
  denied, context cancelled. If the failure happened at a specific
  hop, the summary reads "Failed at jump host (bastion1)" or
  "Failed at target host (api.example.com)".

The error banner clears when you select another connection.

---

<a id="color-tags"></a>
## 16. Color tags and visual cues

`color_tag` is a free-form colour string set on a folder or a
connection. Override semantics:

- Connection's `color_tag` wins if set.
- Otherwise resolved by walking up folder ancestors.

Picker accepts named palette colours (`red`, `orange`, `green`,
`blue`, `mauve`, etc. - full Catppuccin) or any hex value.

Visible in three places:

- **Sidebar tree** - 3 px inset left strip on the row.
- **Terminal tab strip** - 2 px top border in the active tab.
- **Terminal pane** - 3 px inset left shadow on the pane container.

Use this to make prod / staging / dev / per-customer at-a-glance
obvious without reading hostnames.

---

<a id="custom-icons"></a>
## 17. Custom icons

Connections, folders, credentials and credential folders accept a
custom icon - PNG, SVG, JPG, WebP, or GIF, up to 256 KB - or a built-in
icon with a colour. Set via the **Icon** field in the editor:

- **Upload** - file picker, uploads + assigns in one step.
- **Clear** - reverts to the default icon (Lucide monitor / folder).

Image storage is content-addressed by MD5 in the `images` table; the
same icon used 600 times across an RDM import stores one row.

Default UI icons across the app use **Lucide** (server, folder, key,
key-round, lock, etc.) - emoji placeholders have been replaced. See
`iconMap.ts` in the frontend for the central mapping.

---

<a id="import-export"></a>
## 18. Import / Export

All import/export flows live in **Settings > Import** and **Settings > Export connections**.
The **Import** section is one page with a source picker at the top:
Devolutions RDM, OpenSSH config, MobaXterm, PuTTY / KiTTY, SuperPuTTY,
and ssh-tool archive. Every import is additive - existing rows are
never modified, re-running is safe.

### Devolutions RDM JSON import

Paste or upload an RDM JSON export. Builds the folder hierarchy
from backslash-separated `Group` paths, stores inline base64 PNG
icons (deduped by MD5), and resolves VPN jump references
(`VPN.VPNGroupName` and `Terminal.SSHGateways[]`).

Optional **target folder** dropdown places all imported top-level
folders under an existing folder.

Summary shows folders / connections / images created, jump
resolution count, and a "needs attention" list for entries that
referenced external credentials or private-key files (which we
never auto-import for security).

### ssh_config import

To follow the file instead of copying it once, make a [dynamic folder](#dynamic-inventory) with the provider **SSH config file**; **Follow this file instead...** opens it.

Paste an OpenSSH client config (`~/.ssh/config`). Every host name in it becomes a connection with everything that applies to it, worked out as ssh does: from the top, every block that matches, the first value wins. `Host *` and `Host web-*` are not connections, but what they set reaches the hosts they match.

- `HostName`, `User`, `Port` and `ServerAliveInterval` (keepalive) land on the connection.
- A username, port, keepalive or jump host that the target folder already gives is left to the folder, so a later change there reaches these connections. The summary lists them, and the values written on several connections because the folder gives none or another.
- `ProxyJump`, and the older `ProxyCommand ssh -W %h:%p <host>`, become the jump host. A bastion from the same config is linked to its connection, so a VPN or a password you set there counts for every host behind it. One that is not in the config is linked to a connection you already have by that name, when there is exactly one and its user and port are not others than the line asks for; the summary names these. Any other name is used as the address.
- `LocalForward`, `RemoteForward` and `DynamicForward` become port forwards that start with the connection.
- Two names on one `Host` line that lead to the same `HostName` are one connection; the second name becomes a tag.
- `IdentityFile` paths go to the connection's notes - **the import reads no private keys off disk**. The summary lists each key file with the servers that use it; **Add key** copies one into the vault as a credential and sets it on those servers that have no login of their own. A key with a passphrase asks for it. Other settings go to the notes too.

`Match` blocks on `host`, `originalhost`, `user` and `all` are followed. One that asks for more (`exec`, a network, or `user` where the config sets none) is not applied, and the summary names it with its settings and the connections it may be about.

The summary lists what was not taken over, by setting and connection. `Include` files are not read: put their contents where the `Include` line stands before you paste.

### MobaXterm import

In MobaXterm: right-click **User sessions > Export** to produce a
`.mxtsessions` file, then load it in **Settings > Import >
MobaXterm**. SSH sessions become connections; the bookmark folder
tree (`SubRep` paths) is rebuilt, reusing existing folders on
re-import. Host, port and username are read; RDP / telnet / VNC
sessions are counted and skipped. MobaXterm's export contains no
passwords - attach credentials afterwards.

### PuTTY / KiTTY import

PuTTY has no export UI - sessions live in the registry. Export them
first:

```
reg export "HKCU\Software\SimonTatham\PuTTY\Sessions" putty-sessions.reg
```

then load the `.reg` file in **Settings > Import > PuTTY / KiTTY**. Only `Protocol=ssh` sessions import (serial / telnet are skipped); `user@host` in the HostName box is split into username + hostname. KiTTY registry exports parse identically. UTF-16 `.reg` files (the `reg.exe` default) are handled.

An SSH proxy (**SSH to proxy and use port forwarding**) becomes the jump host, linked to the imported session it names or matches. Tunnels become port forwards that start with the connection. PuTTY stores no passwords; key files are not read, their paths go to the connection's notes. Other proxy types are listed after the import as not taken over.

### SuperPuTTY import

SuperPuTTY keeps its sessions in a `Sessions.xml` file (usually
`%APPDATA%\SuperPuTTY\Sessions.xml`). Load it in **Settings > Import >
SuperPuTTY**. SSH sessions become connections and the SessionId folder
tree is rebuilt; RDP / telnet / other protocols are counted and skipped.
SuperPuTTY stores no passwords, so attach credentials afterwards.

### kafka-tool import

The kafka-tool Kafka GUI keeps its cluster profiles in
`~/.config/kafka-tool/profiles.json`. Load it in **Settings > Import >
kafka-tool**. Every profile becomes a connection with [Kafka](#kafka)
enabled, in a `kafka-tool` folder: the SSH host (with its proxy jump) and
the bootstrap as that host sees it when the profile used a tunnel, else the
brokers directly with the Kafka tab as the default action. SSH passwords go
to the vault (unlock it first); key files are not read, so attach a key
credential afterwards - the import lists which connections need one.

### Export connections / archive

- Generate a TOML or JSON archive containing:
  - Selected folder subtrees (whole subtree included)
  - Plus any extra connections selected outside those folders
  - Optionally credentials referenced by the included connections,
    with secrets wrapped under a user-provided passphrase
    (argon2id + XChaCha20-Poly1305 - same crypto as the vault)
- **Copy** to clipboard or **Save as...** native dialog.
- Empty selection = export everything.

Single-connection export shortcut: **Right-click connection >
Export...** opens the same modal pre-loaded with just that connection
(no credentials included).

**Folder export shortcut**: **Right-click folder > Export folder...**
bundles every connection under that folder, recursively. The
archive's internal folder structure is preserved.

**What goes in the export**: ticked means included.

- **Notes** - per-connection free text (often internal docs, ticket numbers or owner contacts).
- **Tags** - connection and credential labels; untick so the recipient does not inherit your local taxonomy.
- **Color tags** - folder and connection colour overrides.
- **Custom icons** - the embedded icon images (deduplicated by content on import); without them recipients get default icons.
- **Local-shell connections** - off by default: telnet, serial, claude and other local shells are tied to this machine.
- **A connection's own credential link** - off by default when credentials are not included: the connection's `auth_ref` override is dropped, so on import it uses its folder's credential, which the recipient sets themselves.

### Import archive

Three ways to load an archive:

- **Paste** - drop TOML or JSON straight into the textarea (format
  is auto-detected).
- **Fetch** - pull from a URL (e.g. a sibling catalog's
  `/api/bundle?ids=...`).
- **Load file...** - native open dialog. Refuses files larger than
  32 MiB to keep stray binary picks from freezing the renderer.
  The chosen path is shown under the textarea so you can verify
  before applying.

Options:

- **Import into** - pick a target folder. Root folders and root-level connections from the archive land under the chosen folder; nested structure inside the archive is preserved relative to that root. Clear to import at root (default). If the chosen folder (or one above it) sets a credential, imported connections without their own use it for the hosts the archive names; the dry run warns about that.
- **On conflict**: Skip (default, keep existing rows by id), Rename (append " (imported)" to the new row), or Overwrite (replace by id). The dry run lists every connection an overwrite would point at a different host or port, since such a row keeps its saved password unless the archive restores one.
- **Link to existing credentials** - off by default. With it off, the archive's own references cannot reach what is already in your store (apart from what the **Import into** folder passes down, see above): a reference to one of your credentials (login, jump host, TOTP, Kafka or database) is dropped and the item inherits instead (the dry run lists those credentials); a jump hop through one of your hosts is cleared, since that host would log in with its saved credentials; an archive folder matching one of yours that passes a credential down is imported as a new folder instead of merged; and Overwrite leaves alone every connection or folder of yours that holds or passes down credentials (a credential reference, a saved SSH or VNC password, or a connection like that below the folder), importing the archive's version as a new row. Turn it on to re-import your own export; leave it off for an archive from someone else, which could otherwise point a host it adds at one of your saved passwords or API tokens.
- **Passphrase** - required only if the archive carries an
  encrypted credentials block.
- **Dry-run** - see what would happen before applying.
- **Apply** - writes the changes; the connection / credential
  trees reload after.

Internal: the importer maintains OLD->NEW id maps for folders,
credentials, and `auth_ref` references. Folders are topologically
sorted so parents land before children. Missing parents fall back
to root with a warning.

---

<a id="settings"></a>
## 19. Settings

The side-nav groups the panels as the app does: **General**, **Terminal**, **Connections**, **Security**, **Data**, **Integrations** and **Diagnostics**; the headings below are `Group > Section`. Settings opens on the last-opened section (persisted as `settings_active_section`), the first time on **Appearance**, and every section can be found by name in the command palette (`>`). A switch, tick box or choice takes effect on the click. Text fields (addresses, ports, paths, server settings) wait for **Save**, which is greyed out until something changed, with **Discard** and an "Unsaved changes" marker next to it. A network profile with unsaved changes asks Save / Discard / Stay before another profile opens.

### General > Appearance

- **UI theme** - Mocha / Latte / High contrast. Applies to the app itself; terminal colours are set under Terminal.
  - *Mocha (default dark)* - Catppuccin Mocha.
  - *Latte (light)* - Catppuccin Latte. Light background, dark text, for bright rooms and projector demos.
  - *High contrast (dark)* - Mocha with the muted text and borders lifted, for reading in direct sunlight.
- **Density** - Compact / Comfortable / Cozy. Drives the row padding on the connection and credential trees. Compact is the default; Cozy works well on a 4K monitor.
- **UI font size (px)** - the size of the main text: tree rows, menus, descriptions, fields. Field labels, badges and secondary columns (a host next to its name) are a step smaller, titles a step larger, and no text goes under 10px; fields and buttons grow with it. 11-18, default 13. The terminal has its own font size.
- **Compact title bar (experimental)** - desktop, off by default, applies after a restart. Drops the system title bar: the tab bar (and a detached window's top bar) takes its place, so terminals get the extra row. Drag the empty part of the bar to move the window, double-click it to maximise. Windows and Linux get minimise / maximise / close buttons at the right end; macOS keeps its traffic lights. The log tail window keeps the system frame.
- **Show session uptime in tab bar** - opt-in. A small "5m" / "2h" timer next to each connected tab's name.
- **Show server status for the focused session** - load, memory, disk and users of the focused session's host in the status bar, every 10 s, from a read-only probe on the host.
- **Warn about failed systemd units** - a red "N failed" next to the server status. Single units can be ignored per host in System status > Services.

### General > Connection tree

- **Jump host marks** - Off / Bastions only (default) / Bastions and routed connections. See *Jump host marks* in section 3.
- **Color tag as row background** - opt-in. In addition to the 3px left strip, tints the whole row with the connection or folder's colour tag.
- **Emphasise active session row** - opt-in. The tree row of the focused terminal tab gets a brighter highlight, so it stands out from other live connections.

### General > Window & startup

- **Minimise to tray** - the minimise button hides the window into the system tray instead of dropping it to the taskbar. Saved as `minimize_to_tray`.
- **Close to tray** - the close button hides the window into the tray instead of quitting; use **Quit** from the tray menu to exit. Saved as `close_to_tray`. SSH sessions and port forwards keep running while hidden. Without it, closing the window with a session alive asks first. Tray options do not apply on macOS (minimising goes to the Dock, and the menu-bar icon offers Show window / Quit). On Linux the tray icon needs StatusNotifier support; stock GNOME needs the AppIndicator extension, and without a visible tray icon close-to-tray makes the window hard to get back.
- **Tray icon** - a click shows or hides the window. The right-click menu has **Show window**; **VPN profiles** and **Tunnels**, each ticked while it runs, where a click starts or stops it without opening the window (a failure comes back as a notification); **Favorites** and **Recent** (the last 10 connected, favorites left out - the same lists as Quick access above the tree), where a click opens the window and connects like a double-click in the tree; **Lock vault**; and **Quit**, which asks first when sessions are open. Empty submenus are left out.
- **Startup: Reopen last session** - **Ask** (default) offers to reconnect the tabs that were open at the last quit once the vault unlocks, **Always** does it without asking, **Never** starts empty (the last session is still remembered). SSH connections, inventory hosts and local shells come back with their titles, tab groups and split panes; quick connects and VNC consoles do not. A pane that cannot reconnect is dropped and its split closed.

### General > Notifications

- **Desktop notifications** - the master switch for OS notifications (saved as `notifications_enabled`, on by default). Off silences every kind below.
- One switch per kind, each on by default (saved as `notify_<kind>`): **Connection prompts** (a host key to confirm, a username, a password or code, a VPN login that did not finish), **LLM (MCP) approvals** (a command to approve, connections or a facts run the LLM prepared), **Session sharing** (a guest waiting to join), **Programs in the terminal** (OSC 9 / 777 from a program, such as Claude Code waiting for your input) and **Updates** (a new version, once per version).
- Except for updates, a notification shows only while the app is in the background. The taskbar flash for a prompt does not depend on these switches. A failed start or stop from the tray menu answers only to the master switch.

### General > Updates

- **Check for updates** - on by default. The app asks GitHub Releases 5 s after launch and then every 6 hours, falling back to sshtool.app when GitHub is unreachable; a new release shows as a green pill in the status bar. Off means the pill never appears and no request leaves the app. No telemetry: the request is a plain GET.
- **Channel** - **Stable** (releases only, the default) or **Release candidates** (also the `vX.Y.Z-rcN` test builds of the next release; leaving the channel keeps a candidate until the next release overtakes it).
- **Install update** - **Check now**; when a newer build exists, the release notes open with a download and **Restart and install**. The status-bar pill opens the same dialog.

### Terminal > Terminal

- **Font size** - the current size and a reset to 13; Ctrl+wheel (a two-finger pinch on touch screens) zooms inside any terminal.
- **Font family** - a CSS font-family stack. Defaults to `ui-monospace, 'JetBrains Mono', Menlo, monospace`. Clear to reset.
- **Color scheme** - pick from the built-in list, with a live preview.
- **GPU rendering (WebGL)** - draws the terminal on the graphics card. Off by default: on some GPUs it garbles text. Applies to newly opened tabs. On Android terminal tabs always use canvas; the setting still applies to recording playback there.
- **Copy / paste** - Windows / Linux / macOS model, picked from your OS on first launch. *Windows*: Ctrl+Shift+C / Ctrl+Shift+V, right-click copies a selection or pastes, Ctrl+C copies and clears a selection (with none it is SIGINT). *Linux*: copy on select, Ctrl+Shift+C/V or middle-click, right-click pastes, Ctrl+C is always SIGINT. *macOS*: Cmd+C / Cmd+V, right-click pastes.
- **Scrollback (lines)** - lines kept per tab. Default 5000, range 500..100000. New sessions get the limit at once; open terminals adopt it but do not grow their buffer retroactively. After a detach, redock or reload only the last ~8000 lines come back.
- **Release background scrollback (s)** - frees a hidden tab's scrollback after this many seconds to save memory; it comes back when you return to the tab. 0 = at once, -1 = never.
- **Auto-close tab on clean exit** - a tab whose shell exits cleanly (`exit 0`, Ctrl+D) closes. Errors and dropped connections stay open so you can read the reason.
- **Show when each command was run** - the time at the right edge of each command line. Always recorded, so it also shows commands run before you turned it on.
- **Copy button on command output** - point at the right side of a command's output and a Copy button copies the command and everything it printed. Ctrl+Shift+click selects a command and its output with this option off too.

### Terminal > Shells

- **In-app local shell** - which shell the top-bar **Local shell** button (labelled `Local: <shell>`) opens on a plain click. **Auto** lets the app pick: on Windows WSL when present, then PowerShell, then cmd; elsewhere `$SHELL`. The chevron next to the button opens any of the others one-off and has a "Default for plain click" selector that mirrors this setting. Saved as `local_shell_kind`.
- **Start in directory** - where a local shell opens. Empty means your home directory. A saved local-shell connection can override it in the connection editor. For **WSL** this takes a Linux path (`/srv/app`); a Windows path works too and is mapped to `/mnt/...`. Saved as `local_shell_dir`.
- **Connections in the local shell** - `ssh`, `scp`, `sftp` and `git` in a new local shell reach the connections of the tree by name, see [Connections in the local shell](#connections-in-the-local-shell-ssh-scp-sftp-git). Off by default. Saved as `shell_ssh`, on this machine only.
- **External terminal** - four cards on Windows: **Windows Terminal** (falls back to PowerShell when `wt` is not installed), **PowerShell**, **Command Prompt** and **WSL (default distro)** (runs `ssh` inside WSL, with its OpenSSH client, `~/.ssh/config` and `known_hosts`). It drives **External OS terminal** in the local shell menu (a fresh shell, nothing attached) and **Open in external terminal** on a connection's right-click (runs `ssh user@host` with the resolved port and jump chain). macOS always uses Terminal.app; Linux uses `$TERMINAL` when set, else the first of `x-terminal-emulator`, gnome-terminal, konsole, xfce4-terminal, alacritty, kitty, foot, xterm. Saved as `external_terminal_kind`.

### Terminal > Snippets

Add, edit and delete command snippets (see [Snippets](#snippets)). List on the left, editor on the right; tags are comma-separated.

### Terminal > Workspaces

Save the current tab set as a new workspace, overwrite one, open or delete (see [Workspaces](#workspaces)). The status bar's Workspaces popover does the same.

### Terminal > Session recording

Right-click a tab (or use the command palette) to record a session's terminal output to an asciicast v2 `.cast` file, replayable with asciinema or any web player. Only output is written, never keystrokes, so typed passwords do not land in the file; what the session prints does, in plaintext, and the file is not encrypted.

- **Recordings folder** - **Browse recordings...** lists and plays them; **Change folder...**, **Reset to default** and **Open folder**.
- **Ask before starting a recording** - a confirmation, so a misclick does not quietly start writing the session to disk.

### Connections > Connection

- **Connect timeout** - seconds, default 20. Applies to the TCP dial and SSH handshake on every hop, and to opening a channel through a bastion. Raise for slow links, lower to fail fast. Saved as `connect_timeout_seconds`.
- **Auto-reconnect** - for sessions with auto-reconnect on: **Attempts** (default 5) and **Longest wait between attempts** (default 16 s); the wait doubles from 1 s.
- **Connect all** - opening a folder or a multi-selection: **Handshakes at once** (default 4, at most 10), **Pause between starts** (default 150 ms, at least 50) and **Ask before connecting more than** (default 5 hosts). Every handshake in progress counts against a bastion's sshd `MaxStartups` (default 10); past it new ones are dropped as "handshake failed: EOF".
- **Shared bastion** - **Keep open after last session**: how long the shared connection to a jump host stays open after the last session through it closes (default 10 s, 0 closes it at once).

### Connections > Network profiles

VPN profiles: WireGuard built in, NetBird, Tailscale, OpenConnect, OpenVPN and Check Point through plugins, and each profile's app proxy. See [Network profiles](#network-profiles).

### Connections > Liveness probe

Reachability dots on connection rows in open folders; see *Liveness probe* in section 3. **Enable liveness probe**, **Keep the WireGuard tunnel warm while probing** (off: the probe rides an open tunnel but does not hold it up), **Also probe dynamic inventory hosts** (running entries only) and **Re-probe every** N seconds (at least 10).

### Connections > Browser launcher

- **Browser path** - used by a SOCKS5 forward's **Open URL...** action. Detected engines: Chromium and Firefox families.
- The launcher always uses a temporary profile; your main browser's cookies and history stay untouched.

### Security > Vault

- **Auto-lock after idle (minutes)** - 0 = never (default). Mouse movement, key presses and scrolling reset the timer. On timeout the vault locks while open SSH sessions and port forwards keep running. After a lock the next unlock asks for the master passphrase even when the auto-unlock sidecar is there, until you unlock explicitly - otherwise the lock would be invisible.
- **Unlock vault** / **Lock now** - Lock now forgets the in-memory key and the auto-unlock sidecar, so the next launch asks for the passphrase too. Should the sidecar resist removal, a message says that the next launch may still open the vault by itself.
- **Change master passphrase** - current, new and confirm. Re-encrypts every secret with a key from the new passphrase and refreshes the auto-unlock sidecar (if that cannot be written, auto-unlock is turned off and a message says so). Existing backups still need the old passphrase: make a fresh backup right after.
- Where the platform keeps the auto-unlock sidecar in the older format (its key can fall back to the hostname), a warning says so; Lock now removes the sidecar.

### Security > External secrets

KeePass databases, Bitwarden / Vaultwarden and Infisical, one tab each: where credentials can read their secrets from instead of the vault. See [Credentials](#credentials).

### Security > Known hosts

The host keys you accepted with **Trust & remember**: the address, the connections and inventory hosts at that address (and those with it as a typed jump host), the key type and fingerprint, and when you accepted it. The filter finds an address, a connection name or a fingerprint.

- **Forget** removes a key after a confirm, for example when a server was reinstalled or a key was accepted by mistake. The next connect asks you to accept the key again. Sessions that are open stay open. With a filter set, **Forget these N...** removes everything it shows.
- **Used by** compares addresses only: a connection whose port comes from its folder is listed for every port of that address. "None found" does not prove a key unused: an inventory host that is reached at another address than the listed one (through its folder's bastion), that bastion, and a jump host from an Ansible inventory are not looked up.
- With sync on, the list is part of the profile. A key you forget does not start a push by itself: push afterwards, or a later pull can bring the key back.

### Security > Audit log

A local, append-only record of sensitive operations: vault unlock / lock / passphrase change, backup create / restore, SSH connect / disconnect, what **Run command** ran on which server, forgotten host keys, database writes, LLM (MCP) actions when their logging is on. It lives in `audit.db` next to the rest of your data and normally stays on this machine: backups and sync leave it out. Only if `audit.db` cannot be opened do events go to `store.db`, which backups and sync include. Audit rows a restored older backup brings back in `store.db` move into `audit.db` on the next start.

- **Insights** - for 7 / 30 / 90 days or all: events, SSH connects, time connected, average and longest session, activity by hour, top hosts, top actions, LLM actions, and failures and denials. Clicking an item filters the list below.
- The event list: **Filter**, **Limit**, sort by time or action, expand a row's details, **Export CSV**.
- **Retention** - **Keep events** for a fixed time (30 days up to 5 years) or **Forever** (the default). With a time set, older events are deleted right away (after a confirm) and then at every start and once a day; the change itself is logged. It applies to this machine only: the setting is kept outside the profile, so neither sync nor a backup restore carries it, and it never deletes another machine's history. **Delete events older than (days)** and **Purge** clear old events once, by hand.

### Data > Backup & restore

The vault, the SQLite store, and all settings are bundled into a single encrypted file sealed with your vault master passphrase (Argon2id 64 MiB / XChaCha20-Poly1305). Backups land in `<DataDir>/backups/`. The SQLite snapshot is taken via `VACUUM INTO`, so it's consistent even mid-write.

- **Automatic daily backup** - when on, a background scheduler takes a backup at app start and then once every 24h. It needs the auto-unlock sidecar to recover the passphrase without prompting; if the vault is locked and no sidecar is set up, the run is silently skipped. A remembered passphrase that no longer opens the vault makes no backup either, and nothing older is pruned for it.
- **Keep last N** - auto-backups (`ssh-tool-auto-*`) and pre-restore safety snapshots (`pre-restore-*` directories, written before every restore) are pruned to the same N (default 7). Manual backups (`ssh-tool-backup-*`) are never auto-deleted.
- **Create backup now** - manual snapshot button.
- **Restore** - decrypts the chosen backup, verifies its embedded SHA-256 checksums, snapshots the current store + vault to `backups/pre-restore-<ts>/` as a safety undo, then **stages** the new files in `<DataDir>/pending-restore/`. The actual swap runs at the next app start, before SQLite reopens the store - in-process Windows file handles otherwise reject the overwrite. Quit and reopen the app to complete the restore. The auto-unlock sidecar is invalidated by the swap. The safety copy is sealed with the passphrase the vault has now; when the backup is from before you changed it, Restore asks for both. Without the present one (forgotten, or a damaged vault file) leave it empty: the safety copy is then sealed with the backup's passphrase.
- **Delete** - removes a backup file from the list.

The backups directory is intentionally next to the live data so crash-recovery doesn't depend on external storage. For off-site safety, copy the `.sshtool-backup` files elsewhere - they are fully self-contained and verified by the passphrase + checksums on restore.

### Data > Sync

Personal multi-machine sync. The whole profile travels: connections, folders, credentials, the vault, custom icons, settings, snippets, workspaces. Pick a **Transport** at the top of the section, set the **sync passphrase** once (it applies to every backend), then use **Status**, **Manual sync**, and **Automatic** below.

**Transports.** Five backends, all interchangeable - the snapshot and the push/pull logic are identical, only where it lands differs:

- **WebDAV** - any server you control (Nextcloud, Apache mod_dav, `rclone serve webdav`, ...). URL, username, password. HTTPS required (plain http only for localhost).
- **SSH / SFTP** - a directory on any SSH server; auth reuses a vault credential or a key/password you type in.
- **Dropbox**, **OneDrive**, **Google Drive** - your own cloud account. See [Cloud sync](#cloud-sync) below.

**Encrypted before upload.** The snapshot is the same sealed envelope backups use (argon2id + XChaCha20-Poly1305), locked with a **sync passphrase** independent of the vault passphrase. The remote only ever stores ciphertext plus a tiny meta file with a version counter - a compromised host learns nothing.

**Sync passphrase - one place.** The passphrase seals the snapshot on whichever backend is active, so it is a single field at the top of the section, not per-backend. It lives in this machine's vault (sync needs an unlocked vault). A pull never touches it, nor this machine's own login to the sync storage (the WebDAV or SFTP password or key typed here, the Dropbox, OneDrive or Google Drive sign-in; a credential picked from the tree comes and goes with the profile), its catalog sign-ins and the master passwords of its KeePass databases and Bitwarden servers. Use the same one on every machine. Changing an existing passphrase asks for confirmation: it invalidates pulls of any snapshot sealed with the old value until you push a fresh one over it.

**Manual sync.** **Push** sends this machine's profile to the server. **Pull** replaces this machine's profile with the server's - applied **live, with no restart**: the connections appear immediately and open SSH sessions stay up. (When the vault that comes with it has another passphrase, changed on the other machine or never the same, the app asks for it and applies the secrets right away. That passphrase is this machine's from then on. If you cancel, it depends on auto-unlock: with it on, the secrets come with the next start, which asks for that passphrase, and auto-sync waits until then. Without it, and on Android also with biometric unlock, nothing is kept: the server still counts as newer, and you pull again when you have the passphrase.) The host list of a dynamic folder that refreshes itself is replaced only by a newer one (or when the pull brings other settings for the folder), and then refreshed from the provider right away; a folder that is new on this machine starts refreshing at once. The hosts of an SSH config folder are always this machine's own. A version counter keeps it safe: Push is refused when the server has changes this machine hasn't pulled; **Force push** overwrites it deliberately. When two machines push at the same moment, the server can hold only one of the two: the other machine says so, keeps its changes, and you choose there between Pull and Force push. A pull that meets a push still under way waits a few seconds for it.

**Automatic** (opt-in):

- **Auto sync** pushes your changes ~90 seconds after you stop editing (and on quit), and checks the server for newer versions every N minutes (default 5). When another machine pushed a newer version, a status-bar pill and a toast offer a one-tap pull. Auto-push is skipped while the server is ahead - conflicts are yours to resolve.
- **Apply incoming changes automatically** pulls newer versions in the background instead of just notifying - but only when this machine has no unsaved changes *and* you aren't mid-edit (no text field focused, no dialog open). Otherwise it waits for an idle moment or leaves the notification (also when something changed here while it waited), so a pull never rearranges the tree out from under you.

**New machine setup**: fill in the transport, hit Pull (applies live), and if prompted, unlock once with the vault passphrase from the source machine. If you cancel that prompt, the connections are up to date and the passwords and keys are not. With auto-unlock on they come with the next start, which asks for that passphrase. Otherwise, and on Android always, nothing is kept: the remote still counts as newer, and you pull again when you have the passphrase. Push and pull are recorded in the audit log.

<a id="cloud-sync"></a>

#### Cloud sync (Dropbox, OneDrive, Google Drive)

Sync to your own consumer cloud account instead of a server. Sign-in is OAuth with PKCE and a loopback redirect: you click **Connect**, a browser tab opens, you authorize, and a refresh token is stored in this machine's vault. As with every backend the provider only ever holds the sealed snapshot - it never sees your connections or secrets.

You supply your **own app credentials** (a one-time setup per provider), so the sync runs entirely through your own cloud account - there is no shared ssh-tool app and no shared rate limit. Each panel shows the exact **redirect URI** to register, with a Copy button.

- **Dropbox.** In the [Dropbox App Console](https://www.dropbox.com/developers/apps), create an app with **Scoped access** and **App folder** access. Under Permissions enable `files.content.read` and `files.content.write` (then Submit). Under Settings - OAuth 2, keep **Allow public clients (PKCE)** on and add the redirect URI the panel shows. Paste the **App key**. The sync folder inside the app folder is configurable.
- **OneDrive.** In the Azure Portal (Entra ID) register an app, add a **Mobile and desktop applications** platform with the redirect URI the panel shows, and grant the `Files.ReadWrite.AppFolder` + `offline_access` delegated permissions. Paste the **Application (client) ID**. Pick an **account type** - personal (`/consumers`), work / school (`/organizations`), or either (`/common`) - to match your account and the app's "Supported account types". A business-only OneDrive works with the work / school option.
  > OneDrive is not yet verified against a live account. It shares the tested Dropbox / Google sign-in and transport plumbing, but treat it as beta.
- **Google Drive.** In the Google Cloud Console create an OAuth client of type **Desktop app**, and add the `drive.appdata` scope on the OAuth consent screen. Paste the **client ID** and **client secret**. Google requires a secret even for a Desktop app - it is not truly confidential for an installed app, but is kept in this machine's vault. Google accepts any loopback port, so no redirect URI needs registering.

Each backend tracks its own version counter, so switching backends never triggers a false "this machine is ahead". To connect a fresh machine to the same cloud account, register the same app credentials there and Connect; the first Pull brings the profile down.

### Data > Import, Data > Export connections

See [Import / Export](#import-export).

### Integrations > LLM (MCP) access, Integrations > Session sharing

See [Share a session with an LLM (MCP)](#llm-mcp) and *Share a session to a web browser* in section 7.

### Integrations > Desktop integration

Per-user, no administrator rights.

- **Install to ...** - when ssh-tool runs from somewhere it is not installed (a download folder) - offered at startup once the tree has a connection or a catalog (not while it is empty, as on the first start right after the vault is created) - copies it to the per-user install location and creates the Start menu / applications menu entry; it stays updatable from inside the app. **Replace the installed copy** when another copy is installed; **Don't offer this at startup**; **Remove desktop integration** deletes the entry, icon and copy (connections, credentials and settings are not touched).
- **Unattended install (Intune and other deployment tools)**: `ssh-tool.exe --install` does the same per-user install without a window and exits with 0 (done) or 1 (failed, with the reason on the console); `--quiet`, `/quiet` and `/S`, which deployment tools often add, are accepted and change nothing (it never asks anything); add `--no-url-handler` to leave the `ssh-tool://` link handler alone (neither registered nor re-pointed). On Windows it also registers that handler (catalog "Open in ssh-tool" links) and an entry in Installed apps (HKCU, version in `DisplayVersion`, kept current by in-app updates). Running it with a newer exe upgrades in place. `ssh-tool.exe --uninstall` removes the copy, the Start menu entry, the Installed apps entry and the link handler; connections, the vault and settings stay. For Intune: a Win32 app with install command `ssh-tool.exe --install`, uninstall command `ssh-tool.exe --uninstall`, install behaviour **User**, and as detection rule the file `%LOCALAPPDATA%\Programs\ssh-tool\ssh-tool.exe` or the registry value `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\ssh-tool` `DisplayVersion`. On Linux the same two options install into `~/.local/bin` with the applications menu entry.
- **File manager** - adds **Open in ssh-tool** to the right-click menu on directories: Windows Explorer (folder and folder background), KDE Dolphin and the GNOME Nautilus Scripts submenu. It opens the default local shell as a tab already in that directory. Not on macOS yet. It runs `ssh-tool --open-dir <path>`, which also works from scripts.
- **Links** - binds `ssh-tool://` links to this app, so "Open in ssh-tool" buttons on a web page or in another tool launch it.
- A registration that points at a different copy of ssh-tool than the one running is flagged, with a button to re-register it here.

### Diagnostics > Logs, Diagnostics > About

**Logs** is a live tail of backend log lines (the last 2000); the persistent `app.log` rotates at 5 MiB and keeps the last 3. See [Logs](#logs). **About** shows the version, commit, schema, platform, installed plugins, data and log locations and the bundled components. Its links open the GitHub repository, the issue tracker, the user guide, this version's release notes, the website, the VPN plugin releases and **Report a security issue** (a private report to the maintainer, not a public issue).

---

<a id="logs"></a>
## 20. Logs

The backend's `log.Printf` output is teed three ways: a ring buffer
(cap 2000 lines) feeding the live in-app tail, stderr (visible in
dev / when launched from a terminal), and a rolling file on disk.

The file lives under `%APPDATA%\ssh-tool\logs\app.log` on Windows
(equivalent XDG dir on Linux) and is rotated at 5 MiB with three
historical files retained (`.1`, `.2`, `.3`). The current file path
is shown above the live tail in the Logs panel.

The Logs panel offers:

- **Filter** - substring filter against the lines.
- **Enabled** - toggle the ring + event emit. When off,
  `log.Printf` still writes to stdout but the in-app tail goes
  quiet. Persisted as `app_log_tail_enabled`.
- **Auto-scroll** - sticks to the bottom on new lines.
- **Clear** - empties the ring.
- **↻** - re-fetch snapshot from backend.

Useful for diagnosing failed SSH connects, slow RDM imports,
opkssh OIDC flow problems.

---

<a id="keyboard-shortcuts"></a>
## 21. Keyboard shortcuts

### Global

| Combo | Action |
|-------|--------|
| **Ctrl/Cmd+K** | Open Quick palette |
| **Ctrl/Cmd+Shift+P** | Open Snippet palette (fires into active terminal) |
| **Ctrl/Cmd+S** | Save the open editor (connection / folder / credential) |
| **F2** | Rename the selected connection or folder in the tree, in place |
| **Esc** | Close Quick palette (a typed query is cleared first) / modal / context menu |

The `?` button next to the top-nav Search opens **Help**: links to this user guide, the release notes and the issue tracker, and a cheat sheet of every shortcut and mouse gesture (the same as this table).

### Terminal tab navigation

Active only while the Terminal view is showing - they don't hijack
combos elsewhere in the app.

| Combo | Action |
|-------|--------|
| **Ctrl+Tab** | Next tab (wraps around) |
| **Ctrl+Shift+Tab** | Previous tab (wraps around) |
| **Ctrl+1** ... **Ctrl+8** | Jump to tab N |
| **Ctrl+9** | Jump to last tab (Chrome / VS Code parity) |
| **Ctrl+Shift+W** | Close active tab |
| **Ctrl+Shift+T** | Reopen most recently closed tab (32-deep stack, SSH only - local shells lose identity on close) |

The shifted Close / Reopen variants are intentional: plain
`Ctrl+W` and `Ctrl+T` map to `delete-word` and `transpose-chars`
in readline, and we don't want to fight the embedded shell. Tab
switches restore focus to the active pane's xterm so you can keep
typing without an extra click.

### Terminal

| Combo | Action |
|-------|--------|
| **Ctrl+F** | Open search bar |
| **F3** | Next search match |
| **Ctrl+wheel** | Zoom in/out |
| **Ctrl+Shift+L** | Force a clean redraw (clears the WebGL glyph cache - fixes the rare full-screen-TUI ghosting; plain Ctrl+L stays the shell's clear-screen) |
| **Ctrl+Shift+C / V** | Copy / paste (Windows mode) |
| **Cmd+C / V** | Copy / paste (Mac mode) |
| **Middle-click** | Paste (Linux mode, on selection) |
| **Right-click in pane** | Smart copy/paste toggle (Windows mode) |

### Tree

| Combo | Action |
|-------|--------|
| **Ctrl/Cmd+click** | Toggle into multi-selection |
| **Shift+click** | Range select (cross-folder) |
| **Arrow Up / Down** | Move focus + auto-select next/prev visible row |
| **Home / End** | Jump to first / last visible row |
| **Arrow Right / Left** | Expand / collapse folder |
| **Enter** | Connect (on a connection) - single or fan-out for multi-select |
| **Space** | Select without connecting |
| **Double-click connection** | Connect |
| **Delete** | Delete selected connection / folder (confirm modal - Enter confirms, Esc cancels) |
| **Esc** | Clear an active name filter; with none, back to the home pane |
| **Right-click** | Open context menu (positions itself to stay on-screen) |
| **Right-click empty area** | New connection / New folder at root |

The Arrow Up / Down navigation walks rendered rows (collapsed
subtrees are skipped) and wraps at the edges. The selected row is
scrolled into view automatically; sidebar scroll position is
preserved across edits / reloads.

### Multi-line paste guard

| Combo | Action |
|-------|--------|
| **Enter** / **Y** | Confirm paste |
| **Escape** | Cancel paste |

### Snippet palette

| Combo | Action |
|-------|--------|
| **Ctrl/Cmd+Shift+P** | Open / close |
| **↑ / ↓** | Navigate matches |
| **Enter** | Send highlighted snippet to active terminal |
| **Esc** | Close |

---

<a id="android-mobile"></a>
## 22. Android / mobile

The same app runs on an Android phone (arm64, DeX-ready) - it is the
desktop Go core compiled for android via the NDK, not a separate
codebase. Every release attaches a signed `ssh-tool-android-arm64.apk`
(install steps in the README); a newer APK installs over the old one and
keeps your data. The installed app id is `app.sshtool`. What changes on
a phone:

### Vault unlock with biometrics

On first launch you set the master passphrase as on desktop. Tick
"Unlock with fingerprint / face next time" and the passphrase is
stored in the device's Keystore-backed encrypted store; the next
launch prompts the fingerprint / face sensor and unlocks without
typing. The passphrase never enters the WebView - the unlock happens
server-side in Go after a successful biometric prompt. Anyone who can
pass your device biometrics can open the vault (convenience trade-off,
same warning the UI shows). If the prompt can't show (e.g. launched
while the screen is locked) it falls back to the passphrase field
after a few seconds. There is no machine-bound auto-unlock sidecar on
mobile.

### Single-pane layout

Small screens use a single-pane layout instead of the desktop
tree + detail split: tapping a connection (or credential, or dynamic
host) slides in its detail view, and the system Back (button or
gesture) returns to the list - it steps detail -> list -> tab and only
exits the app at the root. A plain tap on a folder row expands or
collapses it; a long-press opens the folder menu (Rename, settings,
etc). The top nav collapses to icon-only tabs.

### On-screen key bar

A key bar sits above the keyboard in a terminal session with the keys
a phone keyboard lacks: Esc, Tab, Ctrl, Alt, arrows, Home/End,
PgUp/PgDn, and common control combos (^C ^D ^Z ^L ^R ...). Ctrl and
Alt latch - tap Ctrl then a letter to send the control byte. Tapping
the terminal focuses it and opens the keyboard. Two-finger pinch
changes the font size live.

### opkssh login

opkssh OIDC login opens your system browser via an Android intent;
after you authenticate, the loopback callback completes the login
in-app and the SSH session connects.

### Background sessions

A foreground service keeps a live SSH session (and its sockets) alive
when the app is backgrounded; a persistent notification shows while
sessions are open and clears when the last one closes. On Android 13+
the app asks for notification permission on first launch.

### What is desktop-only

Detach/redock multi-window, system tray, the SOCKS browser launcher,
"open in system terminal", the local-shell tab, the self-updater (no
in-app update on android yet - sideload a newer APK from
sshtool.app), and the SFTP native drag-out are desktop features and
are not present on mobile. VNC on mobile is untested.

<a id="how-to"></a>
## 23. How-to

Step-by-step recipes for jobs that touch several parts of the app. Each step names the screen and the field as the app shows them; the linked sections explain the details.

<a id="howto-vpn-jump"></a>
### A host behind a VPN and a jump host, with opkssh

Goal: reach `app1.internal.example.com`, which only the bastion `bastion.example.com` can reach, and the bastion only over the customer's WireGuard; log in with an opkssh certificate.

1. **The VPN.** Settings > Network profiles > **+ New profile**, kind **WireGuard**. Paste the customer's `wg-quick` config and save. Leave the mode on **Always**, or pick **Auto** when the bastion is also reachable directly from the office. See [WireGuard profiles](#network-profiles).
2. **The login.** Credentials > `+` > **opkssh**. Paste the provider YAML your identity provider team gave you (issuer, client ID, redirect URI). The first connect opens a browser to sign in; the certificate and key then live in the vault and renew on their own. See [Credentials](#credentials).
3. **A folder for the customer.** New folder `customer-a`. In its editor: **General > Credential** = the opkssh credential, **Username** = your login, **Connection > Network** = the WireGuard profile. Save. Everything under the folder now inherits both.
4. **The bastion.** New connection `bastion` in that folder, **Hostname** `bastion.example.com`. Connect once to accept its host key.
5. **The host.** New connection `app1` in the same folder, **Hostname** `app1.internal.example.com`. On **Connection > Path** click **Edit chain**, add a hop, pick **Saved connection** > `bastion`. Save.
6. **Connect** `app1`. The Path card shows this computer > the VPN > the bastion > app1 (below, a host behind a bastion, without a VPN); the first hop goes through the tunnel, which comes up on demand and stops on its own when idle.

![Connection tab: the Path card with a saved-connection bastion before the host](https://raw.githubusercontent.com/fpenezic/ssh-tool/main/docs/howto/jump-chain.png)

Tips: set the chain on the folder instead of the connection when every host there sits behind the same bastion (a bastion inside that folder connects directly). The tree marks routed connections (Settings > Connection tree > **Jump host marks**). A plugin VPN (NetBird, Tailscale, OpenConnect, OpenVPN, Check Point) works the same way once its plugin is installed from **Plugins & proxy**.

<a id="howto-prod-data"></a>
### Kafka or a database on a host behind SSH, read-only for production

Goal: look at the production PostgreSQL and Kafka that listen on `127.0.0.1` of `db1.example.com`, without port forwards and without any chance of writing.

1. **The login.** Credentials > `+` > **Password**, with the database user as the default username. (A KeePass, Bitwarden or Infisical credential works too.)
2. **Mark production.** On the `prod` folder: **General > Ask before opening** = **On**, so nothing there opens by a slip, and **Sensitive** = **On**. The LLM (MCP) cannot touch anything under it, and statements that change data ask first.
3. **Read-only for the whole folder.** In the `prod` folder editor, **Services**: turn the database switch on, **Engine** = PostgreSQL, **Login** = the credential, **Writes** = **Read-only**. For Kafka, below it: turn Kafka on, **Bootstrap servers** `127.0.0.1:9092`, **Writes** = **Read-only**. Save. Hosts under the folder inherit it; a host without a database turns its own switch off.

   ![A folder's Services tab: PostgreSQL and Kafka on, both with Writes set to Read-only](https://raw.githubusercontent.com/fpenezic/ssh-tool/main/docs/howto/services-readonly.png)

4. **Open it.** Select `db1`, then **Open database** (or **Open Kafka**) on its Services tab; or set **General > Double-click opens** = **Kafka** for a host that exists for its cluster. The Database or Kafka tab rides the host's SSH session: the address `127.0.0.1` is the database host's own loopback.
5. **Look around.** Database: the tree, a query tab (Ctrl+Enter runs the statement under the cursor), **Export to CSV...** on a table. Kafka: open a topic, pick **Last N in topic** and press **Consume**. A write is refused by the app itself, whatever the login allows.

Tips: a login with read-only grants is still the real guarantee; the app's read-only mode is the second lock. A folder can list several databases (**prod**, **stage**) for every host under it; see [Several databases on one host](#databases).

<a id="howto-ci-runner"></a>
### A GitLab CI job that reaches customer networks

Goal: CI jobs that deploy to hosts inside two customers' VPNs, without changing `.gitlab-ci.yml`.

1. **The VPNs.** Create a network profile per customer (see the first recipe) and connect each once, so the app learns its routes.
2. **The app proxy.** Settings > Network profiles > **Plugins & proxy** > **App proxy**: turn it on. On each customer profile's **Proxy** tab tick **Reachable through the app proxy**; add **Extra networks** or **Extra DNS domains** if the server pushes none. On Linux with a native Docker (not Docker Desktop) set the proxy's listen address to the docker bridge (`172.17.0.1`).
3. **The runner.** In GitLab create a runner (*New runner*) and copy its token. In the app: **CI runner** (under Plugins & proxy) > **Set up here**: the GitLab URL, the token, a job image. Or **Import config.toml** from an existing runner. Tokens go to the vault.
4. **Start.** It needs Docker. The app creates the jobs' network, a gateway container and the runner; the jobs' traffic to the customers' networks goes through the VPNs, everything else (clone, cache, registries) as usual.
5. **Run a pipeline.** A job reaches `10.20.0.15` (customer A) and `db.internal.example.com` (customer B's DNS domain) by address or name, at the same time.

Tips: names only the customer's DNS knows go in **Extra hosts**. A connection with a jump host can be reached through the proxy too (the jump-host switch on the App proxy page). The runner is per machine and is not synced. See [CI runner](#network-profiles).

<a id="howto-migrate"></a>
### Moving from Devolutions RDM, MobaXterm or PuTTY

Goal: your existing sessions in ssh-tool, organised so that credentials are set once per folder.

1. **Export from the old tool.** RDM: export the connections as JSON. MobaXterm: right-click **User sessions** > **Export** (`.mxtsessions`). PuTTY / KiTTY: `reg export "HKCU\Software\SimonTatham\PuTTY\Sessions" putty-sessions.reg`. Or your `~/.ssh/config`.
2. **Import.** Settings > **Import**, pick the source, load the file. Pick a **target folder** to keep the imported tree apart. Imports only add, so re-running is safe; the summary lists what needs attention (external credentials, key files).
3. **Credentials.** Imports carry no passwords (MobaXterm and PuTTY never export them). Create them once in Credentials: a **Password**, an **Import pasted key** for an existing private key, or a **From KeePass** / **From Bitwarden** reference (next recipe).
4. **Set them on folders, not hosts.** Select a folder, **General > Credential** and **Username**; every connection under it inherits. Override on a single connection only where it differs. Multi-select several connections (Ctrl+click) to change a field on all of them in one go.
5. **Jump hosts and VPNs** the same way: on the folder (first recipe).
6. **Check.** A connection's **Advanced > Resolved & inherited** shows each value and where it comes from.

Tips: PuTTY `.ppk` keys import directly (converted to OpenSSH). ssh_config `IdentityFile` paths are only noted by the import; its summary offers **Add key** for each. See [Import / Export](#import-export).

<a id="howto-secrets"></a>
### Passwords and one-time codes from KeePass, Bitwarden or Infisical

Goal: keep secrets in the password manager you already use; ssh-tool reads them at connect time and stores nothing of its own.

1. **Register the source.** Settings > **External secrets**, the KeePass, Bitwarden or Infisical tab. KeePass: the `.kdbx` (local, WebDAV or SFTP), its master password and key file. Bitwarden / Vaultwarden: the server URL, an API key and the master password. Infisical: the server URL and a machine identity's key. The access secrets are sealed in ssh-tool's vault, so unlocking ssh-tool opens them too.
2. **Pick an entry.** On a folder or connection, next to **Credential**, click **From KeePass** (or **From Bitwarden** / **From Infisical**) and choose the entry and field: the password, a custom field with a private key, or an attachment. ssh-tool creates a credential that points at it and assigns it.
3. **One-time codes.** If the server also asks for a verification code and the entry has a TOTP, set **One-time code from** on the folder or connection to that item. The password answers the password question and the TOTP the code question.
4. **Connect.** The secret is read at that moment; a remote database that cannot be fetched uses its last copy and says it is stale.

Registrations are per machine: credentials travel with sync, the KeePass / Bitwarden / Infisical registrations do not. On a machine where no store of that kind is registered, the credential shows **unavailable here** in the list and a note in its editor, the status bar lists it under issues (**Open Settings** goes to the right tab), and a VPN login that asks for the password says which credential could not be read and why.

Tips: entries are linked by ID, so renaming or moving them in the manager does not break anything. An OpenConnect VPN profile can take its second password from a TOTP the same way. Keeping the password and the TOTP in one item puts both factors in one place. See [Credentials](#credentials).

<a id="howto-sync"></a>
### The same profile on two computers, with backups

Goal: connections, credentials and settings identical on the work laptop and the home PC, and a backup you can restore.

1. **First machine, sync.** Settings > **Sync**: pick the **Transport** (WebDAV, SSH / SFTP, Dropbox, OneDrive or Google Drive) and fill it in; for the cloud ones follow the app registration steps shown in the panel. Set the **sync passphrase** (it seals the snapshot; the remote only sees ciphertext). **Push**.
2. **Second machine.** Install ssh-tool, set up its vault, then Settings > **Sync** with the same transport and passphrase, and **Pull**. The profile applies live; if prompted, unlock once with the first machine's vault passphrase.
3. **Keep it in step.** Turn on **Auto sync** on both: changes are pushed about 90 seconds after you stop editing and checked for every few minutes; a newer version shows as a pill to pull, or is pulled on its own with **Apply incoming changes automatically**.
4. **Backups.** Settings > **Backup & restore**: **Automatic daily backup** on (needs the vault's auto-unlock on this machine), **Keep last N**, and **Create backup now** before big changes. Copy the `.sshtool-backup` files somewhere else now and then; they are encrypted with the vault passphrase.

Tips: a VPN tunnel runs on one machine at a time; the other machine offers **Take over**. The CI runner and the app proxy's listen address are per machine and do not sync. See [Settings](#settings).

<a id="howto-share"></a>
### Showing a session to a colleague, or to an AI assistant

Goal: let someone (or an LLM client such as Claude Code) see a live session, with you in control.

**A colleague, in a browser:**

1. Settings > **Session sharing** > turn on *Enable session sharing*.
2. Right-click the tab > **Share to browser**. Pick the tabs, **read-only** or **full control**, whether they see the existing scrollback, and the network interface.
3. Send the link, and the certificate fingerprint separately (phone or chat). Their browser warns about the self-signed certificate; they can check its SHA-256 against the fingerprint in the certificate details before continuing.
4. When they open it, their page shows a join code and you get a prompt with their address and a code: allow only if the code they read to you matches. The status bar lists guests; kick one or stop all sharing from there.

**An LLM client (MCP):**

1. Settings > **LLM (MCP) access** > tick *Allow LLM (MCP) access to shared sessions*, then register ssh-tool with the client: the page shows the exact command (`claude mcp add ssh-tool -- <path> --mcp-bridge` for Claude Code) or the **Add to Claude Desktop** button.
2. In the session's pane toolbar, click **Share with LLM** and pick **Read only** or **Read + run**. With Read + run, read-only commands run at once and anything else waits for your **Run** / **Deny**.
3. Ask the assistant about the session. Everything it does is in the audit log; connections marked **Sensitive** are never visible to it.

See [Share a session with an LLM (MCP)](#llm-mcp).

---

## Storage locations

Everything lives in the app's data folder: `%APPDATA%\ssh-tool`
(Windows) or `$XDG_DATA_HOME/ssh-tool`, by default
`~/.local/share/ssh-tool` (Linux).

- **SQLite database** (`store.db`) - connections, folders,
  credential metadata, network profiles, port forwards, known hosts,
  icons, settings, snippets, workspaces. The schema migrates itself on
  start; Settings > About shows its version.
- **File vault** (`vault.enc`) - encrypted credential secrets,
  per-connection passwords, client certificates.
- **Auto-unlock sidecar** (`vault.enc.local.key`) - optional, machine-
  bound (DPAPI on Windows, machine id on Linux); no OS keychain is used.
- **Rolling log file** - `%APPDATA%\ssh-tool\logs\app.log` (Windows)
  or the equivalent XDG dir on Linux. 5 MiB cap, three historical
  files kept (`.1`, `.2`, `.3`). Path shown in Settings > Logs.

## What's not in the app (yet)

- Smart command autocomplete (designs in TODO, discussion pending)
- Biometric vault unlock on the desktop (Windows Hello / Touch ID; Android has it)
- Bulk credential rotation wizard
- Hardware key (FIDO2 / YubiKey) auth
- HashiCorp Vault as a secret backend (the credential kind exists, the integration does not)
- ssh_config import of IdentityFile content without a click per key (security gate)
- Git-as-sync (separate roadmap)
- Installers: Windows ships a plain `.exe` (no MSI / NSIS), Linux has `.deb` / `.rpm` / the apt and dnf repository but no AppImage
- Android: Play Store / F-Droid (updates download the APK through the browser)
- iOS build (shares build tags with Android, not produced)
- Onboarding tour, i18n, full a11y audit

See `TODO.md` for the full backlog.

# Gotchas

Implementation traps and load-bearing context for the ssh-tool codebase.
Two parts:

- **Live gotchas** - these still bite. Read the relevant ones before
  touching a subsystem; assume they are still true but verify against the
  code (a named file/flag may have moved).
- **Archive** - older traps that aren't actively biting but stay useful
  when modifying the named module. If one starts biting again, move it up
  into Live gotchas.

CLAUDE.md links here; it no longer inlines the gotchas (they were ~70% of
that file and loaded every session).

---

# Live gotchas

These still bite. Check the archive below before assuming something is
novel.

1. **Wails v3 OnWindowEvent listeners run in goroutines.** Calling
   `event.Cancel()` from a normal listener races the default handler.
   For close-blocking (warn-before-quit, close-to-tray, minimise-to-
   tray) use `RegisterHook` which runs synchronously. See
   `main.go`: WindowClosing + WindowMinimise.

2. **Wails v3 `@wailsio/runtime` Events wrap payloads.** v2's
   `EventsOn(name, cb)` passed the raw payload as `cb`'s first arg;
   v3 wraps in `WailsEvent`, payload at `ev.data`. Shim in
   `frontend/src/lib/wailsRuntime.ts` keeps subscription sites
   unchanged.

3. **Svelte 5 reactivity isn't deep.** Mutating `tabs[i].status =
   "X"` does NOT notify downstream `$derived` consumers. Reassign
   the array. See `SessionStore.setStatus`.

4. **`SshConnect` IPC blocks until auth+PTY succeed.** Its return is
   itself the "connected" signal. The `session_state` event for
   that transition has already fired by the time the Promise
   resolves and is therefore un-listenable. DetailPane pushes the
   tab with `status: "connected"` immediately; SessionStore
   subscribes for subsequent transitions only.

5. **Forward listeners need explicit cleanup when sessions die on
   their own** (server kill, network drop). `Session.SetOnClose`
   runs inside `closedOnce.Do`. App.startup wires this to
   `forwards.StopAllForSession + pool.Remove + sessionMeta delete`.

6. **opkssh certs have `valid_before = u64::MAX` ("forever").**
   Not a default we could configure away: upstream
   `opkssh/sshcert/sshcert.go` hardcodes
   `ValidBefore: ssh.CertTimeInfinity` in its only cert constructor.
   The `24h` in a server's `/etc/opk/providers` is a *verification*
   rule (the server rejects a stale PKT), never a lifetime stamped
   into the cert - do not read it as an expiry. Surfaced as "no
   expiry" in the UI; fall back to vault-stored `issued_at` for
   age-based refresh. `ssh.CertTimeInfinity` is the sentinel.
   Consequence: `min_remaining_before_refresh_minutes` can never fire
   and is no longer editable (it survives in `OpksshConfig` only as
   insurance against a fork that does stamp an expiry). The single
   live control is `max_cert_age_seconds` - seconds since v0.85.0,
   because the old whole-hours key made a refresh untestable without
   waiting an hour. `max_cert_age_hours` is still read for
   credentials written before the switch, and both keys are written
   on save; a zero in either means "unset", not "expire now".

7. **opkssh is implemented natively - no binary dependency.**
   `internal/ssh/opkssh.go` uses `openpubkey/opkssh` as a Go lib.
   Browser flow via `opkclient.Auth(ctx)`. Key+cert stored
   exclusively in the vault; `~/.ssh/` and `~/.opk/` never touched.
   Provider config in credential's `opkssh_config_yaml` field.

8. **Argon2id is interactive-grade** (m=19MiB, t=2, p=1), not OWASP
   (m=64MiB). 64MiB took 10+s on WSL2; threat model is local file
   with 0600 perms, not offline brute force at scale.

9. **Host key verification is request/response over a single
   event.** Go SSH HostKeyCallback emits `host_key_challenge` and
   blocks on a Go channel waiting for `SshRespondHostKey(...)`. If
   the user closes the modal without responding, the connect
   attempt stalls until they do.

10. **xterm `term.open(host)` and display:none.** `term.open()`
    bakes renderer canvas size from clientWidth/Height at that
    moment. If the host is `display:none` (tab added before view
    switched), canvas locks to 0×0 and no later `fit()` un-stains
    it. Terminal.svelte awaits `waitForHostLayout` (offsetParent +
    non-zero dimensions) before opening.

11. **PTY cum watermark / snapshot-then-subscribe race.** Subscribe
    FIRST, buffer chunks, fetch snapshot, then dedupe: chunks with
    `cum ≤ watermark` dropped, straddling chunks trimmed. Without
    this a chunk landing between snapshot-call and subscribe was
    silently lost. Banner output (pre-Session) gets `cum=0` as
    "always write" sentinel.

12. **Image cache: peek vs ensure.** `imageCache.peek(id)` is pure
    read for `$derived`. `imageCache.ensure(id)` triggers fetch and
    is safe only in `$effect`. Earlier version mutated reactive
    state from a derived getter and tripped
    `state_unsafe_mutation`, which froze the whole tree.

13. **Bindings regenerate on every build.** Adding/renaming `App.*`
    methods or changing struct field types invalidates
    `frontend/bindings/`. Tree shows as dirty until you re-run
    `wails3 generate bindings ./...` and commit. If you build and
    see `-dirty` in the version stamp, that's the cause.

14. **Backup restore can't overwrite live files on Windows.**
    SQLite holds `store.db` open for the lifetime of `sql.Open`, so
    in-process rename returns "access is denied". `backup.Restore`
    stages the new files in `<DataDir>/pending-restore/` and writes
    a `READY` flag; `backup.ApplyPending` runs in `initialise()`
    BEFORE `store.Open` and does the swap. UI tells the user to
    quit and reopen.

15. **OS keyring is no longer a vault layer.** Pre-v0.12.8 the
    vault mirrored every secret into the OS keychain as a "best
    effort" fallback. Because Windows / macOS keep the keychain
    unlocked for the entire user session, that meant Lock() was
    silently bypassed on every Get(). The keyring is fully gone
    from `internal/creds/vault.go`; the one-shot purge of leftover
    entries (and the go-keyring dependency) was removed after v1.3,
    since no public release ever wrote them. Auto-unlock
    sidecar (machine-bound file next to vault.enc) remains the
    only convenience path.

16. **Sidecar v2 wraps differently per platform.** v0.25.0
    introduced a version-2 sidecar format used when
    `platformHasStrongSidecar()` returns true:
    - **Windows**: payload sealed via DPAPI
      (`CryptProtectData`, user scope, no LOCAL_MACHINE flag).
      The OS is the only key holder; a stolen file plus a
      different user account on the same host can't decrypt.
    - **Linux**: SHA256(app_salt | `/etc/machine-id`) with no
      hostname fallback. Sidecar refuses to write v2 when
      `/etc/machine-id` is missing - containers etc fall back
      to v1 with the old weaker derivation.
    - **macOS**: v1 only for now. Keychain Services integration
      via cgo is the proper fix; tracked in TODO.md.
    `ReadSidecar` detects the version field and routes to the
    matching opener so the first WriteSidecar after upgrade
    migrates from v1 to v2 silently.

17. **SQLite write pool capped at 1.** modernc/sqlite is single-
    writer; letting `database/sql` open multiple write
    connections in parallel hits SQLITE_BUSY immediately even
    with WAL. `SetMaxOpenConns(1)` plus `PRAGMA busy_timeout =
    5000` so SQLite's own queue serialises writes. Readers
    still go wide through WAL.

18. **Broadcast is multi-group.** `app.broadcastGroups` is a
    `map[string]map[string]bool` (groupID → memberSet); the
    empty key `""` is the default group kept for back-compat.
    `BroadcastFanOut` walks every group containing the origin
    and unions the targets - a session in two groups
    broadcasts to both. Two events fire on every mutation:
    `broadcast_changed` (legacy default-group flat list) for
    old clients, `broadcast_groups_changed` (full snapshot)
    for the multi-group manager UI. Frontend store also keeps
    a `groupsVersion` counter so `$derived` consumers
    re-evaluate on Set-replace inside a single key (Svelte
    deep tracking misses that).

    Membership is in-memory only - the `broadcast_groups` table
    holds group metadata, not members - so nothing stale survives
    a restart. Within one run it very much can: every session
    close path MUST call `evictFromBroadcastGroups`, or a dead
    session stays a member forever and the badge counts ghosts.
    The dynamic-inventory close hook was missing that call and
    produced "24 of 1 selected"; see the Dynamic inventory
    archive entry. Tests in `app_broadcast_evict_test.go` parse
    app.go and fail any `SetOnClose` that skips the helper.

19. **"Give internet" is a reverse-proxy forward, DNS resolved
    app-side.** `SshGiveInternet` (app.go) starts a
    `ForwardReverseProxy` forward (`internal/ssh/forward.go`): a
    remote listener on the server (`client.Listen`, loopback
    `127.0.0.1:3182` by default) whose accepted conns are serviced by
    an in-process HTTP CONNECT proxy (`internal/ssh/httpproxy.go`),
    NOT dialed to a fixed local port like a plain `-R`. The proxy
    `net.Dial`s the destination from the ssh-tool machine, so name
    resolution happens on OUR side (the point: the server may have no
    resolver). It handles both CONNECT (HTTPS tunnel) and plain-HTTP
    absolute-URI proxying (apt/curl). Header reads are size-capped
    (8KB). Forwards are ad-hoc (never persisted to `store.PortForward`),
    surface only in the TunnelPopover + `ForwardsActive`, and are torn
    down by the existing `StopAllForSession` on disconnect. The
    reverse-proxy leg uses `tunnelBuffered` (not `tunnel`) because the
    client side has a `bufio.Reader` that may already hold bytes read
    past the header block (request body / TLS ClientHello).

20. **MCP bridge = separate stdio subprocess proxying to the live app over a local socket.** The desktop app runs the MCP server itself (`app_mcp_desktop.go`): per accepted socket connection it builds an `mcp.Server` (go-sdk) and runs it over an `mcp.IOTransport` on that conn. `ssh-tool --mcp-bridge` (`bridge_desktop.go`) is a DUMB pipe - `io.Copy` between the LLM's stdio and the socket - so MCP-over-socket IS the protocol; there is no hand-rolled framing. Sessions live in the running desktop process, which is why the subprocess can't hold them and must proxy. Transport is local-only: unix socket (0600) on Linux/macOS, loopback TCP + a 0600 addr file on Windows (no unix sockets without winio) - see `app_mcp_listen_{unix,windows}.go`. The whole feature is `!android && !ios`; mobile gets no-op stubs (`app_mcp_mobile.go`, `bridge_mobile.go`). Off by default (`mcp_bridge_enabled`); toggling the setting starts/stops the listener live via `SettingsSet`. Grants are per-session, in-memory only (`a.mcp.grants`), cleared in the session `SetOnClose` teardown via `clearMcpGrant`. The command-approval gate copies the host-key TOFU pattern exactly (register a channel, emit `mcp_approval_request`, select on channel/ctx/2-min timeout -> default deny). Read-only classification is `internal/ssh/cmdallow.go` `IsReadOnly` (conservative: unknown -> prompt): it checks the words `shellSegments` (`cmdwords.go`) makes of the line, never `strings.Fields`, and asks for any syntax that parser does not know. Scrollback returned to the LLM is framed as UNTRUSTED data - it is not an instruction channel; only a run/type tool call touches the host, and that is allowlisted-or-gated. THREE grant levels (`app_mcp.go`): `read`, `read-run` (exec+type, gated), and `read-run-yolo` (auto-approves writes WITHOUT a prompt - an explicit per-session opt-in, never a default). YOLO still routes catastrophic commands through the approval modal via `cmdallow.go` `IsDangerous` (a deliberately NARROW, catastrophic-only deny-list - recursive rm/chmod/chown on root-ish paths, mkfs/wipefs/ dd-to-device, shutdown/reboot, fork bomb - NOT the broad `mutationTokens` set, or YOLO would prompt on mkdir/touch/git and defeat itself). `canRun(lvl)` is the shared authorisation check; the activity gate is recorded as `"yolo"` for auto-approved writes. The LLM prompt is ONE file, `internal/mcpprompt/prompt.md` (go:embed): the bridge sends it as the MCP instructions and the "Copy system prompt" buttons fetch the same text over IPC (`McpSystemPrompt`). There used to be two texts (a Go const and a frontend const) plus a doc mirror, and they drifted - the copied prompt missed tools the bridge had. Tools: list_sessions, read_terminal, run, type_into_terminal, list_files / read_file / download_file (gotcha 46), plus list_connections (name + folder path only, Sensitive connections omitted) and connect (approval-gated `SshConnect` then auto-share). WSL->Windows: an optional token-guarded loopback-TCP leg (`mcp_bridge_tcp`, `startMcpTCP`, addr+token in `<DataDir>/mcp-bridge.tcp`) - the bridge's `dialMcp` prefers it when present (WSL2 forwards localhost to the host but can't see the pipe). Do NOT add `/mnt/c` exec paths for this - the Windows `.exe` is the bridge, launched from WSL, and it talks to the Windows app over loopback; the app stays WSL-agnostic. A shared session shows a badge on its terminal tab (mcpShared store, fed by `mcp_grants_changed`). Every tool call is recorded via `recordActivity` (in-memory ring cap 500, output cap 16KB; emitted as `mcp_activity`; optionally mirrored to audit.db as action `mcp_run`/etc behind `mcp_audit_enabled`) and shown in `McpActivityPanel` (status bar = all sessions, robot popover = one session). The robot affordances (pane Share button, status-bar segment) hide when the bridge is off - pane gated on `mcpBridge.enabled` (fed by `mcp_bridge_toggled`), status-bar segment on `mcpShared.size`. Blocking prompts (MCP approval, host-key) flash the taskbar (`RequestAttention`, Windows FlashWindowEx, only when unfocused via the `windowFocused` atomic) AND pop an OS toast (`SendPromptNotification`, Wails notifications service; Windows needs a non-empty `ID` or it fails silently). Bulk provisioning (v0.73.0) adds a SEPARATE store-wide "manage" grant (`manageStore`, `McpSetManageStore`/`McpGetManageStore`, not persisted, toggle in the share popover) gating create tools. These do NOT write on call: they STAGE into an in-memory `mcpPlan` (`app_mcp_plan.go`) with `tmp:`-prefixed temp ids so later entries ref earlier ones; `commit_plan` renders a rich preview (`McpPlanPreview`, cred/profile shown by NAME only) via `requestPlanApproval` (reuses the same `approvals` channel map + a new `mcp_plan_approval_request` event + `McpPlanApprovalModal`), then writes the whole plan in ONE `db.WithTx` (`internal/store/tx.go`; the `*Tx` create variants share SQL via `execer`-taking `insertX` helpers - keep those and the non-tx methods in sync). All-or-nothing: any error rolls back, the plan is discarded either way (a half-applied plan must never be re-committed). HARD RULE: the LLM never sets a secret - a connection/bastion only references an EXISTING vault credential by id (`auth_ref`), validated at commit; `list_credentials` returns id/name/kind only.

21. **Cross-window tab moves go through a backend pending-drag slot, not
    native drag.** A WebView drag can't cross OS window boundaries (the
    drag ends when the pointer leaves the source window), so moving a tab
    to another window is a menu action ("Send to <window>"), not a drop.
    The mechanism reuses the detach/redock plumbing: the source stashes the
    tab in `a.pendingTabDrag` (`WindowSendTab`), a name-targeted
    `window_receive_tab` event fires, and only the window whose `selfWindowName`
    matches claims the payload via `WindowAcceptTabDrag` and reconstructs it.
    The main window is named `"main"`; detached ones `detached-<tabID>`.
    Session ownership is transferred in `detachedSessions` so window-close
    teardown disconnects the right sessions (else dangling green sessions).
    Redock ships EVERY tab (`encodePaneLayouts` -> `{tabs:[...]}`,
    `decodePaneLayoutsMulti`), not just `tabs[0]` - the multi-tab-loss bug.
    `decodePaneLayout` still returns the first tab so single-tab callers
    (send-to-window, initial detach `?layout=`) are unaffected.
    Drags themselves do cross windows on Windows (WebView2 carries the
    custom `application/x-ssh-tool-tab` type), so a drag is registered as
    pending by its source (`WindowStartTabDragFrom(source, ...)`: the main
    window for a single tab, a detached one always) and claimed by the
    window it is dropped on (`WindowAcceptTabDragAs(target)`; the main
    window in App.svelte, a detached one by a window-level drop listener in
    TerminalArea). Never by its own source. The receiver's sessions join
    its `detachedSessions` set on `WindowTabDragDone`. The source's
    dragend and the target's drop arrive in no fixed order: the source
    cancels after a delay, and only a cleared cancel (nobody claimed it)
    may open a new window; otherwise the tab leaves on `tab_drag_accepted`. On detach
    replay, non-user xterm `onData` is suppressed while `replaying` so query
    responses in the scrollback don't land in the remote shell as garbage.

22. **KeePass is a read-only live secret backend, routed via a package-var
    hook - not a new credential kind.** `internal/keepass` parses `.kdbx`
    with `gokeepasslib/v3` (pure Go, CGO-free, android-safe; `tobischo/argon2`
    is a pure-Go x/crypto fork). A credential does NOT get a new `Kind`: it
    stays `password` or `key` with `StorageMode=external` and a
    `config_json.keepass_ref {db_id, entry_uuid, field}` (store v18 table
    `keepass_databases` holds the file + vault-account pointers, never
    secrets). `sshlayer.ResolveAuth` calls the package var
    `sshlayer.KeepassResolveHook` (wired in `app_keepass.go`, exactly like
    `BrowserOpenHook` gotcha 35) BEFORE the kind switch; `handled=false` means
    "not a KeePass cred, fall through". Field routing: `password` ->
    `ssh.Password`; an attachment or non-standard String field -> parsed as a
    signer. The decrypted DB lives ONLY in `keepass.Manager` memory and is
    dropped in `VaultLock` via `a.forgetKeepass()` - same lifecycle as the
    vault (opkssh untouched, keeps its own vault-backed refresh). Freshness for
    remote (WebDAV/SFTP) files: fetch-on-unlock + fetch-on-connect when the
    open is older than `staleAfter` (5 min), conditional GET via `If-None-Match`
    for WebDAV, and a stale-on-offline fallback (serve the still-open decrypted
    copy marked `FreshStale` rather than break an in-flight connect) - NEVER a
    background timer poll. Cached blob is the ENCRYPTED `.kdbx` under
    `<DataDir>/keepass-cache/<id>.kdbx` (0600), worthless without the
    vault-held master. The manager (`app.keepass`) is built in `initialise()`
    after db+vault; the parser (`keepass.go`/`browse.go`) has zero app-internal
    imports so it stays unit-testable (see the encode-then-decode fixtures -
    v4 binaries go through `db.AddBinary`, which routes to the InnerHeader; a
    manual `Meta.Binaries.Add` won't be found on decode). The connection
    auth-picker path (`KeepassEnsureCredential`) auto-creates a credential for
    the picked entry (dedup by matching keepass_ref) and files it under an
    auto-created "KeePass" CREDENTIAL folder. Trap: `credential.folder_id`
    references `credential_folders`, a DIFFERENT tree from a connection's
    `folder_id` (which is in `folders`) - passing a connection folder id here
    is a foreign-key violation, so the picker sends `folder_id: null` and the
    backend fills in the KeePass credential folder. The "From KeePass" button
    is gated on `keepass_dbs_changed` (emitted from create/update/delete) so it
    appears live without an app restart. Local paths get a native Browse dialog
    (`KeepassPickFile` -> `OpenFileDialog`, desktop-only).

23. **Vaultwarden / Bitwarden is the HTTP sibling of KeePass (gotcha 22) -
    same read-only live-backend shape, different source + real crypto.**
    `internal/bitwarden` (no app imports, unit-testable) implements the
    Bitwarden EncString scheme natively: AES-256-CBC + HMAC-SHA256, PKCS7,
    HKDF master-key stretch, RSA-OAEP org-key unwrap, PBKDF2 / Argon2id KDFs -
    all stdlib + `golang.org/x/crypto`, ZERO new deps. Decrypt chain: API-key
    (`client_credentials`) login -> `/api/sync` -> derive master key from the
    account's `Kdf` field -> unwrap userKey (stretched-master-key-decrypts
    `profile.Key`) -> for each org, decrypt the RSA private key with userKey
    then RSA-OAEP-unwrap the org key. A cipher with `organizationId` decrypts
    with its org key, else userKey - `Vault.keyFor` is the router. A credential
    does NOT get a new `Kind`: it stays `password`/`key` with
    `StorageMode=external` and `config_json.bitwarden_ref {server_id, cipher_id,
    field}`; `sshlayer.BitwardenResolveHook` (package var, gotcha 22 pattern) is
    called right after the KeePass hook, before the kind switch. Two auth secrets
    per server, DELIBERATELY split: the **master password** is written through
    the Settings form and sealed to a hidden vault account
    (`bitwarden:<id>:master`), write-only / never returned (like the KeePass
    master); the **API key** (client_id + client_secret) is a NORMAL `api_token`
    credential (token_id = client_id, vault secret = client_secret) picked via
    the credential picker with inline create - visible, rotatable, flows through
    backup/sync. Store v19 table `bitwarden_servers` holds only pointers + a
    `network_profile_id`. Cache/freshness copy KeePass exactly: fetch-on-unlock +
    fetch-on-connect-if-stale (5 min), stale-on-offline fallback (serve the
    in-memory decrypt marked `FreshStale`, or the on-disk cache), NO timer poll.
    The cache blob is the sync JSON SEALED with the app vault
    (`Vault.Seal`/`Open` over `UnlockedVault.SealBlob`/`OpenBlob`, 0600 under
    `<DataDir>/bitwarden-cache`) - large blobs must NOT bloat the JSON account
    store. Decrypted vaults live only in `bitwarden.Manager` memory, dropped in
    `VaultLock` via `forgetBitwarden()` (zeroes key material). The manager is
    testable because `Syncer`/`Sealer`/`SecretReader`/`CredentialLookup` are all
    injected - the production `Syncer` (`bitwardenSyncer`, app.go) routes the
    HTTP through the server's WireGuard profile via `wgDialerFor` installed as
    the transport's `DialContext`; Netbird/Tailscale are sidecar-SOCKS only and
    fall back to a direct dial, so the settings dropdown offers WireGuard
    profiles only. `EventsEmit("bitwarden_servers_changed")` gates the
    "From Bitwarden" connection-pane button live. Same credential_folders-vs-
    folders FK trap as KeePass: the picker sends `folder_id: null` and the
    backend files auto-created creds under a "Bitwarden" CREDENTIAL folder.
    Bitwarden native SSH-key items resolve via the `privatekey` field ->
    `externalAuthMaterial` (shared with KeePass) parses the PEM to a signer.
    Out of scope v1: write-back, TOTP auto-fill, non-API-key login
    (email+password/2FA), self-signed certs (needs a cert the OS trust store
    accepts).

24. **Interactive auth prompts (username + keyboard-interactive/password) reuse the host-key TOFU plumbing and are wired via package-var hooks.** `internal/ssh` exposes `UsernamePromptHook` and `InteractiveAuthHook` (package vars, gotcha 22 pattern); `app_auth_prompt.go` `initAuthPrompts` points them at IPC-backed impls that register a channel, emit an event (`username_prompt` / `auth_prompt`), and block on it with a 2-min cancel-default timeout - a direct clone of the host-key challenge (gotcha 9). `SshRespondAuthPrompt(promptID, answers, cancel)` delivers the reply. TWO distinct concerns, one modal (`AuthPromptModal`, FIFO `authPromptStore`): (a) a hop with no configured username is prompted at `session.go` where it used to hard-fail with "no username" - username is SSH-handshake state so it MUST be collected before dial, not mid-flight; (b) `targetAuthMethods` appends `ssh.KeyboardInteractive` + `ssh.PasswordCallback` LAST on the target hop (and, since the per-hop prompts of gotcha 215, on jump hosts of a connect), so key/stored-password/opkssh are tried first and the prompt fires only when they fail or the server demands it (PAM `publickey,password,keyboard-interactive`). Always on, no setting. TRAP that cost a round of testing: two fail-fast guards in app.go (`sshConnectInternal` and the dynamic-inventory connect) refused a connect when `AuthRef == nil && PasswordOverride == nil` - they predate this feature and short-circuit it, so a fully credential-less connection never reached the prompt (a connection WITH a cred but no username already worked, since that path cleared the guard). Both guards were removed; the SSH layer now offers the interactive method regardless and still errors cleanly if the server has no method the prompt can satisfy.

25. **Infisical is the THIRD external secret backend - the per-request,
    zero-crypto sibling of Bitwarden (gotcha 23).** `internal/infisical` (no app
    imports, unit-testable) reads SSH secrets straight out of an Infisical server
    at connect time. Unlike KeePass/Bitwarden there is NO client-side crypto and
    NO master password: Infisical decrypts server-side and returns plaintext over
    TLS, so a resolve is a single HTTP read and the only secret is the machine-
    identity API key (Universal Auth client_id/client_secret, a normal `api_token`
    credential - identical to the Bitwarden API key). The chain (proven against a
    live server via a spike, since removed): `POST /api/v1/auth/universal-auth/
    login` {clientId, clientSecret} -> access token (30-day TTL) cached in memory;
    `GET /api/v1/workspace` -> projects + environments (the browse tree source -
    NOT `/api/v1/projects`, which 404s); `GET /api/v3/secrets/raw/<key>?
    workspaceId=..&environment=..&secretPath=..` -> {secret:{secretValue}}
    plaintext. A credential does NOT get a new `Kind`: it stays `password`/`key`
    with `StorageMode=external` and `config_json.infisical_ref {server_id,
    project_id, environment, secret_path, key}` - FIVE fields (vs Bitwarden's
    three) because a secret is addressed by project + environment + folder path +
    key, not one cipher UUID. A ref like `cloudflare/password` is folder path
    `/cloudflare` + key `password` (`splitSecretRef`). `sshlayer.
    InfisicalResolveHook` (package var, gotcha 22) is called right after the
    Bitwarden hook, before the kind switch; handled=false = "not an Infisical
    cred, fall through". Store v20 table `infisical_servers` holds only pointers
    (no master_ref, no last_hash - per-request, not synced). Freshness is NOT the
    Bitwarden full-vault-sync model: every resolve fetches the one secret fresh;
    on a failed fetch the LAST-KNOWN VALUE PER REF, sealed with the app vault
    under `<DataDir>/infisical-cache/<serverID>-<hash8(ref)>.sealed` (0600), is
    served marked `FreshStale` so an in-flight connect survives a brief outage.
    The in-memory access token is dropped in `VaultLock` via `forgetInfisical()`;
    a 401 triggers a transparent re-login + retry. Same WireGuard-only routing as
    Bitwarden (`infisicalClientFor` -> `wgDialerFor`; Netbird/Tailscale are
    sidecar-SOCKS only and fall back to a direct dial, so the settings dropdown
    offers WireGuard profiles only). Same credential_folders-vs-folders FK trap:
    the picker sends `folder_id: null` and the backend files auto-created creds
    under an "Infisical" CREDENTIAL folder. `EventsEmit("infisical_servers_
    changed")` gates the "From Infisical" connection-pane button live. The
    "Sync" affordance the Bitwarden settings has is replaced by "Test login"
    (there is nothing to sync - reads are per-request); it just verifies the API
    key logs in. Also wired into `ConnectionRevealPassword` (the v0.62.2
    copy-password regression class) alongside the keepass_ref / bitwarden_ref
    branches. Out of scope v1: write-back, non-Universal-Auth login, dynamic
    secret leasing, self-signed cert trust.

### Android / mobile gotchas

The app runs on Android (v0.36.0+). Built locally via the NDK
(`task android:package`), not in CI. Desktop stays byte-equivalent -
everything mobile is behind a build tag or an `isMobile` check.

26. **Build tags: `!android && !ios` is desktop; `android || ios` is
    mobile.** Negative desktop tag chosen so the plain dev loop (`go
    run .`, no `-tags`) still builds the desktop path. Desktop stays
    `CGO_ENABLED=0`; android needs `CGO_ENABLED=1` + NDK
    `-buildmode=c-shared` (JNI / libwails.so). The true android compile
    gate is `task android:package` (or the `compile:go:shared` c-shared
    build), NOT a `GOOS=android go build` tag check - the latter fails
    inside Wails' own `mobile_features_android.go` (needs the NDK).
    Desktop-only `App` methods stay in the shared `app.go` (guarded by
    `runtime.GOOS` / mobile stubs in `app_mobile_stubs.go`); they were
    not relocated into a desktop-tagged file.

27. **Android has no Go WebviewWindow.** The native Activity IS the
    window. `configurePlatform` (`main_android.go`) creates NO window -
    `app.Window.NewWithOptions` broke asset serving ("wails.localhost
    connection refused"; the Go window hijacks the Activity's asset
    path). Consequence: the default event transport, which dispatches by
    iterating `app.windows`, reaches nobody.

28. **Android Go->JS events go through a frontend long-poll.** Because of
    #20, `EventsEmit` (`wails3_runtime.go`) also enqueues on a poll queue
    (`mobile_events_android.go`); the frontend pump
    (`src/lib/mobileEvents.ts`) calls `App.MobilePollEvents` (25s long-
    poll) and re-dispatches via `window._wails.dispatchWailsEvent`.
    Subscription sites are unchanged. Native Wails events (e.g.
    `native:biometric`) are bridged by a Go listener
    (`registerMobileBiometricBridge`) re-enqueuing onto the same queue.

29. **Android IPC transport comes from the runtime.** The default
    `fetch` POST transport hangs in the Android WebView (it cannot hand
    POST bodies to `shouldInterceptRequest`). `@wailsio/runtime` 3.0.0
    installs its own transport when `window.wails.invokeAsync` exists:
    `window.wails.invokeAsync` -> Java `handleRuntimeCall` ->
    `nativeHandleRuntimeCall` and back via `window._wailsAndroidCallback`.
    Until 1.0.x the app shipped the same transport by hand
    (`androidTransport.ts`, from the alpha.79 days); a runtime downgrade
    below 3.0.0 would bring the "Checking vault..." hang back.
    Android-only methods absent from the committed (desktop) bindings are
    called with `Call.ByName("main.App.MethodName")`.

30. **Java env does not reach Go on android.** Go snapshots `environ` at
    `.so` load (a static initializer, before `onCreate`), so
    `Os.setenv("HOME", ...)` in the Activity is invisible to Go.
    `ensureMobileTempDir()` (`mobile_env_android.go`) sets HOME + TMPDIR
    from Go, deriving the path deterministically from the app id
    (`androidAppFilesDir`). Without TMPDIR, `os.TempDir` falls back to
    `/data/local/tmp` (not writable) and sync/backup fail.

31. **xterm WebGL atlas corruption ("hijeroglifi").** WebGL is off by
    default EVERYWHERE since v0.47.0 (`terminalPrefs.disableWebgl`
    defaults true; opt back in via Settings). The glyph atlas corrupts
    into garbled glyphs on some GPUs - on font-size, broadcast and
    theme changes, and sometimes spontaneously with no user action
    (seen on desktop and android). Known triggers still clear the
    atlas (`clearWebglAtlas()`) for opted-in users, but the
    spontaneous case is why canvas is the default.

32. **JNI export names pin the Java package - rename the app id, NOT the
    namespace.** The Wails runtime (`.so`) hardcodes 18 JNI exports as
    `Java_com_wails_app_WailsBridge_*` (`GetMethodID` by mangled name).
    JNI mangling uses the fully-qualified Java class name = the gradle
    `namespace` (the `.java` `package` decl), not the `applicationId`.
    So `namespace` MUST stay `com.wails.app` or the native methods don't
    link (UnsatisfiedLinkError at boot). To get off the scaffold default
    we renamed only `applicationId` (-> `app.sshtool`), which is the
    installed identity + the `/data/data/<applicationId>/` path. A new
    `applicationId` installs as a SEPARATE app (different icon, no
    in-place upgrade, empty profile) - migrate via sync pull. DataDir +
    `androidAppFilesDir` follow the applicationId.

33. **`task android:package` regenerates bindings under the android tag -
    never commit them.** The build runs `wails3 generate bindings`, which
    under `-tags android` DROPS every desktop-only IPC method (VNC,
    clipboard, local shell, ...) from `frontend/bindings/`. Those
    bindings are committed and used by the DESKTOP frontend; committing
    the android-stripped set breaks the desktop build. Always
    `git checkout -- frontend/bindings/` after an android build. The
    android frontend calls android-only methods via `Call.ByName`, so it
    doesn't need them in the committed bindings.

    Knock-on: this regen also taints the version stamp. Both the Go
    ldflags and the gradle `versionName`/`versionCode` come from `git
    describe --tags --dirty`, computed mid-build - AFTER the bindings
    regen has dirtied the tree, so a full `task android:package` stamps
    `vX.Y.Z-dirty` even on a tagged commit. For a clean release APK, run
    the full build once, then `git checkout -- frontend/bindings/` and
    re-run just the gradle assemble (`./gradlew assembleDebug -PversionName=
    ... -PversionCode=...`) with a clean tree. The Go `.so` stamp is
    usually already clean (it's relinked before the regen); the gradle
    versionName is the one that needs the clean-tree re-assemble.

    The versionCode is `major*1000000 + minor*1000 + patch`, computed in
    two places (build/android/Taskfile.yml and the release workflow's
    re-assemble) that must agree. The workflow used `major*100000`, so
    once the minor passed 100, 0.119.0 (119000) outranked 1.0.1 (100001):
    Android refused 1.0.0 and 1.0.1 over an installed 0.x as a downgrade
    (`INSTALL_FAILED_VERSION_DOWNGRADE`), while desktop updated fine.

34. **Android sync pull, sidecar, and relaunch.** There is no machine-
    bound sidecar on android (`machine_android.go` stubs it). `SyncPullLive`
    therefore reads the vault passphrase from the Keystore secure store
    via `App.localAutoUnlockPass()` (split per platform: desktop reads the
    sidecar) to merge a pulled vault in place; without it a pull always
    fell back to "restart to apply". And `AppRelaunch` (a desktop process
    re-exec) is a no-op on android - `relaunchApp()` is platform-split:
    android emits `profile_reloaded` and returns a "close and reopen the
    app" message (the pending-restore swap only runs in `initialise()` on
    a cold start; we don't tear down the live store).

35. **opkssh browser on android needs an Intent.** openpubkey's
    `util.OpenUrl` shells out to `xdg-open`/`open`/`start`, none of which
    exist on android, so the OIDC login silently never opened a browser.
    `internal/ssh.BrowserOpenHook` (a package var the host wires) is set
    on the provider via `SetOpenBrowserOverride` - reached through a
    narrow type assertion since it lives on the concrete `*StandardOp`,
    not the `OpenIdProvider` interface, and the assertion needs the exact
    named `providers.BrowserOpenOverrideFunc`, not its underlying func
    type. `main_android.go` points the hook at `application.AndroidOpenURL`
    -> `WailsBridge.openURL` -> `Intent.ACTION_VIEW`. The loopback
    callback server still runs in-process so the redirect lands back in Go.

36. **Per-platform Taskfiles must keep ldflags parity.** The android
    Taskfile originally omitted the `-X main.appVersion` / `-X
    main.appCommit` ldflags the desktop Taskfiles inject from `git
    describe`, so Settings -> About showed "dev". When touching version /
    build-stamp logic, update ALL of `build/{linux,windows,darwin,android,
    ios}/Taskfile.yml`, not just the desktop ones.

37. **NetBird lives in a SEPARATE module (`netbird/` in the
    ssh-tool-plugins repository since v0.111.0), built as a
    sidecar plugin - never import it into the main module.** netbirdio/
    netbird needs 8 go.mod `replace` directives (its own wireguard-go fork
    among them), which would silently swap the upstream `wireguard-go`
    that `internal/wg` runs on. The helper is a standalone binary
    (`ssh-tool-netbird[.exe]`) the app spawns; the main module has ZERO
    netbird imports. Pinned to netbird v0.73.2 with the exact replace set
    from that version - do not bump one without the other.

38. **NetBird helper: `WireguardPort=0` (random) is mandatory; Windows
    needs a CGO build.** Two traps cost a full debugging session:
    - The embedded netstack peer still binds a real UDP socket for the WG
      transport; the default is 51820. On a machine also running the real
      NetBird client (or Birdview, or a second helper), 51820 is taken -
      the bind fails, the half-built device is torn down, and the netstack
      tun panics on a double-close. The log says `wt0` and "creating
      tunnel interface", which looks like it's trying a real adapter, but
      netstack IS on (`IsEnabled()=true`); the real cause is the port
      clash. `embed.Options.WireguardPort = &zero` fixes it.
    - The helper's Windows binary must be built with `CGO_ENABLED=1` via
      the `wails-cross` docker image (zig + mingw, `CC=zcc-windows-amd64`).
      A plain `CGO_ENABLED=0` cross-compile misbehaves. Linux/macOS build
      native. (Same toolchain remote-tool uses for its in-process embed.)

39. **NetBird is desktop-only; WireGuard is everywhere.** `internal/wg`
    is pure-Go netstack and compiles for android, so WG profiles work on
    mobile. NetBird needs the sidecar helper PROCESS, which android can't
    spawn - `PluginsStatus` reports `supported=false` off desktop and the
    UI hides / disables the NetBird path there. Tailscale (gotcha 40) is
    the same: desktop-only sidecar, as are OpenConnect, OpenVPN and Check
    Point. Profiles still sync to mobile, so `ensureTunnel` refuses a
    plugin kind there (`pluginKindUnsupported`) and `wgDialerFor` turns
    auto into a plain direct dial; the frontend asks `profileRunsHere`.

40. **Plugins ship on their OWN releases, decoupled from the app version -
    and speak a versioned protocol.** Since v0.111.0 they live in the
    ssh-tool-plugins repository, one tag namespace per plugin
    (`netbird-vN[.P]`, `tailscale-vN[.P]`, `openconnect-vN[.P]`,
    `openvpn-vN[.P]`, `checkpoint-vN[.P]`); the
    `helper-vN` text below is the pre-move layout, kept in the app repo's
    releases for older app versions. `netbird/` (CGO, wireguard-go fork,
    needs Zig for the Windows cross-build), `tailscale/` (tsnet, pure Go)
    and `openconnect/` (GPL engine, pure Go) are separate go modules -
    never import any into the main app.
    Key points:
    - The helper `ready` event carries `"protocol":N`. The app declares a
      supported range in `internal/tunnelhelper` (minProtocol/maxProtocol,
      currently 1..1) and rejects a mismatch with an actionable error. A
      helper with no protocol field = 0 = the pre-split app-era build =
      "update the helper". See `checkProtocol`.
    - Helpers are built + published by `.github/workflows/helper-release.yml`
      on a `helper-v<N>` tag (major == protocol major), NOT by the app
      release. `release.yml` no longer builds helpers. The app downloads
      the newest `helper-v<=maxProtocol>` release at runtime
      (`updater.FetchGitHubPluginRelease`, `PluginDownload`), and
      "update available" compares the installed helper against that
      release, not the app version.
    - One `tunnelhelper.Manager` (`app.nbman`) drives BOTH kinds - it's
      keyed by profile id and just spawns whatever exe `pluginPath(name)`
      resolves. `ensureTailscaleTunnel` mirrors `ensureNetbirdTunnel`;
      `resolveHelperSecret` is the shared vault/credential lookup.
    - Design + migration notes: `docs/helper-release-plan.md`.

41. **Shared bastion pool: a pooled session must NOT close its jump
    prefix.** `Connect` normally puts every hop's client in
    `Session.stack`, and both teardown paths (`Disconnect` + the Wait
    goroutine) call `cleanup(stack)`, closing all of them. When the
    `JumpPrefixHook` (app `jumpPool`) hands back a SHARED bastion client,
    `Connect` skips building hops `0..n-2` and dials only the target
    through the shared client - so `stack` holds ONLY the target. Closing
    the shared prefix is the POOL's job (refcounted, via the `release`
    the session stores in `releasePrefix` and calls once through
    `releaseSharedPrefix`). If you ever put shared clients back into
    `stack`, `cleanup` will drop every sibling session behind that
    bastion. The share key is `ssh.JumpPrefixKey` - the resolved jump
    PREFIX (hosts+user+authRef of every hop except the target) plus the
    network-profile id, NOT the folder: two connections share iff they
    resolve to the same prefix. Teardown order on quit: sessions first,
    then `jumpPool.stopAll()`, then WG (a prefix may ride a WG tunnel).
    A connect that fails AFTER acquiring the prefix must release it - a
    `defer` in `Connect` (armed until `connectDone`) covers that, else the
    pool refcount leaks and the bastion never idle-stops. See
    `app_jumppool.go` + `docs/shared-bastion-design.md`.
    - Batch exec (`buildChainQuiet`) uses the SAME pool via `JumpPrefixHook`,
      dialing the target through the shared prefix with
      `dialChainFrom(initialPrev=shared, ...)`; its teardown composes
      `cleanup()` (closes only the target it opened) then `release()` (drops
      the pool ref). `dialChainFrom` with `initialPrev != nil` skips the
      TCP/network-profile first-hop dial and rides `prev.Dial` for the first
      hop, and its cleanup never closes `initialPrev`. VNC-through-jump
      (`BuildJumpChain`) is still deliberately NOT pooled - single console.

42. **Userspace WireGuard leaks its UDP handshake into another VPN's TUN
    unless source-bound.** `conn.NewDefaultBind()` listens on `0.0.0.0`, so
    the OS routes the outbound handshake by the default route. A second VPN
    that installs `0.0.0.0/0` with a lower metric (e.g. UniFi Identity "TUN
    Mode" split tunnel - which is really a full takeover) swallows the
    handshake and the tunnel never connects, even though the WG endpoint is a
    public IP outside the other VPN's subnets. Fix is opt-in
    (`wg_bind_physical` setting, `wgman.SetBindPhysical`): a custom
    `conn.Bind` (`internal/wg/bind.go`, `sourceBind`) binds the UDP socket to
    the physical NIC's address (`pickPhysicalSource` - first up, non-loopback,
    non-virtual, non-VPN RFC1918 IPv4; the exclude list covers vEthernet/WSL/
    Hyper-V/docker AND wg/openvpn/tap/tun/utun/fortinet/checkpoint/"split vpn"/
    tailscale/zerotier). BatchSize()==1, plain `ReadFromUDPAddrPort`/
    `WriteToUDPAddrPort` (no GSO/OOB - that's the Windows path of the stock
    bind anyway). CRUCIAL COMPANION: the auto-mode "reachable directly?" probe
    (`wgDialerFor`) must ALSO source-bind (`physicalDialLocalAddr` sets
    `net.Dialer.LocalAddr`), else a host reachable only THROUGH the other VPN
    probes as "direct" and the tunnel is skipped - the probe is meaningless
    unless it dials over the real NIC. `StdNetEndpoint.AddrPort` is an embedded
    FIELD, not a method (`se.AddrPort`, not `se.AddrPort()`). Toggle restarts
    running tunnels (bind is fixed at device creation). NetBird/Tailscale are
    NOT affected - they run their own kernel TUN via the sidecar helper and
    dial through a loopback SOCKS5, not our UDP bind.

43. **Chromium keeps a singleton per `--user-data-dir`, so a shared
    persistent profile silently eats `--proxy-server`.** Launch it a second
    time with a dir that is already in use and it just hands the URL to the
    running instance and exits - every other switch is DROPPED. With one
    shared `browser-profiles/chromium` that meant connection B's tabs went
    through connection A's SOCKS port, and after a forward restart through a
    dead port. Fix: profile dir per forward
    (`LaunchOptions.ProfileKey` -> `browser-profiles/chromium-<forward-id>`,
    a SIBLING of the old shared dir, never nested inside it - that dir is a
    live profile on existing installs). COMPANION fix: dynamic forwards are
    sticky-ported (`ForwardPool.stickyDyn`), rebinding the port they last
    held, because a browser already launched cannot be re-pointed at a new
    proxy port without a full restart. macOS makes this bite far harder than
    Windows: closing the last window there leaves the process (and the
    singleton lock) alive, so the *next* launch is never "the first" one.
    Firefox is immune - we pass `-no-remote` (`browser.go`).

44. **A macOS `.app` is a directory - `exec` on it fails.** Every file
    picker hands out `/Applications/Brave Browser.app`, so a pinned browser
    fell through to auto-detect with only a log line to show for it.
    `resolveAppBundle` (`browser.go`) walks to `Contents/MacOS/`: bundle name,
    then lowercased bundle name (Firefox), then `CFBundleExecutable` from an
    XML `Info.plist`, then a lone executable in the dir - and gives up rather
    than guess when several are present. Note `preferred_browser_path` is ONE
    global setting, so a mac path also shows up on the Windows build.

45. **SOCKS5: never reply "granted" before the dial succeeds.**
    `handleSocks5` returns the destination and leaves the reply to the caller
    (`acceptDynamic`), which dials over SSH first and then answers with the
    real code (`socks5ReplyForDialErr`: refused / host-unreach / net-unreach).
    Replying up front and closing on failure makes every error reach the
    client as a bare connection reset - curl says "Recv failure", Chrome says
    `ERR_EMPTY_RESPONSE` - which reads like "the proxy is broken" when the
    truth is "nothing listens on that port over there".

46. **MCP file tools: the gate has to match the shell gate, and the LLM
    never picks the local path.** `list_files` / `read_file` /
    `download_file` (`app_mcp_files.go`) all require read-run, the same
    bar `run` sets. Do NOT "harden" the first two with an approval
    prompt: `run` with `ls` / `cat` is auto-allowlisted under read-run
    (`cmdallow.go`), so a prompt on the SFTP spelling of the same read
    only teaches the LLM to go back to the shell - friction, zero
    safety. `download_file` is the exception and prompts (YOLO
    excepted) because it is the only tool in the whole surface that
    writes to LOCAL disk. That write is why the destination is built by
    `mcpDownloadDest`, never by the caller: always
    `<DataDir>/mcp-downloads/<session>/<sanitised base>`, with
    `mcpSanitizeSegment` reducing both segments to `[A-Za-z0-9._-]` and
    stripping leading dots (so no `..`, no dotfiles hiding the result).
    Collisions get `-2`, `-3` rather than overwriting - the use case is
    forensics, and silently clobbering the first copy of a log destroys
    evidence. Cancel is the tool call's `ctx.Done()`, and a failed or
    cancelled transfer removes its partial file. Tests for the sandbox
    properties live in `app_mcp_files_test.go`; keep them if you touch
    the path builder, they are the local arbitrary-write guard.

47. **Windows taskbar progress: bind ITaskbarList3 yourself, throttle,
    and pin the HWND.** Wails' `pkg/w32/taskbar.go` DECLARES
    `SetProgressValue` / `SetProgressState` in the vtable but keeps
    `lpVtbl` unexported and wraps only `SetOverlayIcon` - the progress
    methods are unreachable from outside the package, so
    `taskbar_windows.go` binds the interface itself (ole32 +
    `syscall.SyscallN`, no new dependency). Three traps:
    (a) COM is apartment-bound, so creation AND every call go through
    `application.InvokeAsync` - the same main thread every time, and
    async because the caller is an SFTP goroutine that must not block on
    the UI thread; (b) the progress callback fires per ~256 KB, so
    `app_taskbar.go` rate-limits to 100 ms and to actual percentage
    changes, with a `force` path so the final update can't be swallowed
    and leave the bar stuck at 97%; (c) take the HWND from
    `a.mainWindow`, NOT `Window.Current()` (what the Wails dock service
    uses) - "current" follows focus, so with several windows open the
    bar hops between them. One bar, many transfers: the tracker sums
    them and only clears on the last one. A transfer whose total is
    still unknown (a dir transfer walking the tree) forces
    INDETERMINATE rather than a percentage off a partial denominator,
    which would run backwards.

48. **Writing Claude Desktop's config: merge, back up, refuse on
    garbage.** `ClaudeDesktopRegister` (`app_claude_desktop.go`) edits
    ANOTHER application's file, so it unmarshals into
    `map[string]json.RawMessage`, sets only the `ssh-tool` key inside
    `mcpServers`, and re-marshals - every other server and every
    unrelated top-level key survives. It writes a `.bak` first and uses
    `writeFileAtomic` (temp file in the same dir + rename) so an
    interrupted write can't hand Claude Desktop a truncated config. If
    the existing file does not parse it REFUSES rather than
    overwriting: a file we can't read is a file we can't merge into.
    Two consequences to remember: re-marshalling through a map sorts
    top-level keys alphabetically (harmless, but it is why the backup
    exists), and Claude Desktop reads the file only at startup, so the
    UI has to tell the user to restart it. `Stale` in
    `ClaudeDesktopStatus` means the entry is there but its `command`
    is a different binary - the portable-build-moved case.

49. **Wails beta.8 changed how events reach the WebView, in two ways
    that both land on `pty_output`.** First, every window now has a
    JS-eval queue with a single drainer, so delivery order finally
    matches emit order - and an emitting goroutine BLOCKS once 64
    events are queued (`eventQueueCapacity` in
    `pkg/application/webview_window.go`). The blocked goroutine is our
    PTY pump, so a slow WebView can now push back into SSH reads
    instead of growing an unbounded queue. That is the correct
    behaviour, but it is new: a hang under heavy output is a
    backpressure symptom, not a deadlock.
    Second, any event whose JSON exceeds `maxInlineEventPayload`
    (8192 bytes) is no longer spliced into the eval - it is parked
    host-side and the page fetches it from
    `/wails/eventpayload/<id>`. `pumpOutput` reads 8 KiB
    (`internal/ssh/session.go`), which base64-encodes to ~10.9 KB, so
    EVERY full chunk of bulk output takes that HTTP round trip. It
    stays ordered (the fetch is chained on `window._wails.__eq`), but
    per-event cost, not size, is what limits throughput - see gotcha
    64 before touching read or event sizes.
    Do NOT delete the `cum`/`pending` reorder buffer in
    `Terminal.svelte` on the strength of the ordering fix: the frame
    coalescing it does is valuable on its own, and it silently covers
    any hole left in upstream ordering.

50. **A session's `connectionId` is not always a connection id - never
    feed it back into `SshConnect`.** Dynamic-inventory sessions carry
    the synthetic `dyn:<entryID>` (there is no `connections` row - see
    the archive entry "Dynamic entries don't persist as connections"),
    so `GetConnection` misses and the connect fails. Anything that
    reopens a session from an existing one goes through `SshReopen` /
    `api.sshReopen`, which splits on the `dyn:` prefix and routes to
    `sshConnectDynamicInternal` with the folder read back off the entry
    row. This bit twice with no error on screen: the pane Reconnect
    button bailed even earlier, on a `tree.connectionById` lookup that
    can never hit for a dynamic id, and pane splitting swallowed the
    failure in a `console.error`. Two habits follow - take a pane's
    name/hostname off the session tab rather than re-deriving it from
    the tree, and surface connect failures in a toast, because a
    silently dead button reads as "feature is broken", not "call
    failed". Auto-reconnect had the same hole from the other side: the
    dynamic connect path never wired `spawnReconnect` into its
    `SetOnClose` at all, so `auto_reconnect` inherited from the folder
    was ignored on dynamic hosts.

51. **A split-tunnel VPN that owns the default route makes the liveness
    probe report false green - and that is NOT our bug.** Under UniFi
    Identity "TUN Mode" the client gets `utun4` = `172.16.0.1` with a
    `0.0.0.0/0` route at a lower metric than the physical NIC, and the
    gateway `172.16.0.2` answers SYN-ACK for addresses it does not
    actually route. Reproduce with the tunnel up, on an IP that hosts
    nothing:

        nc -vz -w4 10.0.0.99 22   # tunnel up   -> succeeded (!)
        nc -vz -w4 10.0.0.99 22   # tunnel down -> timed out

    `probeResolved` does a plain TCP connect and reports what it got, so
    the green dot is truthful at the TCP layer; the tunnel is what lies.
    Do not go hunting in `app_probe.go` for this. Same cause explains
    `nslookup` against `172.16.0.2` timing out: connections are accepted,
    nothing behind them resolves.

    It hits ONLY connections with no network profile and no jump host,
    because that is the one path that deliberately does not source-bind
    (`app_probe.go`, the `else` branch of `probeResolved`): binding the
    probe to the primary adapter would time out every host on a different
    subnet than that adapter - a false RED on hosts you can plainly
    reach, which is the worse failure. The other two call sites already
    bind and are immune - the tunnel handshake itself
    (`wg/manager.go`, `bindPhysical` -> `sourceBind`) and the auto-mode
    direct probe (`app_network.go`, `physicalDialLocalAddr`). Both were
    added for this same UniFi behaviour; see gotcha in `wg/bind.go`'s
    header comment. WireGuard-profile connections are also immune from
    the other direction: a sleeping tunnel yields `unknown`, not a false
    red, and a live one dials through netstack where OS routing never
    gets a say.

    Deliberately NOT fixed. Binding the profile-less probe only when the
    target shares the physical NIC's subnet does not help the real case
    (the affected hosts sit on private subnets the physical NIC is not
    on, so they stay green), and binding unconditionally when a
    hijacking route is detected trades
    false green for false red on hosts reachable ONLY through an external
    corporate VPN - a legitimate setup. Detecting "is the default route
    hijacked" is also a heuristic layered on the virtual-adapter name
    list in `pickPhysicalSource`, which is already the fragile part.
    Liveness is a convenience, not a security control, and a real connect
    still fails loudly. Revisit only if this shows up on VPN clients
    other than UniFi Identity - at that point it stops being an edge
    case and the generalisation earns its keep.

52. **An applied migration is frozen - amend it and the edit vanishes.**

    The runner skips everything at or below the recorded version:

    ```go
    if m.version <= current { continue }
    ```

    So editing the SQL of a migration that has already run is a no-op on
    every database that has seen it, including your own local dirty
    build. The edit reviews fine, passes on a fresh DB, and silently
    never reaches an existing one. You end up with two populations of
    databases carrying different schemas under the same version number.

    This is not hypothetical here. Migration 22 added icon columns to
    connections + folders, then had the credential_refs +
    credential_folders statements appended afterwards. Databases already
    recorded at version 22 never got them and failed reads with "no such
    column: icon_name". Migration 23 exists purely to re-add all four -
    which is why 22 and 23 hold byte-identical SQL.

    `internal/store/migrations_frozen_test.go` now pins every migration
    up to `frozenThrough` by SHA-256, read out of migrations.go with
    go/ast. Change applied SQL and the test names the version and tells
    you to add a new migration instead. Adding one: raise
    `frozenThrough`, then `go test ./internal/store/ -run
    TestPrintMigrationHashes -v` prints the pin table to paste.

    Two companions: every migration at or below `frozenThrough` must be
    pinned (so the guard cannot silently stop covering the newest ones),
    and versions must be 1..N with no gaps or repeats (the runner
    compares against one integer watermark, so a gap changes which
    migrations run where).

    The escape hatch stays what it always was: a repair migration that
    re-adds the columns. The runner executes statement-by-statement and
    tolerates duplicate-column per statement, so re-adding what already
    exists is a no-op.


53. **Releasing a background tab's scrollback: six ways to get it wrong.**

    Hidden tabs holding their xterm buffer was the app's single biggest memory
    cost: 20 SSH sessions with a filled 5000-line buffer measured 1105 MB, of
    which ~480 MB was JS heap and 19 of the 20 terminals were not even visible.
    Dropping the buffer when a tab goes to the background (and replaying from
    the backend ring on return) took it to 596 MB. Every one of these bit
    during implementation:

    1. **`active` is not visibility.** It means "belongs to the active tab".
       Hiding an entire split leaves `paneTabs.activeTabId` pointing at it, so
       every pane inside still reports `active=true` - a hidden 4x5 grid
       released nothing at all. Use an IntersectionObserver on the host element.
    2. **The renderer must NOT follow that observer.** The observer is async, so
       one tab switch fires two callbacks a frame apart; driving
       suspend/resumeRenderer off it tears the addon down and rebuilds it twice
       per click, which is a visible double blink. Renderer follows `active`,
       scrollback follows visibility. The suspend itself waits 15s in the
       background (`RENDERER_SUSPEND_DELAY_S`): a resumed renderer starts from
       blank canvases, and suspending at once blinked on every tab switch.
       A kept renderer still has to repaint on activation (atlas cleared
       first): WebKitGTK shows a canvas that sat under visibility:hidden
       blank for one frame, and WebGL comes back with garbled glyphs from
       the old atlas. A lone pane hid this because its fit re-renders it; the
       panes of a split keep their size and blinked on every switch.
    3. **Unwire before rewiring.** Setting `wiredSid = null` alone leaves the
       old `pty_output` listeners live while the effect adds new ones: every
       chunk written twice, and a pane that later swaps session keeps the stale
       subscription writing ANOTHER HOST'S output into it.
    4. **`term.clear()` does not clear the screen** - it only drops the
       scrollback above the viewport, so a replayed snapshot lands on top of
       what is already there. Use `term.reset()`.
    5. **Start "is it visible" as null, not false.** At mount the effect runs
       before the observer reports; with `false` it dropped the buffer while the
       mount was still fetching its snapshot, and the observer's first callback
       restored - rewiring a second fetch on top of the one in flight. Every
       newly opened tab printed everything twice.

    The grace period (`terminal_bg_scrollback_delay`, default 15s) exists so
    flipping between two tabs does not pay a drop + replay each way. Its three
    ranges are distinct and all meaningful: -1 disables the release entirely
    (pre-v0.85 behaviour), 0 releases the moment a tab is hidden, N waits N
    seconds. Do not collapse -1 and 0 into "falsy".

    Deliberately not a disk cache: scrollback holds typed passwords, sudo
    prompts and tokens echoed by env. Writing it out in the clear would undo
    the encrypted vault, and encrypting it means a cache that dies whenever the
    vault is locked, plus wiping on exit and handling crash leftovers. The
    backend ring is already in RAM and already trusted.

    6. **The replay cannot rebuild a full-screen program's history, and you
       cannot measure that from the ring.** Replaying byte history reproduces
       the screen for line-based output. For a TUI it does not, and lines
       vanish from the scrollback (2026-08-26 report: a Claude Code tab left
       in the background, screen always correct, history above it short).
       Two comparisons were tried and both are wrong:
       - **Ring lines vs terminal lines.** Not the same unit. The ring counts
         newlines in the byte stream, and a TUI redrawing in place emits them
         constantly while adding nothing to the scrollback - measured, the
         ring grew 303 -> 711 while the terminal sat flat at 69. No margin
         rescues that comparison.
       - **Re-checking at restore time.** Setting `scrollback = 0` makes xterm
         evict immediately, so by then the buffer is back to the viewport
         height (every restore logged exactly 70 lines) and the measurement
         happens after the loss.

       Decide at DROP time on the one thing that is knowable: does the
       terminal hold anything above its viewport? If yes, keep it. Also never
       drop while in the alternate screen - the ring trims from the front, so
       the `?1049h` scrolls out and the replay runs cursor positioning against
       the normal buffer.

    7. **Snap the screen to device pixels (WebKitGTK).** A canvas at a
       fractional position bleeds its edge into the neighbouring device
       pixel, and WebKitGTK does not repaint that pixel when the cell it
       came from changes: the block cursor left a 1px "_" under every spot
       it moved away from, with both renderers. The layout puts
       `.xterm-screen` at .5 / .34 px routinely; `snapScreen()` moves
       it onto whole pixels on every resize and activation, with a
       relative left/top offset (see 119: never a transform). Chromium snaps
       canvases itself, so a plain xterm page never reproduces it.

    **Measure with the buffers FULL.** An idle measurement said scrollback was
    not the cost. It is, by a wide margin.

    **And instrument before theorising.** Four builds went out on four
    different diagnoses (reorder buffer, ANSI resync, alternate screen,
    renderer race) before logging the two numbers that decide the drop. The
    log disproved two of those fixes in one reading. Log to the in-app viewer
    via `FrontendLog`, not `console` - DevTools are compiled out of production
    builds (`production && !devtools`), so a console warning never reaches the
    person reporting the bug.


54. **The backend ring trims in batches, on a line boundary.**

    Two things about `scrollbackBuf` (internal/ssh/session.go, mirrored in
    internal/local/scrollback.go) that look like details and are not:

    - **Trim on a newline, not an exact byte.** Cutting at
      `len-scrollbackCap` left the first replayed line chopped mid-word, which
      reads as corruption. `trimToLineStart` drops the leading fragment, but
      gives up after scanning 4 KB: a full-screen TUI can fill the ring with no
      newline at all, and a chopped first line beats an empty scrollback.
    - **Trim in batches (`scrollbackSlack`), and COPY with headroom.** Cutting
      back to exactly the cap means the next write is over it again, so every
      chunk pays a full 1 MB copy - measured 14000 writes at 2.15s versus 8ms,
      a 250x regression that would stall a busy session. Let the buffer run to
      cap+slack, then cut, and give the new slice room to grow (a right-sized
      `make` leaves cap == len and reallocates on every append).

    The ring is 1 MB (~8000 lines) because it is what a tab replays from after
    the background release; at 256 KB the returning tab visibly lost history.
    `TestAppendStaysFastPastTheCap` guards the performance side.

55. **A dynamic-inventory session's connection id is synthetic - resolve it
    with `resolveAnyConnection`, never `resolver.ResolveConnection`.**

    Dynamic entries have no `connections` row. Their sessions carry
    `"dyn:<entryID>"` (minted by `sshConnectDynamicInternal`), so anything
    calling `resolver.ResolveConnection` directly gets "not found" on every
    Proxmox / Hetzner / AWS / Ansible host while saved connections work fine.

    The failure is silent in the UI: the button is rendered, it is clickable,
    the rejected promise lands in a `catch` that shows a hint nobody reads.
    This bit three separate times before it was generalised - pane splitting,
    Reconnect, then the whole copy group (host / user / password / ssh command)
    plus "open in system terminal" - each fixed in place when reported, while
    `sshConnectDynamicInternal` and the batch-exec loop had each grown their
    own private copy of the same resolve. That is why connect and batch worked
    and nothing else did.

    `resolveAnyConnection` (app.go) takes either id shape. It rebuilds the
    synthetic `store.Connection` and resolves it against the folder chain,
    including `applyAnsibleVarsToConnection` - skip that and a copied ssh
    command silently disagrees with what Connect actually does.

    Deliberately NOT routed through it: `sshConnectInternal` and `LocalConnect`
    (dynamic connects have their own path; local is gated on a real row), and
    the probe / VNC resolvers, which already carry dedicated dynamic handling.

    When adding any feature that resolves a connection id, ask first whether a
    dynamic host reaches it. If the id can come off a live session, it can be
    `dyn:`.

56. **A process-scoped singleton must not swallow the Activity.**
    `WailsBridge` is a process singleton because the Go runtime it fronts
    has one `main()` that cannot run twice, so it holds
    `getApplicationContext()` rather than leaking a destroyed activity.
    That is correct for the runtime and wrong for anything needing a UI
    host: `BiometricPrompt` requires a live `FragmentActivity`, and
    `authenticate()` gated on `context instanceof FragmentActivity`, which
    an application context never satisfies. Biometric unlock failed with
    "no activity" and never drew a prompt (shipped in v0.89.0, fixed in
    v0.89.1). The bridge now carries a separate `volatile activity` field:
    `MainActivity.onCreate` calls `attachActivity(this)`,
    `onDestroy` calls `detachActivity(this)`.

    Two rules when adding any bridge method that touches UI:

    - Take the activity from that field, never from `context`. Anything
      that shows a dialog, a prompt, a permission request, or starts an
      activity for a result belongs here. A plain `startActivity` can use
      the app context but needs `FLAG_ACTIVITY_NEW_TASK` (see `openURL`).
    - Detach must be identity-guarded (`if (this.activity == dead)`). On a
      configuration change Android runs the new activity's `onCreate`
      before the old one's `onDestroy`, so an unconditional `null` lets
      the outgoing instance clear the incoming one's registration - back
      to "no activity", but only after a rotation, which is exactly the
      case manual testing misses.

    Same shape as the `detachWebView` pair added alongside the singleton:
    the bridge outlives every activity, so every per-activity reference it
    holds needs an explicit attach/detach, guarded by identity.

57. **A hand-written lexer must escape its own output, and a decorating
    pass runs over markup it already emitted.** `miniHighlight.ts` colours
    a line in several passes: strings first, then keywords, then comments.
    Each later pass sees the earlier pass's `<span class="tok-str">`, and
    `class` is a Python keyword - so the keyword pass rewrote the word
    `class` *inside the attribute it had just produced*, yielding
    `<span [kw:class]="tok-str">` and visibly broken output. The fix is
    `outsideTags(html, fn)`, which applies a pass only to the chunks that
    sit between tags; shell and log passes go through it too.

    Two rules for any new lexer:

    - Escape at the point of emission (`esc()`), never at the end. A
      later pass cannot tell an escaped `<` from one it must escape.
    - Never run a bare `String.replace` over a partially-marked line.
      Route it through `outsideTags`. The failure is invisible until a
      keyword happens to collide with a class name, which is exactly
      what test fixtures don't contain - the tests now assert balanced
      spans and no nested attributes instead.

58. **A file's line terminator is part of every line-anchored regex.**
    `/opt/pvpgn/docker-compose.yml` hung the quick view on "Loading"
    forever while an identical-looking file rendered fine. The difference
    was CRLF: splitting on `\n` alone leaves a trailing `\r` on every
    line, which sits between the text and the `$` anchor, so
    `/^(\s*-\s)(.*)$/.exec(line)!` returned null on a list item, the
    non-null assertion threw, and the TypeError escaped out of
    `$derived.by` - killing the render with no console the user could
    see. Three separate fixes, all of which are load-bearing:

    - Split on `/\r\n|\n|\r/`, so no lexer ever sees a stray `\r`.
    - Per-line `try { fn(line) } catch { esc(line) }` in `highlight()`.
      This is the one that matters: any future lexer bug now costs one
      line of colour instead of the whole view.
    - Never a non-null assertion on a regex result in a lexer.

    Saving keeps the file's own terminator (`detectEol`): a CRLF file
    stays CRLF, and a mixed file is normalised to CRLF rather than left
    half-and-half. The editor marks CRLF/MIXED so the user knows which.

59. **`$effect` tracks the state it writes, not just the state it
    reads.** `SftpViewModal` loaded its file in an `$effect`, and `load()`
    assigns `formatted = false`. That write made `formatted` a dependency,
    so toggling Format re-ran the effect, which reset it - the button
    looked dead. Load-on-open is not reactive work: it runs `onMount`, and
    a `{#key viewing.path}` around the modal re-mounts it for a different
    file. Reach for `{#key}` + `onMount` whenever "run once per X" is the
    actual requirement; an `$effect` that writes its own trigger is a
    loop that Svelte 5 merely hides.

    Two neighbours in the same modal, same root cause of "the DOM is not
    yours to reassign":

    - A textarea bound with `bind:value` moves the caret to the end when
      the bound value is reassigned. The post-save re-read therefore uses
      `sftpStat` for the mod-time baseline only, and never touches
      `content`.
    - `#app { user-select: none }` (`style.css`) is deliberate app-chrome
      policy; content opts back in with `.selectable` or `<pre>`. And
      when text is painted under a transparent textarea, an opaque
      `::selection` background hides the paint - the selection has to be
      a translucent `color-mix`, with `color: transparent`.

60. **pkg/sftp's `Read`/`Write` are latency-bound; whole-file copies go
    through `WriteTo` / `ReadFromWithConcurrency`.** A copy loop with a
    64 KB buffer keeps two 32 KB requests in flight, so throughput is
    RTT-bound: it ran at under half of OpenSSH scp. `File.WriteTo`
    (download) and `File.ReadFromWithConcurrency(r, 0)` (upload) keep up
    to 64 in flight. Plain `ReadFrom` is NOT the same: it only pipelines
    on a client built with `UseConcurrentWrites`, and it sizes the
    pipeline from the reader's `Len`/`Size`/`Stat`, which any wrapper
    hides. Cancel and progress therefore live in the wrappers
    (`progressWriter` / `progressReader` in `internal/ssh/sftp.go`), not
    in a loop. Both honour the file offset set with `Seek`, which is
    what `.part` resume relies on. `sftp_transfer_test.go` has a
    latency-pipe harness that measures this; its teardown must close the
    pipes before the client/server, or each side's receive loop blocks
    forever.

61. **SFTP v3 RENAME refuses an existing target.** OpenSSH follows the
    spec, so renaming a finished `.part` over an existing file fails.
    `renameReplacing` tries `PosixRename` (the `posix-rename@openssh.com`
    extension: atomic, replaces) and only then remove-then-rename.
    Locally `os.Rename` replaces on Windows too (MoveFileEx with
    REPLACE_EXISTING).

62. **A window that did not open a tab rebuilds it from the backend
    alone.** The detached window, re-dock and reload recovery all build
    tabs from `SshActiveSessions` / `LocalShellList`, so anything the tab
    bar shows (name, icon) must be carried by the backend session - a
    local shell's `ConnectionID` / `Name` were missing and a saved WSL
    connection came back as "wsl". The icon additionally resolves through
    `tree.connectionById`, which is empty unless that window called
    `tree.load()`; `DetachedWindow` does so on mount. The main window's
    re-dock looked right only because it kept its original store entry -
    do not test a tab-rebuild path through re-dock alone.

63. **opkssh "Sign in now" is `ensureCert(force)`, not a second login
    path.** It shares the per-credential lock and login party with
    connects, so concurrency is settled by that machinery: a forced
    sign-in that had to WAIT for the lock inherits the cert the holder
    just fetched instead of opening a second browser tab (`force &&
    !waited`), and an explicit click bypasses the post-cancel cooldown
    that stops queued connects from reopening the browser. The browser
    flow is reached through the `opksshLogin` package variable so tests
    can substitute a fake that issues a real key + cert
    (`opkssh_signin_test.go`).

64. **Terminal output speed is bounded by the NUMBER of events, not
    their size.** Measured on Windows/WebView2 with `seq 1 1000000`
    (7.9 MB): the pump read it in 366 ms as 1407 events of ~5.6 KB,
    the JS handlers used 67 ms, xterm kept up - and the events still
    took 1726 ms to arrive, about 1.2 ms of delivery each. Both pumps
    (SSH and local PTY) therefore push through `internal/outbatch`:
    the first chunk after 10 ms of quiet is emitted at once (echo
    latency unchanged), the rest of a burst is held for up to 10 ms or
    256 KB and emitted as one event. Same run: 46 events, 1057 ms.
    Do not go back to one event per read, and do not "fix" throughput
    by shrinking reads to stay under the 8 KB inline limit from
    gotcha 49 - that multiplies the event count. The coalescer calls
    emit under its own lock, so the flush timer and the pump never
    reorder bytes; `cum` is still assigned in `appendAndEmit`, after
    batching, so it stays a byte offset of what was emitted.

65. **Command timestamps live in the backend, not in xterm.** An xterm
    marker dies with the buffer, and the buffer is rebuilt from the
    backend ring on every scrollback release (15 s in the background),
    detach, redock and reload. So Enter at a prompt goes through
    `SshWriteCommand` / `LocalShellWriteCommand`, which records
    (output byte count, time) in `cmdmarks.Log` BEFORE writing - after
    the write the count could already include the command's output.
    Snapshots return the marks inside the ring; the replay writes the
    snapshot in pieces cut at each mark and places the marker in each
    piece's write callback, which xterm runs as soon as that piece is
    parsed. `resyncAnsi` may only trim the head, or the offsets break.
    "At a prompt" means normal buffer, focus reporting (?1004) off and
    mouse tracking off: Claude Code and other Ink TUIs draw in the
    normal buffer but turn ?1004 on (measured). xterm's decoration
    API with `anchor: "right"` and no `x` leaves `right` unset and gives
    the element no colour, so both are set in `onRender`.

66. **A Settings page must be wrapped in `<div class="group">`.** The
    width cap and centring come from `.content > .group`; three pages
    that skipped it rendered full width. Deep links take
    `section#setting` (several ids joined by `|`, tried in order) and
    highlight the element with that `data-setting`; the highlight class
    is added from script, so its CSS must be `:global(...)` with a
    `-global-` keyframes name, or Svelte prunes it as unused.

67. **`clickOutside` sees a click on a confirm dialog as outside.** A
    popover that awaits `showConfirm` closes under its own dialog
    unless the action is passed `enabled: false` while the confirm is
    up (IconPicker's `confirming`). Re-enable it on the next tick: the
    click that closed the dialog is still being dispatched.

68. **A preference syncs unless its key is listed as machine-local.**
    Sync seals the whole store.db and a pull mirrors it back, so every
    `SettingsSet` key travels to the user's other machines by default -
    grepping the syncer for "settings" finds nothing, which makes it
    look like settings are excluded. The exceptions are routed by key:
    `localStateKeys` in `local_state.go` sends a key to
    `<DataDir>/local-state.json` (outside the sync and backup envelope),
    and `machineLocalSettings` in `internal/store/mirror.go` keeps a key
    through a pull. A new per-machine preference needs its key in
    `localStateKeys`; the match is exact, so a versioned key has to be
    listed for every version still written.

69. **Turn a dynamic entry into a connection only through
    `dynamicConnection`.** It layers the Ansible per-host vars and the
    cloud bastion route (`applyBastion`) onto the synthetic
    `dyn:<entry id>` connection. Connect, batch exec, liveness probe,
    pin, convert-to-static and the copy-ssh-command helper all call it;
    batch exec used to build its own and silently skipped the Ansible
    jump hops. Public/private addresses are not columns: they are read
    back from the entry's Raw JSON with `inventory.Addresses(provider,
    raw)`, so a new cloud provider needs a case there and an `*Addrs`
    helper its `pick*Hostname` shares (including the "auto" source).

70. **Never read the store inside `WithTx`.** `store.Open` caps the pool
    at one connection (`SetMaxOpenConns(1)`), and the transaction holds
    it, so a plain `a.db.GetFolder` (or any non-`Tx` read) inside the
    callback waits for itself forever - no error, no timeout, the caller
    just hangs. Read what the write needs BEFORE opening the transaction
    (see `writePlan`, which merges existing folder settings up front).

71. **The LLM prompt is one file, and commit_plan blocks.**
    `internal/mcpprompt/prompt.md` (go:embed) is both the MCP
    `instructions` and the "Copy system prompt" text; there is no second
    copy. `app_mcp_instructions_test.go` fails when the prompt misses a
    registered tool or names a tool or argument (json tag of an
    `mcp*Args` field) that does not exist. `commit_plan` waits for the
    user's decision in the approval modal, so anything the model is told
    to write "in its reply" appears only after the modal closes - ask
    for it BEFORE the call.

72. **Broadcast state has two views: `members` is only the default
    group.** Any guard on "is there someone to fan out to" must look at
    all groups (`hasPeers` / `hasInAnyGroup`); a `members.size` check
    silently drops keystrokes for sessions that live only in a named
    group. A command fanned out to peers is marked per target by the
    backend (`WriteCommand` + a `command_stamp:<id>` event sent BEFORE
    the write, so the marker lands on the command line, not the echo);
    each receiver decides from its own terminal state whether to show it.

73. **The stats probe is positional: append sections, never insert.**
    `statsProbeCommand` (`internal/ssh/serverstats.go`) is one shell line
    split on `__SSHTOOL_SEP__`, and `parseServerStats` reads section N by
    index (8 = `df -Pi`, 9 = a systemd marker line plus the failed unit
    names). A section inserted in the
    middle shifts every later one and nothing fails loudly - the values
    just go to the wrong fields. `StatsProbeCommandDarwin` stops at 7, so
    anything past it must default to "unknown" (-1), which is why
    `FailedUnits` and `InodePct` start at -1 rather than 0. The same probe
    feeds local shells (`internal/local/stats.go`); a new section has to
    be valid POSIX sh there too.

74. **`systemctl --failed` counts every unit type.** The status bar chip
    uses it, so the Services tab's Failed list must NOT add
    `--type=service`, or a failed mount makes the chip say 1 while the
    list it opens is empty (`ListServices` in `internal/ssh/sysinfo.go`).

75. **`shellQuote` (tcpdump.go) leaves `; | &` unquoted.** It only quotes
    strings with spaces, quotes, `$`, backtick or backslash. Anything that
    came from a remote host or a user and goes into a command line uses
    `quoteAlways` instead (du mount path, unit names). Unit names
    additionally pass `unitNameRe` before reaching a shell.

76. **Header buttons that `stopPropagation` hide their clicks from a
    window listener.** `PaneNode`'s Copy / Tools menus close on a
    capture-phase `pointerdown` on the window, checked against the two
    anchors; a bubbling `onclick` on the window never saw the LLM or
    tunnel button clicks and left the menu open under their popover. Any
    new header dropdown needs the same, and opening one should close the
    others (`openHeaderMenu`).

77. **Fleet tools see dynamic hosts only once their folder was loaded.**
    `folderHostIds` (`fleetStore.svelte.ts`) collects `dyn:<id>` from
    `tree.dynamicEntries`, which is filled on demand
    (`tree.loadDynamicEntries`) when a dynamic folder is opened. Callers
    that act on a folder go through `folderHostIdsLoaded` (menu) or load
    `unloadedDynamicUnder` first (Fleet bar); a new caller of the plain
    `folderHostIds` on a folder silently misses never-expanded subfolders.

78. **Fleet exports carry whole numbers, and authorized_keys presence is
    judged by the key.** A decimal point turns into a date or text in a
    comma-decimal spreadsheet, so CSV / Copy table sizes go out as
    integers (disks GiB, memory MiB) with the unit in the header.
    `CopySSHKey` checks `type base64` with `grep -qF`, not the whole line:
    matching the full line re-added the same key under a new comment.
    The comment is limited by `keyCommentRe`; the key line itself by
    `authorizedKeyRe`, which rules out quotes and options, so the key
    can sit inside single quotes in the remote command.

79. **Failed-unit ignore scopes are plain strings, and a local shell keys
    on its display name.** `failedIgnore.svelte.ts` stores
    `failed_units_ignore:<scope>` for a connection id, `folder:<id>` or
    `local:<shell>`. A local shell has no connection, so StatusBar builds
    `local:` + `ServerStats.shell` ("WSL Ubuntu"): renaming that label, or
    a distro rename, orphans the list. A dynamic host finds its folder
    through `tree.dynamicEntries` (same limit as 77), so a tab restored
    before its folder was expanded only honours the host scope.

80. **Local-shell System status tabs reuse the SSH parsers through a
    `RunFunc`.** `TopProcessesVia` / `ListServicesVia` / `UnitLogVia`
    (internal/ssh/sysinfo.go) take any runner; `local.Session.RunSysinfo`
    feeds them through `wsl.exe -e sh -c` or `sh -c`. Only WSL and Linux
    qualify (`SupportsSysinfo`) - macOS ps has no `--sort`. The actions
    (kill, restart) stay SSH-only; nothing escalates locally.

81. **Modal z-index ladder.** Fleet dialogs and System status 9000-9001,
    ConfirmModal / PromptModal 9500, host key and auth prompts 9550, quit
    prompt 9600. A prompt raised mid-connection must sit above every tool
    window, or a Fleet run that hits it looks hung. A wide `FleetShell`
    body is a flex column (children `flex-shrink: 0`), so an inner scroll
    box needs `flex: 1 1 0` + `min-height` to keep its scrollbars on screen.

82. **Workspace frames rely on one invariant: a workspace's tabs are one
    contiguous run in `paneTabs.tabs`.** The tab bar draws a frame per run,
    so a stray member elsewhere draws a second frame. Every path that adds
    or moves a framed tab keeps the run whole: `addTabFromLayout` splices a
    tab with `workspaceId` after the last tab of its workspace (redock),
    `moveToWorkspace` relocates the tabs it reassigns, and a bar drop takes
    the frame of the tab it lands on. A new path that inserts tabs must do
    the same. `workspaceId` travels in `SerializedPaneTab` and in the
    reopen-last-session `TabSpec`, never in a workspace's own layout JSON.
    The dirty dot tracks membership changes only, not splits inside a frame.

83. **Quick-connect ids (`quick:<uuid>`) exist only in `App.quick`.** They
    are never in the store, so anything that dials by connection id must
    special-case them: `reconnectConnect` (reconnect, Reconnect button,
    pane split via `SshReopen`) looks them up there; `specForSession`
    returns null and `closeTab` leaves them off the Ctrl+Shift+T stack, or
    they would be restored or saved into workspaces by the back door. They
    share the dial path with dynamic hosts through `connectSynthetic`; each
    caller passes its own audit record. A restart forgets them, by design.

84. **About reads versions from the binary, two ways.** Go modules come from
    `debug.ReadBuildInfo` (survives `-trimpath` and `-s -w`); a module only
    shows if it is in the `aboutModules` list and linked into this build.
    Frontend versions are a Vite `define` (`__FRONTEND_DEPS__`, declared in
    `vite-env.d.ts`) - vitest has no such define, so a test that imports
    `Settings.svelte` would hit an undefined global. `main.appCommitDate`
    is an ldflag in every platform Taskfile; android has two BUILD_FLAGS
    and both carry it. A build without it shows "unknown" and About hides
    the row.

85. **The inventory timer runs before the vault is open.** It fires 2s
    after start, ahead of a passphrase or sidecar unlock. A token-backed
    folder then gets `ErrVaultLocked` from `resolveSecrets`, and a timer
    refresh (force=false) treats that as a wait: no `last_error` write, the
    cache stays. `VaultUnlock` / `VaultAutoUnlock` call
    `inventory.VaultUnlocked()` to refresh those folders at once. A forced
    (user) refresh still reports the locked vault.

86. **On Windows, `Window.Restore()` un-maximises.** It is `SW_RESTORE`,
    which restores a maximised window to normal size as well as a minimised
    one. Guard it with `IsMinimised()`; `Focus()` already un-minimises.
    Calling it unconditionally in "show the main window" made every
    notification or tray click shrink a maximised app.

87. **A jump hop can be a reference; expand it before anything reads the
    chain.** `JumpHostSpec.connection_id` points at a saved connection or,
    as `dyn:<folderId>/<externalId>`, at an inventory host (provider id,
    never the entry row id - that changes on re-add and differs per
    machine). `resolver.ResolveConnection` / `ResolveWithRefs` expand it;
    a path that calls plain `ResolveWith` and dials hands the SSH layer a
    hop with an empty hostname. Rules in `jumprefs.go`: the referenced
    bastion's own chain is prepended only when it is the FIRST hop; a
    bastion meeting itself in its (inherited) chain keeps only the hops
    before itself (folder "jump through the bastion that lives in it");
    any other repeat is a loop error. Import remaps both forms
    (`exporter/importer.go`, after the connection pass).

88. **Nothing bounded a dial through a bastion.** `ssh.Client.Dial` has no
    context and the bastion gives up on a dead target only after its own
    TCP timeout (~2 min), and `ssh.NewClientConn` has no deadline at all,
    so a host that accepts TCP but never speaks SSH hung the connect - and,
    on the shared-bastion path, the pool lock. Use `dialThrough` for
    direct-tcpip and a conn deadline around non-interactive handshakes
    (`dialChainFrom`). Never put that deadline on `Connect`'s own target
    handshake: it carries interactive auth (password, keyboard prompts).

89. **A taken local port is a typed error, not text.** `listenSticky`
    returns `*PortInUseError` (holder forward id, or Windows' excluded
    range via WSAEACCES 10013; Go's `syscall.EADDRINUSE` is NOT the WSA
    10048 code). The app rewrites it in `forwardErr`; starts nobody clicked
    (auto-start, reconnect restore) must go through `startForwardFor(...,
    true)` or their failure only reaches the log. Frontend callers show
    Go errors through `errMsg` - `e.message` is a JSON envelope.

90. **Three places key an inventory host the same way.** Jump references,
    the tree's bastion marks (`bastionUsage`) and the role filter all use
    `dyn:<folderId>/<externalId>` (`resolver.DynRef` / `jumpRefs.dynRef`).
    A directly connected dynamic host carries `dyn:<entryId>` instead;
    `resolver.DynamicSelfRef` maps it so the chain's self check works.
    Change one format and the marks, the filter and "a bastion inside its
    own folder" silently stop matching.

91. **Connection behaviour limits live twice.** `connectPrefs.svelte.ts`
    (IntPref min/max/default for the Settings UI and bulk connect) and the
    backend clamps in `runReconnect` / the jump pool's `linger`
    (`intSetting`). Keep them equal; the backend clamp is what applies.

92. **openpubkey's browser override is additive.** `SetOpenBrowserOverride`
    is a test hook: with `ToProvider(true)` the provider runs its own
    launcher (`util.OpenUrl`, powershell.exe on Windows since openpubkey
    v0.25) AND the override - a console flash and two browser tabs. With
    `BrowserOpenHook` set, build the provider with `ToProvider(false)`
    (`runOpksshLoginNative`). Windows wires the hook to ShellExecuteW in
    `openurl_windows.go`.

93. **Stores and components that differ only in case.** `confirmModal.svelte.ts`
    sits next to `ConfirmModal.svelte` (also promptModal, contextMenu,
    tagFilter). Import such a store with its full `.svelte.ts` name: on
    macOS's case-insensitive filesystem `./confirmModal.svelte` resolves to
    the component and vite fails, while Linux CI builds fine.
    `caseImports.test.ts` enforces it.

94. **x/crypto never retries an auth method name.** Once a "password"
    method fails, every later "password" method in `ClientConfig.Auth` is
    skipped. Two `ssh.Password` entries (a credential's and the
    connection's own), or a stored password followed by the prompt's
    `PasswordCallback`, silently lose the second. Feed all passwords for a
    hop through `passwordSequence` (one `RetryableAuthMethod`), via
    `targetAuthMethods`; never append another password method.

95. **A cleared `<input type="number">` binds `null` in Svelte 5**, not
    `undefined`. Code that sends "clear this field" only for `undefined`
    silently keeps the old value (a forward's fixed port survived being
    emptied). Normalise number fields before building the payload
    (`portOrUndef` in PortForwards.svelte).

96. **The quiet connect deadline covered authentication.** `dialChainFrom`
    bounds the handshake for tab-less connects (fleet, batch, bastion
    pool). Set once to the connect timeout, it also capped auth, so a
    server whose AuthorizedKeysCommand is slow (opkssh verify on a slow
    resolver: 10-30s) failed every host with "i/o timeout" while an
    interactive connect worked. `bannerDeadlineConn` moves the deadline to
    `quietAuthBudget` once the server's first bytes arrive; keep the
    connect timeout for "TCP open, no SSH", never for auth.

97. **Package-manager output that is not what it looks like.**
    `dnf updateinfo list --security` prints advisory/package pairs, not
    packages (283 "security updates" on a host with 12 updates): count
    unique names. A `/boot/vmlinuz-*` mtime is the package's, days before
    the install (rpm and kernel-install preserve it): use the ctime for
    "installed when". The newest rpm INSTALLTIME is any install, not the
    last patch day: read `dnf history` / apt `history.log` for upgrades.

98. **Facts catalog, presets, report defaults and run history are owned
    by Go** (`internal/ssh/facts.go`, `app_facts_store.go`). The Gather
    facts dialog and the MCP tools both read them through IPC. Do not
    add a frontend copy of a label, preset or threshold - the two drift,
    and the LLM then applies different rules than the report shows.

99. **Svelte drops whitespace at the end of an `{#if}` block.**
    `{#if a}A · {/if}B` renders "A ·B". Build such separators in an
    expression (`{a ? \`A · \` : ""}B`).

100. **Untagged `app_*.go` files build on android too; the MCP tool args
    do not.** The MCP args structs live in `app_mcp_desktop.go`
    (`//go:build !android && !ios`, and a test parses them there). A
    shared file that names one (`mcpGatherFacts(in mcpFactsArgs)`)
    compiles on desktop and in every Go test, and fails only in the CI
    android job - after the tag is pushed. Give the shared code its own
    struct and convert in the handler (`factsGatherRequest(in)`; struct
    conversion ignores tags). Before tagging, compile the main package
    for android, not just `./internal/ssh/`:
    `CC=$ANDROID_HOME/ndk/<ver>/toolchains/llvm/prebuilt/linux-x86_64/bin/aarch64-linux-android21-clang CGO_ENABLED=1 GOOS=android GOARCH=arm64 go build -tags android -buildmode=c-shared -o /tmp/x.so .`
    Without the NDK the types can still be checked, which finds a method that only the desktop file has: `CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -gcflags=ssh-tool=-e -tags android -o /dev/null .`
101. **OpenConnect login forms: field names do not say which login they
    are.** ocserv asks the one-time code in a LATER round under the same
    field name `password` as the first password - only the round's
    message ("Please enter your OTP password.") tells them apart
    (`ocOTPRe`). A Cisco ASA double-auth form shows `username`,
    `password`, `secondary_username`, `secondary_password` in ONE round
    with identical labels ("Username:", "Password:"). Rules in
    `ocAuthFiller.fill`: `secondary_*` or an OTP-worded round = the second
    login; a blank second username is ASKED, never copied from the first
    (the ASA wants a different account there and a copied one is a failed
    login that counts toward lockout); a round with `error` set (the
    gateway rejected the last answer) is asked in full with nothing
    autofilled - by then every source was used and guessing by order put
    the second password into the first one's field. Each round is logged
    with field names, labels, roles and the answer's source, never values.

102. **`x/crypto/pkcs12` cannot read current .pfx files.** It only knows
    the legacy RC2 / 3DES bags; OpenSSL 3's default and current Windows
    exports use AES-256 (PBES2) and fail with an unhelpful error. Client
    certificates go through `software.sslmate.com/src/go-pkcs12`
    (`DecodeChain`), see `creds.ParseClientCert`. In a PEM the leaf is the
    certificate that matches the key, not the first one in the file.

103. **A field shared by every network profile kind is dropped by the
    per-kind edit paths.** `NetworkProfileUpdate*` rebuild the config
    JSON from a typed struct (wg.Profile, NetbirdConfig, ...) that does
    not declare shared fields such as `idle_stop_minutes`, so an edit
    silently reset it. Every update path wraps its JSON in
    `carryIdleStop(old, new)`; a new shared field needs the same, or a
    map-patch like `patchPolicyJSON`.

104. **Settings had no disabled button style, and SearchableSelect's empty
    choice says "(inherit)".** A disabled "Add profile" looked clickable
    and did nothing, with no hint why. Settings now dims `:disabled`
    buttons and the OpenConnect form says what is missing. Outside
    inheritance contexts pass `emptyLabel` ("Ask at login", "None") -
    "(inherit)" on a VPN profile field reads as a bug.
105. **A parser of secret material must not quote its input in errors.**
    `url.Parse` (and many decoders) put the whole input into the error
    text; `totp.Parse` wrapped it, the SSH autofill and the OpenConnect
    filler logged it, and a malformed `otpauth://...?secret=...` URI
    landed in app.log (CodeQL go/clear-text-logging). Parse errors of
    anything that carries a secret are constant text on a sentinel
    (`totp.ErrUnsupported`), and `TestParseErrorsDoNotQuoteTheSecret`
    feeds secret-bearing input through every error path. Same rule for
    the next secret format (certificates, keys, tokens): log the kind of
    failure, never the value or a wrapped library error that echoes it.

    The OpenConnect form also showed the base Settings `label` style
    (column + top margin) leaking into radio / checkbox labels and grid
    cells; dense forms reset it on their own field class (`.oc-field`,
    `.oc-choice`) instead of fighting it per element.

106. **An OpenConnect session is ended by `Close`, kept by a detach.**
    sing-openconnect's `Client.Close` sends the CSTP DISCONNECT, which
    the gateway takes as a logout: the cookie is dead afterwards. Session
    reuse therefore needs the helper to exit WITHOUT `Close` (`detach`
    command -> `os.Exit`), and only the idle stop detaches; a manual stop,
    a profile edit / delete and app quit go through `tunnelStop` (stdin
    EOF -> `Close`) and forget the cookie. The cookie is a bearer
    credential for the session: memory only (`ocSessions`), never the
    vault or sync. Two more traps from the lab: the engine reads a bare
    `ClientOptions.Cookie` as `name=value` split at the first `=`, so a
    base64 token with padding became name "abc", value "=" ("direct
    cookie does not contain webvpn") - always pass `webvpn=<cookie>`.
    And the engine exposes no cookie at all: the plugin vendors it with
    small patches (`openconnect/third_party`, each marked "ssh-tool
    patch" and listed there; one also fixes the DTLS MTU probe buffer);
    re-apply them when updating the engine. Lab check: ocserv with `cookie-timeout`,
    login -> detach -> resume shows zero auth rounds, a normal stop ->
    resume falls back to a full login.

    The fake helper in `internal/tunnelhelper/auth_test.go` covers the
    `session` event and that `Manager.Detach` sends `detach` rather than
    closing stdin.

107. **OpenVPN key directions are not all the same way round.** The
    plugin's own client (`ssh-tool-plugins/openvpn/internal/ovpn`) got
    the data channel wrong first: the CLIENT sends with key 0 of the
    256-byte key block and receives with key 1 (OpenVPN's
    KEY_DIRECTION_NORMAL on the client side), the opposite of tls-crypt,
    where the client sends with key 1. tls-auth follows the
    configuration's key direction (`key-direction 1` / `tls-auth x 1` on
    a client; none = bidirectional). AEAD AD is opcode + peer id +
    packet id for P_DATA_V2 but only the packet id for P_DATA_V1, and
    the tag goes BEFORE the ciphertext. On renegotiation both sides send
    a SOFT_RESET (the server waits for ours on the new key id, else "key
    IDs out of sync"), and a server with auth-gen-token renews the token
    in a second PUSH_REPLY after each renegotiation - ignoring later
    pushes failed the next renegotiation with "token expired". Every
    one of these only shows against a real server: the lab matrix
    (`ovmatrix` cases: tls-auth, tls-crypt, TCP, CBC / ChaCha, stub
    framing, net30, renegotiation by either side and across the 7->1 key
    id wrap, auth-token, CRV1, static challenge, restarts, 3% loss) is
    the regression test, plus `go test -tags lab -run OpenVPNLab` for
    the app glue.

108. **tun2socks sends EVERYTHING to the proxy by default.** Its
    entrypoint clones the main table, replaces the default route with
    the tun device and adds `ip rule not fwmark 0x22b table 0x22b`, so
    `TUN_INCLUDED_ROUTES` adds nothing - every destination, the runner's
    git and S3 cache included, went into the customer VPN. The generated
    gateway command deletes that catch-all rule (`EXTRA_COMMANDS='ip rule
    del not fwmark 0x22b table 0x22b'`), leaving only the included
    routes. Also: Docker refuses `extra_hosts` with
    `network_mode = "container:..."` (put them on the gateway, jobs share
    its hosts file), and a Linux Docker host cannot reach a proxy bound
    to 127.0.0.1 (Docker Desktop can, via host.docker.internal).
    `go test -tags lab -run OpenVPNLabLocalProxy` checks both directions:
    the VPN target through the gateway, a LAN container not through it.

109. **A tunnel session has no shell, and the resolved `tunnel_only` is not
    how a session runs.** The tunnel manager (`app_tunnels.go`) opens a
    saved connection through `sshConnectWith(..., tunnel=true)`, which sets
    `ResolvedSettings.TunnelOnly`; `sshlayer.Connect` then skips
    `NewSession`/`RequestPty`/`Shell` and `waitTunnel` waits on the target
    client instead, so `stdin`/`channel` are nil and `Write` errors. The
    resolved value (folder inheritance) only says what the connection IS -
    its default action - so every other `sshlayer.Connect` caller sets it
    to false itself: the synthetic path (`connectSynthetic`, inventory
    hosts + quick connect) and the VNC bridge. Miss that on a new connect
    path and a folder's `tunnel_only` gives you a tab over a session with
    no shell. Related rules:
    - `sessionMeta.tunnel` keeps tunnel sessions out of
      `SshActiveSessions`, which every window's tab recovery reads. The
      meta is written BEFORE `pool.Add`, else a window recovering at that
      moment builds a tab for it.
    - A tunnel's session gets its forwards from the tunnel loop, not from
      `sshConnectWith`: every spec, on a start and on a reconnect
      (`forwardsAutoStartFor(..., all=true, skip)`), except the ones the
      user stopped (`handStopped`, set in `ForwardsStop`), which stay
      stopped and do not count as degraded. Forwards the loop starts land
      after the connect returned, so a session that died meanwhile may
      have missed its close hook's `StopAllForSession`: the loop's
      not-ours-any-more return and `tunnelSessionClosed` both stop the
      session's forwards again.
      The loop sets `e.sessionID` before starting them (so `TunnelStop`
      and the close hook see the session) but flips the state to
      `connected` only after: a list taken in between would show a
      connected tunnel with nothing listening. Degraded reads forward
      state from every session (`forwards.List("")`), since a terminal
      started before the tunnel may hold a spec.
    - A tunnel's close hook goes to `tunnelSessionClosed`, not
      `spawnReconnect`. The tunnel loop retries only `tunnelRetryable`
      (network) failures: a login or host-key failure retried every
      minute would put its prompt up every minute.
    - The forward pool keys listeners by SPEC id, so a spec may run in
      one session at a time; `forwardsAutoStartFor` and
      `restoreForwardsOnReconnect` skip specs running anywhere
      (`forwards.List("")`), and `PortForwards.svelte` reads live state
      the same way, not per session.
    - `TunnelsList` stops tunnels whose connection row is gone; the
      frontend lists on every tree reload, which covers deletes from the
      UI, MCP plans and sync pulls alike.

110. **Check Point: the password is the answer to a challenge, and a
    test harness must never retry a refused login.** The plugin's Go
    client (`ssh-tool-plugins/checkpoint/internal/snx`, based on snx-rs,
    hence AGPL-3.0 like the plugin; the app stays Apache-2.0 across the
    process boundary, as with OpenConnect's GPL) logs in like the
    Check Point clients do: `UserPass` with the username and an EMPTY
    password, the gateway answers `continue` with a password prompt, and
    the password goes in a `MultiChallange` (their spelling) on that auth
    session; any further factor is the same loop and reaches the app as a
    `response` field. Secrets in CCC messages are XOR-"obfuscated", not
    encrypted. The routed ranges are usually NOT in the tunnel's
    `hello_reply`: the plugin fetches them with `ClientSettings`, and they
    matter beyond Details - `rememberRoutes` / the app proxy decide by
    them which VPN a destination belongs to. The app side reuses
    `loginFiller` (shared with OpenVPN: stored sources once, a refused
    round asked in full, `error: "reconnecting"` refilled) and
    `gatewayTrustPrompt` / `ocSavePins` (shared with OpenConnect). The
    first live test fed an snx-rs config password as is (snx-rs keeps it
    base64) and a driver that answered every refusal with the same values
    sent ~150 wrong logins in 30 s against a production gateway; the
    account survived by luck. Since then the plugin itself gives up after
    three refusals, and any driver against a real gateway answers once and
    sends `cancel` on an `auth` event with `error` set.

111. **WebKitGTK pastes the primary selection on EVERY middle-button
    release, into the FOCUSED element - not the one under the pointer.**
    `EventHandler::handleMouseReleaseEvent` runs `PasteGlobalSelection`
    for the middle button unless `mouseup` was preventDefault-ed;
    preventDefault on `mousedown` or `auxclick` does not stop it. On app
    chrome that is normally harmless (a tab's button is not editable),
    but `closeTab` awaits the SSH disconnect and then `focusActivePane()`
    refocuses the surviving terminal: when a remote disconnect is slow
    enough for that focus to land between the next tab's mousedown and
    mouseup, the selection went straight into the shell (and ran, with a
    trailing newline). Local shells disconnect too fast to show it.
    `middleClickGuard.ts` prevents the default of every middle `mouseup`
    outside a terminal (`.xterm`) or an editable field; a terminal
    prevents its own (`onMiddleMouseUp` in Terminal.svelte) and pastes
    the clipboard itself in Linux mode. Reading the clipboard goes
    through `readClipboard()` (native `ClipboardGetText` first):
    `navigator.clipboard.readText()` never settles on WebKitGTK - no
    value, no error - which had hung the terminal paste (#6) and the
    30 s password auto-clear. Never call it directly. The same goes for
    Ctrl+Shift+V: WebKitGTK binds it to a native paste into the focused
    textarea, and xterm's custom key handler returning false does not
    stop it, so the handler preventDefaults the keydown before it pastes
    itself (without that the clipboard went in twice).

112. **Kafka: every broker connection goes through `sshchan.LazySSH`, and
    its close hook must not call back synchronously.** The Kafka tab
    (`app_kafka.go`, `internal/kafka`) hands franz-go a `kgo.Dialer`; in
    tunnel mode that is `LazySSH.Dial` (`internal/sshchan`, shared with the
    Database tab; the connect is `sshChanConnect` in `app_sshchan.go`), a `direct-tcpip` channel on ONE
    shell-less session the cluster handle owns (not in the pool, no tab,
    like a VNC console). Rules that bit or nearly did:
    - The session's `SetOnClose` hook calls `lazy.Invalidate` in a
      goroutine. The hook runs inside the session's `closedOnce.Do`, and
      `Invalidate` calls `Disconnect`, which enters the same `Once` - a
      direct call deadlocks the close.
    - `LazySSH.Connect` runs on its own context, not the dial's: kgo's dial
      context (20 s) is far shorter than a host-key or password prompt, and
      one dial giving up must not abort the handshake the others wait on.
      A refused channel (`*ssh.OpenChannelError`) is the far side's answer
      and is NOT retried; any other dial error drops the session and dials
      once more on a fresh one - that is how a dropped tunnel heals.
    - TLS is layered in our dialer (`Config.dialer`), never via
      `kgo.DialTLSConfig`, which does not combine with a custom `Dialer`.
      `ServerName` defaults to the ADVERTISED broker host, which is what
      broker certificates carry.
    - `app_sshchan.go` is untagged, so it builds on android: it has its own
      null sink (`sshChanNullSink`); the VNC one lives in a desktop-only file.
    - Writes are refused in the backend (`kafkaWrite` checks the handle's
      `ReadOnly`) - the UI hiding them is not the guard. MCP tools live in
      `app_mcp_kafka.go`, which `app_mcp_instructions_test.go` parses next
      to `app_mcp_desktop.go` (`mcpToolFiles`); a new tool file must be
      added there or the prompt checks silently skip it.
    - Svelte: KafkaPane's loaders read state they also write (`topics`,
      `loading`). Called straight from an `$effect` they re-trigger it
      forever - the first build flooded the backend with `KafkaTopics`
      until the browser ran out of sockets and the host-key answer never
      got through. Effects that call a loader wrap it in `untrack`.
    - Topic tabs: a consumer must not live in a component. `PaneNode`
      remounts `KafkaPane` on a split, a tab move, a detach and a reload,
      so the consumer, its preview mirror, the form and the picked record
      live in `TopicState` (`kafkaTopicState.svelte.ts`, registry
      `kafkaTabs.topicStates`), which polls on its own timer (400 ms on
      screen, 2 s hidden). Only `releaseTopic` (tab closed) stops the
      backend consumer; `kafkaTabs.forget` (session ended, or the pane
      left this window: `KafkaPane.onDestroy` checks 2 s later with
      `findTabForSession`) only lets go locally. A window that did not
      open the tab (detach, redock, reload - `openTopics[sid]` undefined)
      calls `adoptTabState`: the backend keeps the open topic list
      (`KafkaSetOpenTopics`) and its consumers with their requests
      (`KafkaGetTabState`). The pane pushes its list only once it has one,
      or an empty list would wipe the one being adopted. Main-window
      reload recovery and `reconstructTabFromPayload` add the Kafka
      sessions from `KafkaList` (they used to recover SSH and local shells
      only, leaving the handle and its consumers running with no tab).
    - A topic can be open in several tabs, so tabs are keyed, not named
      by topic: the topic for the first, `topic#2`, `topic#3`... for more
      (`tabTopic`, `nextTabKey`; `#` is not legal in a topic name, so a
      plain topic stays a valid key in saved sessions and the backend's
      list). `TopicState`, `listening` and the badges go by key; the list
      sums a topic's tabs. A consumer carries its key in
      `ConsumeRequest.Tab` (not read by the consumer) so `adoptTabState`
      puts it back in its own tab: by topic alone, the second consumer
      would land in the first tab and be stopped as a duplicate.
    - A hidden list reports `clientHeight` 0 and loses its scroll
      position: `onScroll` ignores that, and an `$effect` on `active`
      restores `TopicState.scroll`.
    - The topic list is always fetched with internal topics and filtered
      in the UI, so a tab on `__consumer_offsets` does not look deleted
      when the checkbox is off. A tab whose topic is gone closes only if
      it has no consumer (deleted elsewhere while listening: keep what was
      read).
    - `Cluster.rebalanceLocked` divides `ClusterBufferBudget` among the
      consumers in `c.consumers`: every consumer holding a buffer, running
      or finished, until `Consumer.Release` (`KafkaConsumeStop`). Removing
      a consumer when it merely finished let five sequential "from the
      beginning" reads hold 256 MiB each. Lock order is `c.mu` then
      `k.mu`; `finish` must never take them the other way round.
    - The backend filter (`containsFold`) searches ASCII needles without
      copying the payload; a lower-case copy of every record value on a
      heavy topic was the cost. Non-ASCII needles fall back to
      `strings.ToLower`.
    - A backend filter makes `Received` mean "kept" and `Scanned` "read";
      `Limit` and the sequence numbers follow `Received`. The UI's
      catch-up test (`seq >= received`) relies on that.
    - `kfake` (tests) keeps listing a topic that had a partition
      reassignment after it is deleted, and reports log dirs with size 0.
113. **A native tray checkbox flips its own tick on click.** The OS
    toggles the item before our handler runs, so when the action fails
    (a VPN login cancelled, a tunnel that will not start) the state we
    read back is unchanged while the menu shows the opposite. A rebuild
    gated on "did the state change" never fires and the wrong tick
    stays. `trayController.begin` forces a rebuild before and after
    every tray action. Rebuild by building a new `Menu` and calling
    `SystemTray.SetMenu` - every platform implements that as a full
    rebuild (Linux re-exports the dbusmenu tree); editing the live menu
    in place is not reliably reflected. Before Wails beta.30 a
    right-click on Windows never opened the tray menu at all
    (`WM_CONTEXTMENU`), which with close-to-tray left no way to quit.

114. **Wails calls `ShouldQuit` many times while it shuts down.** The
    first call that returns true starts the shutdown, and later quit
    attempts ask again. Teardown in there must run once (`quitDone` in
    `quitSteps`): a second pass ran `closeSessionsOnQuit` against the
    store it had already closed (`sql: database is closed` audit
    errors). Anything on the quit path that talks to the network gets a
    deadline - presence release waited 11 s for the sync storage and
    was the whole slow quit; it now gives up after `presenceQuitWait`
    and leaves the record to go stale.

115. **A Svelte 5 `$effect` that reads an array field does not see
    `push()`.** `void paneTabs.tabs` tracks the `tabs` property, not the
    array's contents; tabs and sessions are added with `push`, so the
    last-session snapshot was saved only when something later replaced
    an array, and the newest tabs were missing on restore. Make the
    effect depend on what it actually uses - here the serialized
    snapshot itself (`lastSession.snapshot()`), compared against the
    last write so an unchanged set is not written again.

116. **Database tab: the traps of running SQL through an SSH channel.**
    The tab (`app_db.go`, `internal/dbx`) dials every connection through
    `Config.Dial` (`sshchan.LazySSH` or `viaDial`). Things that bit:
    - pgx sends a cancel request to the connection's `RemoteAddr()`. An
      SSH channel reports `0.0.0.0:0` there, so Stop silently did nothing
      until the dialed conn was wrapped (`addrConn`) to report the address
      it was opened to. pgconn's `LookupFunc` is a pass-through: the host
      name must reach the far side unresolved.
    - pgx's default context handling closes the connection on a cancelled
      context; `CancelRequestContextWatcherHandler` keeps the session (its
      temp tables, its transaction). go-sql-driver/mysql has no such mode -
      a cancelled context drops the connection - so MySQL runs are not
      tied to the caller's context and Stop sends `KILL QUERY <id>` from
      the pool.
    - A read cut at the row limit is stopped on the server (cancel / KILL
      QUERY), but not a write that returns rows (`DELETE ... RETURNING`
      would roll back), and on Postgres not a read inside the user's own
      transaction (a cancelled statement aborts it): those are drained.
    - Postgres sessions run with `QueryExecModeExec`: text results (exact
      numerics), one statement per call, and no statement cache that DDL
      in the same session would invalidate.
    - Read-only cannot rest on the transaction alone: MySQL DDL commits
      implicitly and leaves a READ ONLY transaction. `CheckReadOnly`
      allows only read keywords, plus a refusal of `INTO OUTFILE`. The
      LLM's `db_query` forces these guards on a writable handle
      (`RunOptions.ReadOnly`), and `db_execute` refuses transaction
      control - its session is shared with the read-only runs, which
      would end a transaction left open there.
    - Svelte: a query tab's run state (`dbTabs.runs`) must not be created
      inside a `$derived` or template (`state_unsafe_mutation`) - read it
      with `peek`, create it with `run` from a handler. And
      `this.runs[k] ??= {...}` yields the raw object, not the state proxy
      the store keeps: writes to it never show (a finished run stayed
      "Running..."). Assign, then read back through the store.
    - The tree's right-click menu exists twice: `TreeNode` for connections
      in folders, `Sidebar` for the root level. Service items come from
      `connectionActions.serviceMenuItems` so the two cannot drift again.
    - MySQL comment rules differ: `--` is a comment only before
      whitespace (`--1` is minus minus one) and `/*! ... */` is executable
      code. The splitter / `codeOnly` follow them; treating either as a
      comment hid `INTO OUTFILE` from the read-only check.
    - A MySQL query tab holds its connection for its whole life, so it
      gets its own one-connection `sql.DB` from the connector: on the
      tree's small pool a few tabs starved the tree, browsing and the
      `KILL QUERY` that Stop sends. A run whose context ended before it
      started returns at once, and a kill in flight is awaited before the
      connection is reused, or it stops the next statement.
    - A modal opened from a `<select>`'s change event ("+ New login...")
      must not close on an outside click: the click that picked the option
      lands right after the change, outside the modal, and cancels it
      (`LoginModal` has no `clickOutside`).

117. **"Sensitive" is an inherited setting - never read it off the row.**
   Since schema v28 it lives in `overrides_json` / folder settings and
   resolves like the rest (`resolver.ResolveWith(...).Sensitive`;
   `connSensitive`, `folderSensitive`, `a.isSensitive` in app_mcp.go). The
   old `connections.sensitive` column is dead (always 0) and is no longer
   on `store.Connection`, so a check that reads the row misses every host
   covered by a folder. Two consequences for LLM (MCP) code: a dynamic
   inventory host is sensitive when its folder is (the listing and
   `sensitiveState` resolve the synthetic connection), and changing a
   folder's settings or name reaches every host under it, so the plan tools
   refuse a folder that is sensitive or holds anything sensitive
   (`folderTouchesSensitive`), at staging and again at commit.

118. **Rows under a connection (databases, bookmarks) select the connection.**
   A click on a database or bookmark row calls `selection.selectConnection`
   and records the row separately (`dbTabs.treeSelected`,
   `treeBookmarks.selected`); the connection row is only drawn unselected.
   Anything keyed off the selection - Delete, F2, bulk actions - therefore
   sees the connection and must first check `dbTreeSelectedUnder(connId)` /
   `treeBookmarks.selectedUnder(connId)`, or it acts on the whole host (Delete
   offered to delete the connection). Removing the connection's own database
   is `App.DbRemove(conn, "")`: it only hides it while listed databases take
   their defaults from it.

119. **Never transform the terminal screen on Chromium.** `snapScreen()` in
   `Terminal.svelte` nudges `.xterm-screen` onto whole device pixels, which
   WebKitGTK needs (stale cursor line at fractional positions). It used a
   `transform: translate(...)`, and a transform puts the screen on its own
   compositing layer: on WebView2 Chromium drops ClearType there and the
   DOM renderer's text turns soft; on WebKitGTK the DOM renderer's glyphs
   were clipped at the layer's tile edges ("root" as "roct", the same
   columns cut on every row). Whether it happens depends on the layout
   above the terminal, so two machines with the same monitor and scaling
   can differ. The snap is now a relative left/top offset (`.xterm-screen`
   is position: relative already), which creates no layer, and it is still
   skipped when the user agent has `Chrome/`.

120. **ClickHouse over HTTP: settings, sessions and stopping a query.**
   (`internal/dbx/clickhouse.go`) A login whose profile has `readonly = 1`
   refuses every setting in the request, `readonly` itself included ("Cannot
   modify ... in readonly mode"), so the engine learns the login's level once
   (`getSetting('readonly')`) and sends `readonly=2` only when it is 0. URL
   settings do not persist in an HTTP session; `USE` does, but the
   `database` parameter overrides it per request, so the session follows a
   `USE` by reading `currentDatabase()` back. Closing the request does not
   stop a query that has not sent rows yet (an aggregation), and that query
   keeps the session locked (`SESSION_IS_LOCKED`) until it ends: Stop, a
   caller's context ending and the row bound all send `KILL QUERY` by
   `query_id`, and the next run waits out a lock for a few seconds. An error
   after the result started arrives in the body after a `__exception__`
   line (older servers: a bare `Code: N. DB::Exception` line). POSTs are
   not retried by net/http, so the idle timeout stays under the server's
   10 s keep-alive.

121. **OpenSearch / Elasticsearch: scripts, SQL paging and read-only.**
   (`internal/dbx/opensearch.go`, `opensearch_stmt.go`) A script mixes
   console blocks and SQL, so `Split` cannot cut on semicolons: a block
   starts at a line that is a method and exactly one path (`DELETE FROM t`
   is SQL), and ends at the next such line or at a line starting with a
   word a JSON body cannot hold. `"""` strings span lines; a JSON string
   never does. OpenSearch's SQL plugin pages (`fetch_size` + cursor) only
   simple SELECTs: an aggregation asked for a page fails with a 500
   ("invalid value operation on MISSING_VALUE"), so a failed paged SELECT
   is asked again without `fetch_size`, and an unpaged answer is capped by
   `plugins.query.size_limit` (200), reported as truncated when `total` is
   larger. Elasticsearch pages everything. Neither has a read-only session:
   `osRESTRead` (GET / HEAD, POST only to search endpoints, the body's SQL
   checked) is the only guard, so a cluster role is the real one. The tree
   has one database, the cluster; a database name inherited from a folder
   is dropped for this engine (`app_db.go`).

122. **Redis: our own RESP2 client, and Stop must close.**
   (`internal/dbx/redis*.go`) An SSH channel (`sshchan`) ignores
   `SetDeadline`, so breaking off a read (Stop on `BLPOP`, a caller's
   context) closes the connection; a session then dials again on its next
   run and re-sends AUTH and the `SELECT` it had. Never send `HELLO 3`:
   the reader is RESP2 only, and `MONITOR` / `SUBSCRIBE` / `CLIENT REPLY`
   would leave a tab reading replies that never match its commands
   (`rdRefuse`). Command flags cannot drive read-only: `CONFIG|SET` has no
   `write` flag, so the allowlist (`rdReadArgs`) names subcommands. The
   test DB numbers (3, 4) are flushed by the integration test.

123. **A popover's key handler needs focus.** (`ContextMenu.svelte`) An
   `onkeydown` on an element that never gets focus never fires: the
   context menu's Esc did nothing for a long time, because focus stayed on
   the button or terminal that opened it. The menu focuses itself on open
   and hands focus back on close, unless the picked item moved it (a
   dialog, a new tab). A global window listener would also catch Esc meant
   for a terminal.

124. **`ClientConfig.Timeout` does not cover `ssh.NewClientConn`.**
   (`internal/ssh/session.go` `boundedHandshake`, `internal/syncer/sftp.go`)
   The timeout only bounds the dial inside `ssh.Dial`; a handshake on our
   own conn has no limit, so a host that accepts TCP and stalls hangs the
   connect. The bound is a timer that closes the conn, not a read
   deadline: a jump hop's conn is an SSH channel, which has no deadlines,
   and the bastion-to-target leg is where an MTU problem stalls. It stops
   at the host-key callback (trust dialog and login prompts wait for the
   user); the non-interactive paths (`dialChain`, sync) switch to an
   auth budget there instead. Bytes read before the stall separate a
   handshake that stalled midway (`HandshakeStallError`, which may be an
   MTU black hole and is reported as a hint, not a verdict) from a server
   that never spoke.

125. **One-slot reply channels need a non-blocking send.** (approvals,
   auth / host-key prompts, share approvals, plugin stdin readers) The
   waiter reads once; a second answer (double click, two windows, a reply
   racing the timeout) blocks its sender for good, an IPC goroutine or a
   plugin's stdin reader. Send with `select { case ch <- v: default: }`
   and store any side data (facts host picks) in the same critical
   section, only when the send wins.

126. **Sensitivity lives in the overrides, not in `connections.sensitive`.**
   (`internal/store`, MCP) Since migration 28 the column is always 0; the
   flag is `overrides_json.sensitive` and can come from a folder. Anything
   that hides sensitive rows from the LLM has to resolve it
   (`resolver.ResolveWith`, `App.mcpSensitiveIDs`), and fail closed when
   it cannot.

127. **Never hold a manager's global lock across a network call or KDF.**
   (tunnelhelper, Bitwarden, KeePass, jump pool) A spawn that waits for a
   typed one-time code, a sync, a WebDAV / SFTP fetch or a bastion
   handshake held the one lock and stalled every other profile, status
   read, Stop and the vault lock. Serialise per key (an in-flight entry
   or a per-id mutex) and count invalidations (a Forget, a deleted cache)
   with a generation, global for Forget and per id for one cache, so a
   result that straddled one is thrown away instead of stored.

128. **A connect's in-flight state lives in `connectionActions`, not in a
   component.** (`connectionActions.svelte.ts` `trackConnect`) Connects
   start from the tree, Enter, bulk connect, the detail pane and the
   tunnels panel, while one detail pane is mounted. Any new connect path
   has to call `trackConnect` (and the returned release in a `finally`),
   or the Connect button and tree row show nothing. Entries are counted
   per id (two attempts can overlap), and queued bulk hosts are cancelled
   per batch by queue membership, never through a shared set keyed by id.
   Backend stages reach code below `Connect` through the context
   (`sshlayer.WithProgress` / `ReportProgress`), which is why
   `FirstHopDialerHook` takes the connect's ctx.

129. **A store loaded once must also reload on `profile_reloaded`.**
   (`App.svelte`) A live sync pull rewrites the database under a running
   app and emits `profile_reloaded`; only the stores listed there
   refresh. The network profiles store was missing, so pulled profiles
   stayed hidden until a restart. A new store that caches a table loads
   it there too. A component that keeps its own copy (the home pane's
   facts runs and report settings) listens for the event itself, and
   reads around a store cache the pull leaves stale (`fleet`'s report
   settings).

130. **Recency is machine-local; `connections.last_used_at` is dead.**
   (`local_state.go`, `stores.svelte.ts`) Since recents moved to
   `touchRecent` (a write to store.db dirtied sync on every connect), the
   column is never written; it is only merged in for pre-split data.
   Read recency through `ConnectionsRecentTimes` / `tree.lastUsed()`, and
   record a connect with `touchRecent`, never `TouchLastUsed`. The
   frontend sorted on the column for months and Quick access went empty.

131. **The home pane stays mounted, and vault state starts "unlocked".**
   (`HomePane.svelte`, `vaultState.svelte.ts`) The detail pane is not
   unmounted while Settings is open, so state read once at mount (sync,
   backup) goes stale after a change there. `vaultState.status` is
   "unlocked" until the first poll (`loading` true), so reading a secret's
   presence then (the sync passphrase is in the vault) can see none and
   never retry. Gate on `!vaultState.loading`, and re-read when
   `view.tab` comes back to the view. Overlapping loads (mount, events,
   pulls) keep only the newest answer: a sequence number per loader.

132. **go-ora over an SSH channel: deadlines, breaks, OUT strings.**
   (`internal/dbx/oracle.go`) go-ora gives up a connection whose
   `SetDeadline` fails, and an SSH channel refuses every deadline: the
   dialed conn is wrapped (`noDeadlineConn`) to ignore them. Cancel is a
   break sent in band (no TCP urgent data through a tunnel): a query
   stops, a `DBMS_SESSION.SLEEP` runs to its end - test Stop with a heavy
   query, not a sleep. An OUT string bind needs `go_ora.Out{Size: n}`;
   `sql.Out` binds it zero-sized and `DBMS_OUTPUT.GET_LINE` fails
   silently. Sessions autocommit (go-ora commits DML outside a `Tx`), so a
   read-only run goes through `BeginTx` + `SET TRANSACTION READ ONLY`.

133. **SQL Server: `encrypt=false` still checks the certificate, and T-SQL
   needs no semicolon.** (`internal/dbx/mssql.go`, `stmt.go`) go-mssqldb
   encrypts the login under `encrypt=false` and verifies the server
   certificate for it: without `TrustServerCertificate=true` a
   self-signed server fails with "certificate is not valid for any
   names". T-SQL runs `SELECT 1 DELETE FROM t` as two statements, so the
   lead keyword says nothing: read-only refuses any of `msWriteWords` in
   the code, and there is no read-only transaction behind it. A cancelled
   batch ends without an error of its own - `msRead` reports the context's.

134. **App.svelte runs in every window; a detached window has no tree and
   no Settings.** (`App.svelte`, `stores.svelte.ts`, `DetachedWindow.svelte`)
   Top-level effects in App.svelte run in detached windows too:
   `SetWindowTitle` always targets the MAIN window, so a detached window
   titled the main one until it got `SetDetachedWindowTitle`. View
   requests that need the main window (`view.reveal`,
   `setTabSettingsSection`, `openNetworkProfile`) are routed in the store
   (`inDetachedWindow` -> `RevealInMainWindow` -> `reveal_in_tree`) -
   call the store, not a window-specific API, from components. Detect a
   detached window from the query AND the hash (WebView2 may keep only
   the hash). A detached window loads its own stores: the tree, and the
   workspace list (a tab carries only `workspaceId`; without the list the
   frame and its save / close vanish).

135. **Detached windows' share of the last session ends at quit.**
   (`detached_session.go`, `DetachedWindow.svelte`, `detachTabs.ts`) Each
   detached window saves its tabs on every change (no debounce, one save
   in flight, newest wins); the backend drops a window closed by hand,
   redocked or emptied, and keeps it when `appClosing` / `quitConfirmed` /
   `quitDone` is set - after which it ignores saves, because by then they
   describe tabs being torn down. A new quit path must set `appClosing`
   before windows close, or detached windows are forgotten.
   `detachTabsToWindow` removes the source tabs only after the new window
   opened.

136. **A GitLab runner's jobs cannot join the gateway's network.**
   (`app_cirunner.go`) `network_mode = "container:<gateway>"` fails every
   job with "conflicting options: hostname and the network mode": the
   docker executor always sets a hostname (`Docker.Hostname`, else the
   project's unique name), and Docker refuses one on a container that
   joins another's network. So the jobs get their own network
   (`sshtool-ci`, created with `com.docker.network.bridge.inhibit_ipv4`,
   so the host bridge takes no address) and the gateway takes the
   network's gateway address on top of its own (the subnet's last
   address), with `ip_forward` and a MASQUERADE for what is not for the
   VPNs. A job's default route then leads to the gateway; extra_hosts and
   services work as on any network. The subnet must be given explicitly
   (`--subnet`, picked from 172.30.0.0/15 clear of the VPN routes):
   Docker Desktop refuses a fixed container address (`network connect
   --ip`) on a network whose subnet Docker chose ("user specified IP
   address is supported only when connecting to networks with user
   configured subnets"), while Docker Engine 29 on Linux allowed it. The plain "Copy gateway command"
   recipe (`--network container:sshtool-gw`) still suits other
   containers, not a runner. A job-like `docker run` is not a test of
   this: only a real pipeline creates the containers the way the runner
   does.

137. **The jobs' network cannot reach a port published on the same
   Docker host.** With `bridge-nf-call-iptables=1` the frames a job sends
   to its gateway pass the host's iptables while being bridged, and
   Docker's port-mapping DNAT (and its raw-table guard for container
   addresses) takes a packet for `<bridge ip>:<published port>` or a
   container's own address. Nothing arrives at the gateway; the job times
   out. A GitLab or cache elsewhere (LAN, internet) goes through the
   gateway's MASQUERADE and works. A lab GitLab in a container on the same
   host needs `GIT_STRATEGY: none` or a second network for the test.

138. **A first hop in auto mode spends the connect deadline before the
   tunnel dial.** (`app_network.go`) The direct probe (up to 3 s) and the
   tunnel start run inside the per-hop deadline (`firstHopDial`,
   `DialVia` defaults to 10 s, the user's connect timeout may be 5 s), so
   the dial through a just-started tunnel - a DNS lookup inside it
   first, for a name - could start with nothing left and fail in the
   same microsecond ("write udp ... i/o timeout"). `withDialFloor` gives
   that dial at least `tunnelDialFloor`; it watches the connect's own
   context (`sshlayer.ConnectCtxKey`, set by `firstHopDial`), because the
   hop context's error stays DeadlineExceeded and would hide a later
   Cancel.

139. **The app proxy must dial what it allowed.** (`app_sharedproxy.go`,
   `serveSOCKS`) A destination is decided by its address; a name only the
   local resolver knows is decided by its local address, so that address
   is what gets dialed (`sharedPick` returns the dial host). Passing the
   name on lets a bastion's direct-tcpip or a VPN's DNS resolve it to a
   host nobody allowed. Only a connection's own name (the names map) goes
   on as a name.

140. **The CI runner is per machine, and its secrets follow the runner.**
   (`app_cirunner.go`) The setting is in local state (`ci_runner`, also in
   the mirror's machine-local list), vault keys carry the machine id
   (`ci_runner:<machine>:token:<runner id>`), and each `[[runners]]` block
   carries `ssh_tool_key` (taken out of the config the runner gets). Keys
   by index or without a machine id are from earlier versions. Keys
   without a machine id are copied and kept (another machine may still
   own them); index keys go only to the same runner at the same place
   (same url and name) and are deleted once that save is through. Every vault write of a save goes through
   `ciVaultJournal`, rolled back when the save fails; `CIRunnerSet` is
   serialized.

141. **Navigation goes through the unsaved-edit guard.**
   (`frontend/src/lib/unsaved.svelte.ts`) An editor with a draft registers
   a source (dirty, save -> bool, discard, scope) while mounted; whatever
   moves away from it awaits `confirmLeave(scopes)` first. Every
   `SelectionStore` mutator goes through `held()`, so a new way of
   changing the selection is covered for free; `select()` resolves false
   on Stay, so a caller that does more than select (a row highlight, a
   double-click connect, a context menu on the selection) awaits it. Code
   that deletes selected items reloads and then calls
   `selection.dropMissing()`, which drops whatever no longer exists
   (cascades included) without a prompt: those drafts have nothing to
   save into. Scopes matter: Settings stays mounted
   behind the other views, so its forms register `"settings"` and only
   their own navigation asks; a sub-form inside one editor tab (the
   forward form) is `"tab"`. A draft `$effect` that re-reads the stored
   item must keep the draft on a reload of the same item while it is dirty
   (`tree.load()` hands in new objects), or a sync / refresh wipes it.
   Tri-state switches ("" / on / off) flip through `flipTri` so on-off
   lands back on inherit instead of an explicit copy of it.
   A save in flight is its own state: sources report `busy()` (the form
   is locked, Discard is off, `confirmLeave` and `held()` wait), because
   the form can look clean while the save reloads. The editor draft
   effects ignore reloads while their item saves and reconcile once
   afterwards (`draftReconcile`): against the sent draft on success, the
   pre-save values on failure. Async loads that overlap (Sync config,
   proxy forms, `networkProfiles.load`) take a generation and only the
   newest answer applies; a write's result goes onto the current form
   object, not one captured before the await. The unsaved prompt is
   `modal` (no outside click) and its acting buttons arm only after real
   pointer movement, a key, or a deliberate touch press, so the
   double-click that opened it cannot answer it.

142. **An unset field in a snapshot-compared form looks like an edit.**
   (`Settings.svelte`, `npCfgSnap`) The backend drops empty fields
   (`omitempty`), so a stored config arrives without `no_udp: false`,
   `auth_group: ""` and the like. Svelte 5's `bind:checked` / `bind:value`
   write what the control shows into an `undefined` field when it
   renders, so a JSON snapshot taken before the render differs from one
   taken after: "unsaved changes" with nothing edited. Compare such
   objects through a normaliser (unset, false, "" and [] as one value,
   keys sorted), or give the empty template every bound field.

143. **Db2 goes through a vendored go-db2 and a loopback bridge.**
   (`internal/dbx/db2.go`, `third_party/go-db2/PATCHES.md`) go-db2 dials
   TCP itself and takes no dialer: `db2Connector` opens the upstream with
   `Config.Dial` first, then a listener on `127.0.0.1:0` that accepts one
   connection and pipes it; the pipe must run while the driver connects
   (its handshake goes over it). TLS keeps the real `ServerName`. go-db2
   also reads a whole result before the first row, so `db2Limit` adds
   `FETCH FIRST n+1` at the top level (`db2TopLevel`: a subquery's own
   bound does not count). The affected-row count is right only with the
   vendored copy (upstream reads SQLERRD1 and turns 0 into 1): bumping
   go-db2 means re-applying the patch or dropping the vendor once
   upstream has it. A cancelled statement leaves the go-db2 connection
   broken; `db2Session` reopens on the next run.

144. **A pane unmounts when its tab moves windows.** (`VncPane.svelte`,
   `tabTransfer.ts`) Detach, redock and Send to window all unmount the
   pane in the old window. Teardown that ends a backend session belongs
   in `endSession` (closing the tab) and `endDetachedSession` (closing a
   detached window), never in a pane's `onDestroy`: the VNC console was
   closed there and every move killed it. The receiving window must also
   know every session the tab shows (`reconstructTabFromPayload`
   hydrates SSH, local, VNC, Kafka, Database); a drag redock is strict
   and confirms with `WindowTabDragDone` only after the rebuild.

145. **`--wails-draggable` inherits.** (`App.svelte`, `DetachedWindow.svelte`,
   compact title bar) It is a CSS custom property, so every child of a
   drag-region bar is draggable too and a click on a tab would start a
   window move. Interactive children opt out with `no-drag`; a new kind
   of control in the bar needs adding to that selector.

146. **A modal's backdrop covers the compact title bar.** (`titlebarLift.ts`)
   Without the lift the window cannot be moved or snapped while a modal
   is open. Modals have no common hook, so the lift detects cover with
   `elementsFromPoint` at the top centre, re-checked from a
   MutationObserver (runs before paint; a timer showed one dimmed frame).
   A full-height fixed element that is not a modal would lift the bar
   too; keep such things below the band or `pointer-events: none`.

147. **Maximised frameless window keeps the old screen's size after a
   display change.** (`app_window_refit.go`, Windows) Wails sizes the
   client area of a maximised frameless window from its cached screen
   list, which the display change can refresh too late (KVM switch,
   dock). The window rect is right and only the WebView is short, so a
   size check misses it; the fix re-maximises every maximised window
   after the display messages settle.

148. **A proxy-started VPN login must not be retried by the next client.** (`app_loginhold.go`, `tunnelhelper.LoginError`) Concurrent proxy dials share one start, but sequential ones do not: a login that fails (an unanswered Duo push, a prompt that times out after 2 min) ends the helper, and the client's next retry spawns a fresh one that logs in again from the vault, one push per retry cycle. A start that failed after the helper sent an `auth` event is a `LoginError`; only the proxies hold on it, and any successful `ensureTunnel` lifts the hold. A plugin's own reconnect after a lost session does not re-login (measured with ocserv); the resume happens on the next start, through the same path.

149. **go-db2 encodes a string bind wrongly for an INTEGER marker.** (`internal/dbx/db2.go`, BrowseWhere) An untyped `?` compared with an INTEGER column is described by the server as INTEGER, and the driver then sends the Go string so that `ID = ?` with `"2"` silently matches nothing (no error). The filter types its markers `CAST(? AS VARCHAR(32672))` (the longest VARCHAR, so no key is cut): the server converts the text and the column side stays bare, so its index still applies. Any future bind of a string against a numeric Db2 column needs the same. A `[]byte` bind breaks the conversation outright (SQLCODE -30020), so a binary key goes as hex text through `HEXTORAW(CAST(? AS VARCHAR(...)))`.

150. **A Svelte 5 `$effect` that reads the state it writes loops.** (`DbSessionsTab.svelte`, `DbFilterBar.svelte`) An effect that calls a loader which checks `if (loading) return` subscribes to `loading`, so every finished load runs it again (Sessions reloaded nonstop and lost the picked row); an effect that resets a form from props but reads the form's own rows to pick a default re-runs on every edit and throws the edit away. Load once with `onMount`, and read anything but the trigger inside `untrack`.

151. **A database pool reconnects silently, so nothing notices a dead server.** (`app_db_alive.go`, `DbPane.svelte`, `TreeDbRows.svelte`) pgx and database/sql open a new connection on the next call and an idle pool never fails, so a tab that loaded once stayed "connected" after its server stopped while the SSH session stayed up. `dbWatch` runs `Handle.Ping` (`SELECT 1` per engine, `ping.go`; a bare `database/sql` Ping only opens a connection for drivers without a pinger, so it would not notice) every 20 s and emits `db_alive` with the handle id on a change, to every window. DbPane maps it to the tab status (a failure that arrives during a load wins over the load's success), and the tree's database row is green only for a status of `connected`; a tab in another window has no status there, so `dbTabs.watchAlive` keeps each handle's `down` current from the same event. The ping keeps the SSH session and the server login in use while the tab is open.

152. **A helper's info event: a routes field means the whole tunnel.** (`app_localproxy.go` rememberGateway, `app_network.go` carryIdleStop, ssh-tool-plugins PROTOCOL.md) What a plugin reports is remembered in the profile's config_json (`last_routes`, `last_domains`, `last_search_domains`) so the app proxy can route while the tunnel is down. A report that carries a `routes` field, an empty list or a default route alone included, is the whole description: lists it does not carry are cleared. A report without the field is partial and changes only what it carries, so helpers that never send routes keep working. Judge completeness on the field as sent, before the default route is filtered out of the stored routes, or a full-tunnel VPN keeps stale domains. Any new learned key must also be added to `carryIdleStop`, or editing the profile drops it until the next connect.
153. **App proxy names: only a configured domain sends a name on unresolved.** (`app_sharedproxy.go` sharedPickHosts, `normalizeDomain`) The order is: a connection's own name, a name in a profile's DNS domain (dialled as the name, resolved by the VPN's DNS), the local resolver and the networks, last a short name tried in search domains. A name goes to the far side unresolved only when its domain was reported by the gateway or added by hand; everything else is decided by address, so the proxy is never a way out. Read a host with a trailing dot as an address first (`ParseAddr(TrimSuffix(h, "."))`) and key connection names through `hostKey`, or `192.0.2.1.` slips through the name path; `normalizeDomain` refuses a domain whose last label is numeric for the same reason. Between profiles, a hand-added domain beats a gateway one whatever the lengths (`sharedByDomain` filters to hand-added matches first, then longest suffix, then priority / tunnel up / name); a domain both reported and added by hand counts as hand-added (`profileDomains` drops it from the gateway map). Single labels (`lan`, `corp`) stay allowed: they cannot be told from `com` without a public suffix list. `domainClashes` lists each contested domain once with every claim and the winner from the same `domainCandidates` rule (pairwise lines contradicted each other with three profiles). Tests swap `sharedLookup` for the local resolver, and settle ties by priority: the next tie-breaker, `tunnelStatus`, needs the WireGuard manager a unit test does not have.
154. **Result grid keys come from the focused cell, not the scroller.** (`DbResultGrid.svelte`) Cells are `tabindex="-1"`, so a click focuses the cell and keydown targets it; a guard that accepts only events whose target is the scroller drops Ctrl+C, arrows, Enter and F2 after a plain click. Skip only events from an input, textarea or button inside the grid. A test that focuses the scroller (through the inline editor, say) hides the bug. Selected rows are handed to the parent as the page's own row arrays, and DbTableTab finds their edits by `page.rows.indexOf(row)`: Svelte state proxies compare equal there, a copied row would not.
155. **Read-only guards read text the server (or a proxy) reads differently.** (`internal/dbx/opensearch_stmt.go`, `stmt.go`, `redis_stmt.go`) OpenSearch `endpoint()` takes the path as written, so for a POST (where the endpoint decides) `osPathOdd` refuses anything a normalising proxy could turn into another endpoint: `.` / `..` segments, `;` (servlet path params), empty segments, backslashes, encoded slashes outside a date-math `<...>` name, invalid UTF-8, and encoded or non-ASCII characters past the first `_` segment, decoding up to four times. Keep it off GET: a GET reads whatever its path says, and date-math names and ids need `%2F` / `%25`. `codeOnly` blanks quoted identifiers, so a keyword written as one needs its own look: Oracle / Db2 `seq."NEXTVAL"` (`quotedMember`, only after a dot) and PostgreSQL `EXPLAIN ("analyze")` / `U&"..."` (`explainQuotedOption` refuses any quoted name in the option list); PostgreSQL takes `ANALYSE` too. Redis `CONFIG GET` patterns are checked with `path.Match`, which never matches a reversed range that Redis swaps (`[z-a]`), so any pattern with `[` is refused. SQL Server words added to `msWriteWords` must be reserved words, or a column of that name is refused. After changing a guard, probe it with a throwaway test that prints `CheckReadOnly` for a list of bypass candidates.
156. **Settings layout: the generic `label` is a column, and plain buttons are never classless.** (`Settings.svelte`, `style.css`) Settings styles every `label` as `display: flex; flex-direction: column`, so a label meant as a row (option cards in `fieldset.modes` / `.check-cards`, `.num` label-then-field rows) must set `flex-direction: row` itself; a rule that sets only `display: flex` silently inherits the column (the radio sat on its own line above the title for months). Svelte adds its scoped `svelte-xxxx` class to every element a component styles, so `button:not([class])` matches nothing; a plain button is `button[class^="svelte-"]:not([class*=" "])`. Font sizes go through the `--fs-*` tokens and corner radii through `--r-*` (style.css): a new rem value outside the scale brings back the 41-size mix the tokens replaced. Check a layout change at UI font size 11, 13 and 18 (clipped text, rows whose children's centres differ by more than 3px).
157. **WireGuard DNS line: addresses and search domains, resolv.conf rules.** (`internal/wg/profile.go` ParseConf, `manager.go` DialContext, `app_localproxy.go` wgConfigSearch) wg-quick's `DNS =` mixes resolvers and search domains; decide by shape as wg-quick does (digits and dots, or a colon, is an address), not by whether `ParseAddr` succeeds, or a mistyped `10.0.0.300` silently becomes a search domain and the profile loses its resolver. A short name moves on to the next search domain only on a `*net.DNSError` with `IsNotFound`: on any other error it stops: a refused port means the name resolved, and a timeout or server failure proves nothing either way, but moving on could reach a same-named host in another domain, so it is not done on a guess. The config's search domains count as added by hand in the app proxy and are dropped when the line has no resolver.
158. **Kafka end offsets are not records.** (`internal/kafka/consume.go` run, gather) The end offset a partition has at start can sit just past a transaction commit or abort marker, which a consumer is never handed, and a compacted partition has holes: never wait for the record at `end-1`. Count a partition as read on any record at or past `end-1`, and run the idle fallback on progress only (a record still below an end still awaited): records from other partitions, or new ones past the end on a busy topic, reset any idle clock that counts every record, and the wait then never ends. "The last N" is the last N offsets, so it can hold fewer than N records. The newest pick holds nothing past the ends: a partition is paused (`PauseFetchPartitions`) when it reaches its end, the empty ones from the start, and after the flush the ones whose poll returned records past the end are set back with `SetOffsets` (valid only for partitions a poll has returned) and all are resumed; a paused partition's buffered fetch is dropped without moving its cursor. A queue of records past the ends took six review rounds of bounds, limit and eviction cases before it was replaced by this. Test with `kgo.TransactionalID` against kfake: a committed transaction leaves the marker at the end.
159. **Audit rows: time is in seconds, so identical events are real.** (`internal/store/db.go` migrateAuditRows) `AppendAudit` stores `time.Now().Unix()`, so two events with the same action, target and metadata in one second are equal in every column but the id. Moving rows from `store.db` into `audit.db` must count them (group by the columns, add only as many copies as `audit.db` lacks), not test "exists": a NOT EXISTS check keeps one of two identical events, and the delete afterwards drops both. Counting also makes a run cut short between the `audit.db` commit and the `store.db` delete safe to repeat, and keeps an old backup restored on the same machine (its rows already moved at the split) from doubling them. The two files cannot share one transaction in WAL mode. Do not gate the move on an empty `audit.db`: a restored pre-split backup then leaves its rows in `store.db`, outside the audit view and Purge, and they travel with backups and sync.
160. **A dial nobody watches must carry `withBackgroundStart`.** (`app_loginhold.go`, `app_sshchan.go`, `app_tunnels.go`, `app_localproxy.go`) Any connect can start a plugin VPN through the first-hop dialer, and a VPN login can need a typed one-time code or a push. A caller that retries on its own (the Kafka client refreshes metadata every 5 s and its LazySSH transport connects again after each failure, a kept-up tunnel retries forever, an app proxy client redials) starts a new login, and so a new prompt or push, every time the last one times out: hundreds over a night, and nothing in the log but `auth attempt` lines when the caller does not log its own failures. Mark such a ctx with `withBackgroundStart`; `ensureTunnelCtx` then holds the profile after a login that did not finish (`tunnelhelper.LoginError`) and refuses background starts at once until a start by hand brings the tunnel up (`tunnelStarted`). The mark rides the context, so it must be set on the ctx that reaches `sshlayer.Connect` / `DialVia`; `sshConnectWith` takes it as a flag because it builds its own. What a user starts must stay unmarked, or a hold would refuse the very action that should lift it: a Kafka / Database tab marks only its dials after the first one (an `atomic.Bool` per opened tab, so a tab opened with nobody there asks once, not forever), a tunnel only its retries and automatic starts (`patient`). Terminal auto-reconnect is not marked: it is bounded (5 tries) and visible in the tab.
161. **Settings stays mounted: a section effect is not a refresh.** (`frontend/src/lib/Settings.svelte`) Data a section reads in an `$effect` keyed on `activeSection` is read when the section becomes active, not when the user looks at it again: switching to the Settings tab, or a deep link (`view.setTabSettingsSection`, a toast click) to the section that is already active, changes nothing the effect tracks. Anything that can change in the background (plugin releases, tunnel state) needs its own refresh: the pin effect re-reads the plugins when it lands on the active section, and an effect on `updateCheck.pluginUpdates` re-reads them when the background check sees other updates than the cards show. Compare keys before refreshing, since `refreshPlugins` writes the same list back into `updateCheck`.
162. **Catalog rows are written only under the catalog writer.** (`internal/store/catalog_rows.go`, migration 29 triggers) SQLite triggers refuse changes to a catalog-owned row's catalog columns, settings and record fields unless the `catalog_writer` marker row exists in the same transaction; `WithCatalogWriter` / `beginCatalogWrite` set it. The user's own columns (favourite, password keys, the local layer in `catalog_overrides`) go through the normal paths. A new store function that writes catalog rows (sync, materialise, publish completion, keep-local, mirror) must run inside the writer, or it fails with `catalog_owned` in production while a test that seeds rows the same way passes.
163. **Materialised settings are the translation plus the user's layer, never edited in place.** (`internal/catalog/materialise.go`) A catalog row's `settings_json` / `overrides_json` and record columns are rebuilt from `catalog_json` (slot markers translated to bound local ids, `cat-unbound:` / `cat-missing:` markers otherwise) overlaid with `catalog_overrides` (settings, plus the `_record` part for notes, tags and icons). Change what the user sees by changing the layer and calling `rematerialiseCatalogs`; anything written straight into the columns is gone on the next sync. Code that reads settings must expect markers where an id used to be (`store.ParseCatalogRef`).
164. **The `catcred-` and `catimg-` prefixes mean catalog-owned.** (`internal/store/catalog_creds.go`, `images.go`, `shadow.go`) Credentials the client makes for external (Bitwarden) slots are `catcred-<catalog>-<slot>`, cached catalog icon images are `catimg-<sha256>`. Shadowing (snapshots), catalog removal, the credential folder and the image prune all select by prefix. Turning such a row into the user's own (keep-local, copy) gives it a new id and rewrites the references; keeping the id keeps it catalog-owned. New machine-local app_settings keys also need `machineLocalSettings` in `mirror.go` (a test checks `localStateKeys`).
165. **Profile snapshots shadow catalog rows.** (`internal/store/shadow.go`) Sync pushes and backups move catalog folders, connections, forwards and made credentials into `catalog_shadow_*` tables of the snapshot copy (with a nonce in the sync meta), leave cached catalog images out and null the pointers to them, so an app without catalog support never sees catalog rows. A new table that references catalog rows needs a decision there and in `MirrorFromWith` (live pull) and `unshadowOnOpen` (restart-time swap), or a pull from an older app leaves dangling references.
166. **No full-window click catcher for popovers.** (`frontend/src/lib/ContextMenu.svelte`) A transparent backdrop that closes a menu eats the click it catches, so every outside click costs two, and on Windows the title-bar tabs are the window's drag region: a press there never reaches the backdrop and the menu stays open. Close popovers on a capture-phase `pointerdown` outside them (not prevented), plus window blur and resize, and let the press reach its target.
167. **The tree hides catalog folders the user chose not to see.** (`frontend/src/lib/catalogVisibility.svelte.ts`, `stores.svelte.ts`) `tree.load` drops hidden catalog folders (synced setting `catalog_hidden_folders`, catalog id -> folder uuids) and everything under them from `tree.folders` / `tree.connections`. They still exist, sync and materialise. `tree.folderById` / `tree.connectionById`, jump referrers and the expansion prune use the unfiltered lists (`allFolders` / `allConnections`), so a workspace or tab that opens a connection in a hidden folder still finds it. Code that iterates every catalog folder (the visibility panel itself, anything counting a catalog's records) reads `api.foldersList()` / the backend, not `tree.folders`.
168. **Publish never makes a slot for something personal.** (`internal/catalog/publish.go`) A credential from the publisher's vault and a network profile are kept local (`keepRef`, listed in `KeptLocal`); only a slot already in scope and bound to the same target (`boundInScope`) is reused. Shared sources (Bitwarden items, opkssh) go as slots. An outside bastion goes as a copy (`own = true`: the publisher keeps their jump) unless `JumpSkip` names it. Record-mode edits (`strict`) refuse those cases instead, since a writer edits the record for everyone. Single-connection publishes (`ConnID`) need catalog protocol revision 3 and fold what the connection inherits locally onto it.
169. **"Match my connections" never overwrites what the user set, and journals everything it changes.** (`app_catalog_match.go`) A layer key already present (folder or connection), a bound slot, a catalog record's notes / tags / icon are left alone; only identity fields (`matchPersonal`) replace the catalog's value, the rest fill what it leaves unset. Every write goes into the synced setting `catalog_match_journal:<catalog id>` with its before and after value, and Undo restores a value only while it still equals the after value. A new write path in the match needs a journal entry and an undo step, or Undo leaves it behind. Read the journal before `WithTx`: the store has one connection, so a `GetSetting` inside the transaction waits for itself.
170. **A failing catalog sync is an issue, not a toast.** (`frontend/src/lib/catalog.svelte.ts`, `issues.svelte.ts`) A catalog behind a VPN fails every pass while it is down; `catalogs.troubled` (state `error` or `signed_out`) feeds the status bar's issues list, which empties itself with the next good pass. Only `signed_out` also gets one toast per session (it needs the user). Do not add a toast for background sync errors; a sync the user starts by hand reports through its own `run()` in CatalogSettings.
171. **The catalog's own icon is its root folder's image.** (`internal/catalog/servericon.go`) `server.icon` (meta, revision 5) is fetched from the anonymous `/api/v1/server-icon` only when its hash differs from the root's image, checked like any catalog image, and set on the root folder through the catalog writer (`SetCatalogRootIcon`); the tree draws it as the folder image and the prune keeps it because a row uses it. `Client.Meta` is cached per client, so the icon reads a fresh meta (`ServerIconRef`). Nothing else may set the root folder's icon.
172. **A catalog's network is chosen at dial time, and background passes are marked by context.** (`app_catalog_network.go`) The cached `catalog.Client` gets a transport whose `DialContext` reads the catalog's `catalog_network:<id>` setting on every dial and uses the profile's dialer; a context made with `catalogBackground` gets `wgBackgroundDialerFor` (never starts a tunnel, `inventory.ErrTunnelWaiting` when it is down), anything else `wgDialerFor` (may start it). So a new background path (scheduler, the sync after a sign-in or publish, the images and icon passes it runs) must pass `background` down and build its context with `catalogBackground`, or a passive app starts a VPN, perhaps with a login prompt, every few minutes. `ErrTunnelWaiting` maps to state `waiting_vpn`, not `error` (not an issue, gotcha 170). Changing the setting goes through `dropCatalogClient` so kept connections close. A browser sign-in does not use the profile; the code path does.
173. **MCP session tools take `session`, not `session_id`.** (`app_mcp_desktop.go` `mcpSession`) Claude Desktop's local agent mode (client name `local-agent-mode-ssh-tool`) drops an argument named `session_id` before the call reaches the app: `run` arrived as `{"command":string}` with the id sent (the argument-shape log from `app_mcp_diag.go` showed it), while Claude Code passes it. Every tool that works on a shared session embeds `mcpSession`: `session` is the advertised name, `session_id` is still accepted, both are optional in the schema and the lookups (`mcpNeedSession`) answer "session is required" when neither is set. A new session tool must embed `mcpSession` and call `in.sid()`, not add its own `session_id` field. Outputs (`list_sessions`, `connected: session_id=...`) keep the old key; only inputs are affected.
174. **A slot with no folder is a catalog-level slot.** (protocol revision 12; `internal/catalog/publish.go` `target`, `slot`) `folder_uuid` null arrives as `""` in `store.CatalogSlot` and is in scope for every record, so every scope builder must add `FolderUUID == ""` slots (the new-space branch of `target` too, which used to return before loading slots). Writing one is admin only: `slotFolderWritable("")` answers from the cached whoami flag (`catalog_admin:<id>`, set at sign-in and when the publish dialog opens), the server decides. `PublishSlot.MarshalJSON` sends `""` as null; never send null before the server reports revision 12. Moving a slot of another space to the catalog level is a PATCH sent before the publish (`CatalogPublish`), and it stays moved if the publish then fails.
175. **On a catalog row an empty string is a value, not "unset".** (`frontend/src/lib/DetailPane.svelte`, `internal/catalog/materialise.go` `LayerFromEdit`, `stores.svelte.ts` colour resolution) The editors save cleared fields as `x || undefined`, which on a local row means inherit, but on a catalog row drops the key from My settings and brings the catalog's value back. For a value the user must be able to clear for themselves (the colour tag today), send `""` on catalog rows; `LayerFromEdit` keeps `""` only when the base has a value, and the tree treats an explicit `""` on a catalog row as none instead of walking up to the folders. Another such field needs the same three places.
176. **A rooted Unix path on Windows resolves against the working directory's drive or share.** (`internal/creds/machine.go` `machineID`) `os.ReadFile("/etc/machine-id")` on Windows reads `C:\etc\machine-id` from the Start menu, but `\\wsl.localhost\<distro>\etc\machine-id` when the exe is started from a WSL folder, so the same profile got two machine ids: a second catalog token slot (a new sign-in and device row) and its own presence record shown as another machine. Unix-only paths are now skipped on Windows, and COMPUTERNAME is read before HOSTNAME (set only by Unix-style shells there). Anything keyed on the machine id (catalog token account, presence) changes for a user whose id source changes, so treat the derivation as a stored format.
177. **Bitwarden ciphers can carry their own item key.** (`internal/bitwarden/vault.go` `keyFor`) Newer clients wrap a per-item key (`Key` on the cipher) with the org or user key and encrypt the item's fields with it. Every decrypt of a cipher field goes through `keyFor`; decrypting with the org / user key directly shows the item as `<locked>`. Items in the trash (`DeletedDate` set) stay in the sync payload: Browse skips them, Resolve still serves them.
178. **The catalog's "slot" is a "placeholder" on screen.** (catalog UI in `frontend/src/lib/Catalog*.svelte`, `PublishModal.svelte`, `RecordModeBar.svelte`, `catalogMarks.ts`; messages in `app_catalog*.go`, `internal/catalog/publish.go`) The wire, the API kinds (`slots`, `jump_slot`, `slot_uuid`), Go and TS identifiers and audit keys keep "slot"; every string a person reads says "placeholder", with the types "credential", "network profile" and "jump host" and the catalog level "All spaces". Never "shared" for it: a placeholder is the one thing each person fills with their own. The catalog's web pages use the same words, so a new string here should match theirs.
179. **A catalog connection's editability is its own, not its folder's.** (`catalogRecordEditable` in `app_catalog_edit.go`, `pubCtx.editOnly` in `internal/catalog/publish.go`) From catalog revision 23 a connection record carries `access` (the folder's role raised by grants on that connection), so a connection inside a read-only or skeleton folder can be writable, and its forwards go by it. Edits of the record (save, a forward's edit, move or delete, the editor's CanWrite) ask `catalogRecordEditable`, which falls back to the folder's access when the server sent none. A move, delete or duplicate of a connection or folder, and anything that creates in a folder, still go by the folder (`catalogStructTarget`, `catalogWritable`). The record-mode edit plan reuses the publish context: it sets `editOnly` so the publish rule "the target folder must be writable" does not refuse a writer of just that connection; the server stays the judge of any slot the edit would create there.
180. **Secret-backend registrations are per machine, credentials are not.** (`Resolve` in `internal/bitwarden/manager.go`, `internal/infisical/manager.go`, `internal/keepass/manager.go`) `bitwarden_servers`, `infisical_servers` and `keepass_databases` are not in the profile sync mirror (`internal/store/mirror.go`), but `credential_refs` is, so a credential's `server_id` / `db_id` can name a registration of another machine. Resolve falls back to the registered server / database that holds the item (Infisical: the first that returns the secret, remembered per foreign id) and never rewrites the reference: the rewrite would sync back and break the credential on the machine it came from. A new external backend needs the same fallback.
181. **gh-pages (apt/dnf repo) is rebuilt wholesale from published releases of two products.** (`.github/workflows/repo.yml`, called by release.yml's `repo` job, by the catalog's `catalog-release` repository_dispatch and by hand) Every run collects the last 5 stable ssh-tool releases and, when `CATALOG_RELEASES_REPO` is set, the last 5 stable catalog releases, then replaces the branch: a run that collected only one product would delete the other's packages. The app collection stops the job (gh-pages keeps what it has) on a failed request after retries, a newest release without packages, a short download, or no ssh-tool .deb + .rpm. On the catalog side a failure that says nothing about the packages (cosign install, a request after retries) carries over the catalog packages already on gh-pages instead of dropping them; only a failed signature or checksum skips a release. Catalog packages are signed with our repo key, so each catalog release counts only after a keyless cosign check of its SHA256SUMS (bundle `SHA256SUMS.sigstore.json`) against `CATALOG_SIGNER` (issuer gitlab.com) and `sha256sum -c`; a failing release is skipped, never fatal. The page's catalog section (`<!--CATALOG-->` in docs/repo-index.html) is cut while no catalog package is in the tree, and its apt / dnf lines (`<!--CATALOG-DEB-->`, `<!--CATALOG-RPM-->`) each while that format is missing. A reusable workflow gets no more permissions than its caller job grants: the caller keeps `contents: write`. The branch is always one commit without a parent, force-pushed with a lease: with history, every `git clone` of the project fetched all packages ever published.
182. **Record mode builds the form from the same save code as My settings, so local sentinels leak into record patches.** (`saveConnNow` / `saveFolder` in `frontend/src/lib/DetailPane.svelte`, `catalog.PlanEdit`) My settings on a catalog row sends `color_tag: ""` for "no colour for me" (undefined would drop the key from the layer). In record mode the same value is compared with the record, so every record save and every suggestion carried "colour: none" when the record had no colour. A local-only sentinel must be guarded with `!recordMode`. Related: an empty jump hop is kept on save on purpose (an import whose bastion was not linked leaves one, and dropping it would turn the chain into a direct connection); `resolver.ExpandJumpRefs` refuses it at connect instead, after the expansion so the MCP sensitive check still sees the bastions it looked up.

183. **`showPrompt` answers an empty confirm with `null`, like Cancel.** (`frontend/src/lib/promptModal.svelte.ts`) A caller that must tell "left blank" from "cancelled" passes `{ allowEmpty: true }`; then an empty confirm returns `""`. The "New connection" hostname prompts use it (a blank hostname still makes the connection; Cancel makes none). Without it, a `?? ""` after the prompt turns Cancel into a blank answer, and a `=== null` check turns a blank answer into Cancel.
184. **A jump hop or network value can be a catalog placeholder marker, not an id.** (`tree.jumpRefLabel` in `stores.svelte.ts`, `catalogs.markerShort` in `catalog.svelte.ts`, the Path in `DetailPane.svelte`) An unbound jump host or network placeholder materialises as `cat-unbound:<catalog>/<slot>` (or `cat-missing:` when the slot is gone). A lookup by connection or profile id finds nothing and used to show "(deleted connection)" / "missing profile". Check `parseMarker` first. The label needs the slot names: `tree.markerLabel` is a hook the catalog store sets at module scope, so the tree store does not import the catalog store (an import cycle). `markerShort` loads a catalog's slots once, deferred with `queueMicrotask`, because a render or a derived may not write state. A failed load retries after 30 s through a reactive counter.
185. **`--install` / `--uninstall` run before the single-instance hand-off, and a Windows install writes an Installed apps entry.** (`main.go`, `install_cli*.go`, `install_windows.go`) Like `--print-version`, they are not an app launch: after `platformPreflight` a running instance would get the argv and the CLI would do nothing. They reuse `installFrom` / `UninstallUserPrefix` (the same location as the in-app offer, so the updater keeps working). The HKCU `...\Uninstall\ssh-tool` entry carries `DisplayVersion` for Intune detection; `refreshInstalledAppEntry` at startup keeps it in step after an in-app update, because a stale version would make version detection reinstall the old build. Uninstall drops the registrations only once the exe is gone or renamed aside, so a failed uninstall keeps its entry. `--no-url-handler` must also stop the handler re-point in `reRegisterMovedIntegrations` (`keepURLHandler`).
186. **Server mode cuts off a binding call at the server write timeout (Wails' default is 30 s; ours is 15 minutes), and the browser sends it again.** (`main_desktop.go` `Server: application.ServerOptions{WriteTimeout: ...}`) A connect that waits on a prompt or a browser login (NetBird SSH JWT) ran twice on the rig: the second run prompted again and its result replaced the first one's, whose session then had no tab. The server build sets a 15 minute write timeout. The desktop shell has no such limit, so a long IPC call that only misbehaves in server mode is this, not the code.
187. **NetBird: management sends a remote peer's SSH host key but never whether its SSH server is on.** (`ssh-tool-plugins/netbird/peers.go`, `app_netbird_peers.go`) `RemotePeerConfig.SshConfig` carries only `sshPubKey`; `sshEnabled` is set only in the peer's own config. A peer with NetBird SSH on takes port 22 on its NetBird IP (DNAT to 22022), so the same address served the peer's sshd before: `makeHostKeyCallback` checks the published key before the stored one (else "changed key"), and `makeAlgoLookup` appends the published key's type after the stored type (else "no common algorithm for host key" with an ECDSA sshd key stored). A JWT server says so only in its SSH version line (`NetBird-JWT-Required`), which `netbirdSSHAuth` reads on a probe connection; the JWT goes as an SSH password, and x/crypto tries one method per name, so it replaces the configured password and the interactive prompt for that server.
188. **Helper events decode into one struct: a new event's field must not reuse another event's key with another type.** (`internal/tunnelhelper/tunnelhelper.go` `helperEvent`) `status` has `peers` as an int; the peers event therefore uses `list` for its array. An array under `peers` would fail `json.Unmarshal` for the whole line, and the event would be dropped silently.
189. **A catalog's stored `protocol_revision` gates app features; refresh it, do not trust the sign-in value.** (`refreshCatalogLinks` in `app_catalog.go`, `catalog.Client.FreshMeta`) It used to be set only at sign-in, and the client caches meta for the process, so a server upgraded while the app stayed signed in kept its old revision and newer features stayed hidden. Each successful pass now reads meta again and stores a changed revision. A new revision-gated feature should read `cat.ProtocolRevision` (refreshed per pass) and expect at least one pass of delay after an upgrade: the refresh needs the sync, the meta read after it and the store write (`SetCatalogServer`) to succeed; if either of the last two fails, the sync still reports success and the old revision stays until a later pass.
190. **An empty string is not a write barrier in xterm.js: use an empty `Uint8Array`.** `term.write("", cb)` queues a chunk whose callback runs once everything before it is parsed, but xterm's `flushSync` (run on resize) walks the queue with `while (chunk = shift())`, stops at the falsy `""` and drops the rest of the queue, so the callback never runs and queued output is lost. Terminal.svelte's OSC session barrier writes `new Uint8Array(0)`. Barriers also must not check a wiring generation: a skipped barrier attributes the in-between session's queued output to the one before (they run in queue order, each moving the OSC session to its own wiring).
191. **`Vault.Delete` on a locked vault only clears the memory copy and returns nil.** The file entry survives and comes back with the next unlock, so a "Forget" that calls it while locked reports success and forgets nothing. Use `Vault.DeleteStored` (fails while locked, check and delete under one lock) and `Vault.HasStored` ("yes" / "no" / "unknown"; `Get` on a locked vault looks like "not found"). `UnlockedVault.Delete` puts the entry back when the flush fails, so a retry still writes it.
192. **The login prompt finds its connect by host address (`promptTarget`, app_dynamic_prefs.go): every connect path must register, eligible or not.** The prompt hooks only get label / host / port, so a connect registers its target host and the prompt looks it up; two registrations for one host make it ambiguous and offer nothing to remember or save. A path that dials the same host without registering (it was the quick connect) lets a saved connection's prompt be answered for the other connect and store that password on the wrong connection. Register with `offerSave: false` when the path saves nothing. A round that asks for the password again clears the noted password of every target for the host.
193. **A web bookmark keeps a whole URL in `hostname`.** Anything matching connections by host (the profile browser's "a connection using this profile has this name, send it into the tunnel") must compare `connectionHost(c)` (the URL's host for protocol `web`), not `c.Hostname`; the plain compare never matched and a bookmark's site whose name resolved to a public address went out directly.
194. **Reconnect keeps the old session's tab until the new one is up, with its events detached first.** The pane, its Reconnect buttons and Duplicate all look the session up in `sessions.tabs`; removing it before `sshReopen` (as it used to) leaves the pane bound to an unknown id when the reopen fails, with no status and dead buttons. `reconnectSession` therefore calls `sessions.detachEvents(oldId)`, tears the backend session down, marks the tab "connecting", and only swaps it on success (on failure: "disconnected" with the error). Detaching matters: the teardown's own late "disconnected" would otherwise overwrite "connecting", and a clean-exit flag on it would auto-close the tab being reused. Concurrent calls share one in-flight promise per session id.
195. **Connections at the root of the tree are not drawn by TreeNode.** `Sidebar.svelte` renders root connections (no folder) itself, with its own context menu and row markup. A per-connection feature added only to `TreeNode.svelte` (a menu entry, a row class, a badge) is missing for them: Disable / Enable and the disabled look shipped that way in 1.5.0. Change both, and check the same thing in the other lists of connections (Quick access, Home Recent, the quick palette).
196. **A wrapped shell channel ends on purpose when its process does: auto-reconnect must tell exit from loss.** (`internal/ssh/session.go` wait goroutine, `Session.NoReconnect`, app.go onClose) Before 1.6 every close not started by the user reconnected, so `exit` opened a new shell. Now `noReconnect` is set when `sess.Wait` returns nil or an `*ssh.ExitError` without a signal; a lost connection (`ExitMissingError`, transport error) or a signal still reconnects. It is kept apart from `userInit`, which also gates the audit "closed" row and forward replay. For tmux this is what stops two machines taking a session from each other (`new-session -D` detaches the other client, which exits 0); for Become it stops retyping a refused password five times.
197. **Named sessions: the initial command needs the fresh-session mark, and Become output is watched before it is shown.** (`internal/ssh/remotecmd.go`) The attach script prints OSC 7701 only when `has-session` fails (and before the no-tmux fallback); `shellWatcher` sees output through an `io.TeeReader` ahead of the pump and sets `Fresh`. Without the gate the initial command is typed into whatever runs in an attached session. With Become the initial command waits for OSC 7702, printed by the command that runs as the target user (`becomeInner`): only that proves the switch worked. Output silence does not (a slow PAM asks for the password seconds after sudo's lecture), and a line typed before the prompt is answered becomes the password. sudo gets its own prompt via `-p "... (ssh-tool): "`; su runs as `exec env LC_ALL=C su -` for a stable `Password:` (an `LC_ALL=C su` assignment prefix breaks under a csh login shell). The watcher searches the kept tail plus the whole new chunk before trimming, so a mark followed by a long banner in one read, or a failure message split across two, is still seen. One-off tmux commands are bounded: 30 s without Become (`runBounded`), 60 s with Become (the PTY path in `runTmux`, which also stops at once when a prompt comes with no password to type). The script runs under `sh -c` because sshd hands exec requests to the login shell (fish / csh cannot parse it). One-off tmux commands as another user (kill, rename) run in a PTY with the same watcher, because su reads only from a terminal; they must load the connection's own `PasswordVaultKey` (`becomeSettings`), which the resolver does not see, or sudo waits unanswered.
198. **A snapshot's `terminal_sessions` counts only with our mark.** (`sessionsAuthoritative`, `ShadowSnapshot`) An app from before the table accepts a newer schema without complaint; after it restores a newer snapshot whole, its live pulls empty the table through the connection cascade and its next push carries it empty. The mirror therefore trusts the table only when the snapshot carries `catalog_shadow_sessions_meta` with this snapshot's shadow nonce (a plain store copy without any shadow counts as it is); otherwise this machine's rows are set aside and put back. The mark is dropped with the other shadow tables on restore.
199. **tmux drops bursts from the outer terminal's scrollback.** With `smcup@:rmcup@` tmux writes into the normal screen, so lines it scrolls reach xterm's scrollback; but for a burst it renders only the final screen, and the skipped lines exist only in tmux history. Not fixable from our side; documented in the guide. Changing a connection's Become user switches its named sessions to that user's tmux server (a socket per uid): the rows stay, their status now comes from the new user's server (absent, or unknown when `sudo -n` cannot list), and the old sessions keep running under the previous user, out of the tree's reach.
200. **Rig tests in server mode: send terminal input as one paste.** Each key a browser-automation tool types into xterm is its own HTTP binding call and they arrive out of order, in any shell. Dispatch a `ClipboardEvent('paste')` with a `DataTransfer` on the visible `textarea.xterm-helper-textarea`, then press Return. `WAILS_SERVER_PORT` picks the port.
201. **A catalog root is the one catalog row the user may move, and only its parent and order.** (migration 36 `catalog_guard_folders_update`, `App.FoldersUpdate`, `store.DeleteFolder`) The trigger exempts `parent_id` / `sort_order` of a folder that is some `catalogs.root_folder_id`; every other column and every other catalog row still needs the catalog writer, and nothing may move under a catalog folder. FoldersUpdate takes the root path only for a pure move (no name, no settings) and refuses a dynamic folder as parent. A local folder holding a placed root must release it before it is deleted (`DeleteFolder` sets the root's parent to NULL in the same transaction): the cascade would reach catalog rows, which the delete trigger refuses. The placement is signed in `catalogLocalSignature` only for roots away from the default (parent NULL, order 0), so profiles that never moved one keep their hash.
202. **Fingerprint segments are found by name, in order, never by splitting on ";".** (`store.FingerprintSegments`, `fingerprintChanges` in sync_auto.go) `dynfcfg` carries raw inventory folder config_json, which may contain ";" and "name=" text. A segment ends only where ";" is followed by a LATER known name, the count segments come before dynfcfg, and only count segments are logged with values. A new segment in `ContentFingerprint` must be added to `FingerprintKeys` in order (TestFingerprintKeys); never change the string ContentFingerprint produces for existing data, or every machine pushes once after the upgrade.
203. **A row under a connection is remembered by id on the session, not by tmux name.** (`launchOpts`, `sessionMeta.launcher`) Launchers that are not persistent have no tmux name, so reconnect (`spawnReconnect` rowID, under `terminalSessionLock`), `SshActiveSessions` and the tab title all go through `sessionMeta.launcher`. `applyLauncher` lays the row over the resolved settings after resolving and before `prepareBecome`; a row's `become_user` "" turns Become off, nil inherits.
204. **Machine-local means both the vault accounts and the tables, on every pull path.** (`creds.isVaultMachineLocalAccount`, `store.MachineLocalTables`, `App.stagePrepare`, `creds.SyncFingerprint`) Catalog refresh tokens and the `keepass:` / `bitwarden:` accounts are neither adopted nor deleted by `MergeSnapshotVault`, and are left out of the sync fingerprint (a token rotates on every refresh; the fingerprint used the vault file's mtime until fp5 and pushed hourly). The registration tables are not in the live mirror's list, and a restart-time sync restore stages this machine's rows with `CarryMachineTables`; a backup restore keeps the backup's. The restart-time swap still replaces vault.enc wholesale, so only a different passphrase may take that path: any other merge error fails the pull. A new machine-local secret needs its prefix in `machineLocalPrefixes`, a new machine-local table its name in `MachineLocalTables`.
205. **A session row's editor guards itself: the tree selection does not ask when the connection stays the same.** (`treeSessions.release`, `SessionEditor`) Selecting a row selects its connection; `selection.select` skips `confirmLeave` for the same connection, so moving from a row to its connection, to another row or to a database / bookmark row under it would drop unsaved edits silently. Every place that clears or changes `treeSessions.selected` calls `await treeSessions.release()` first (Sidebar / TreeNode connection click, TreeSessionRows, TreeBookmarkRows, TreeDbRows, the editor's breadcrumb). A new place that does it must too. Which tab a row reuses is the backend's call (`TerminalSessionOpenTab`: same launcher row, the tmux name and effective Become user the row reaches now), never a key copied onto the frontend tab.
206. **A per-machine setting goes in `localStateKeys`, and a destructive one must.** (`local_state.go`, `store.machineLocalSettings`, `CarryMachineTables`, `auditKeepDays`) Two mechanisms exist. `localStateKeys` live in `<DataDir>/local-state.json`, outside the sync and backup envelope, so no pull or restore touches them. `machineLocalSettings` are `store.db` rows that a live pull keeps (`MirrorFrom`) and a restart-time pull carries into the staged snapshot (`CarryMachineTables`), but only as of staging: the restart can come hours later and put back the value from then. A setting that acts on its own at start (audit retention purges `audit.db`) belongs in `localStateKeys`. Read it from `localStateStore` only: `localSettingGet` falls back to a `store.db` row, which for such a key can only have come from another machine. `SettingsSet` audits local keys too (`auditedSettings`), and `SettingsGet` for the retention returns the effective value (`parseKeepDays`), so the UI never shows a policy the purge ignores.
207. **Rows under an inventory host are keyed three ways; use the right one.** (`internal/store/dyn_sessions.go`, `App.tmuxName`, `App.launchFor`) The app and the frontend address them as `dyn:<entry id>` (the key the dynamic connect path, `sessionMeta` and the tree already use), the table by `folder_id` + `external_id` (entry ids are per machine), and the tmux name by `store.DynSessionTmuxKey` (`d` + 7 hex of the folder and provider id). Build tmux names only through `a.tmuxName` / `a.launchFor`, never `sshlayer.TmuxSessionName(row.ConnectionID, ...)`: `dyn:...` is not a valid tmux prefix and would differ between machines, so another machine would not find the session. The store's terminal-session calls route a `dyn:` key to the new table, so the session code stays one path; `ListTerminalSessions("")` stays connection-only (the app's `TerminalSessionsList("")` appends the listed hosts' rows). Sync treats the table like `terminal_sessions`: its own snapshot mark (`dynsessions_meta`), kept aside on a pull from an older app, and counted in `snapshotWouldDropSessions`.
208. **Every connect from the frontend goes through `connectionActions.trackConnect`.** (`connectionActions.svelte.ts`, `treeBookmarks.svelte.ts`, `PortForwards.svelte`, `PaneNode.svelte`, `App.svelte`) The Connect button, the tree row's "connecting" and the stage text (VPN, TCP dial, handshake) all read `connectionActions.connectStage`, which only `trackConnect` fills. A caller that calls `api.sshConnect*` itself (a bookmark, Connect & start, a split drop, reopen-closed-tab) showed nothing until the tab appeared. Prefer `connectOne`; a caller that needs the session id holds `trackConnect(id)` around its own call and releases it in `finally`. A tunnel's header stage subscribes to `connect_progress:<id>` for as long as the connection has a tunnel, not only once the list says "connecting": the first stage is sent before the tunnel list refreshes.
209. **The Path steps table mirrors the resolver, not the editor's inheritance hints.** (`pathSteps.ts`, `resolver.ExpandJumpRefs`, `internal/ssh` `buildChain`) A hop without a user or credential takes the target's effective one (its credential's default user included, filled in by `sshConnectWith`); an explicit `""` credential stops inheritance at any level (`firstNonNil`), and on a resolved bastion then counts as unset (`finalize`), so the target's applies; a chain stops at the connection itself; an inventory hop takes the remembered user / credential (`applyDynamicEntryPref`, credential only while it exists). `tree.inheritedFieldForConnection` skips `""` and is the wrong source here. A change to how the backend builds the chain needs the same change in `pathSteps.ts`. Not mirrored: a first-hop bastion's own chain and Ansible host vars; the rows say so.
210. **An inventory host's forwards are port_forwards rows by routing, not by table.** (`internal/store/dyn_forwards.go`, `forwards.go`, `App.ForwardsListAll`) They live in `dynamic_entry_forwards` (keyed like the session rows, gotcha 207) and show up as `PortForward` with `connection_id` `dyn:<entry id>`. `CreatePortForward` / `ListPortForwards` route a dyn key; `GetPortForward`, `SetPortForwardBookmarks`, `SetPortForwardDisabled` and `DeletePortForward` fall back to the dyn table for an id not in `port_forwards`; `UpdatePortForward` follows the row it read. `ListAllPortForwards` stays connection-only on purpose (catalog publish and match, the Tunnels panel, stats and the exporter must not see these): a reader that should see them calls `App.ForwardsListAll` (tree bookmarks, Ctrl+K, the port-in-use check). A new table-level sync step for `port_forwards` needs the same for this table (mirror order, keep-aside against an app before v39 via `dynforwards_meta`, fingerprint `dynforwards`). The dynamic connect path starts auto-start forwards itself (`connectSynthetic`); a forward's owner name comes from the inventory entry, not `GetConnection` (`specLabel`).
211. **A jump hop naming an inventory host may stand for a saved connection; check and look it up by `canonicalHop`.** (`resolver.expandChain`, `DynamicLinkedConn`, `internal/store/dyn_links.go`, `tree.canonicalHop`, `pathSteps.ts`) A host pinned into a connection or linked to one is left out of its folder, so the raw `dyn:<folder>/<id>` no longer resolves through the inventory; `canonicalHop` rewrites it to the connection's id before the owner check, the loop check and the lookup. Skip that and the connection meets the host it stands for as a separate hop (it dials through itself), or the chain fails with "not in the inventory". The frontend mirrors it: `tree.dynLinks` (links and pins, from `DynamicEntryLinksList`) feeds `canonicalHop`, the Path chips, the bastion marks and `PathEnv.linkedConn`. Pins and links are different on purpose: Unpin deletes the connection and a pinned connection cannot be published, a link owns nothing, so `GetPinForConnection` stays pin-only and `GetLinkForConnection` answers for links (VNC asks both). A catalog connection is linked by catalog + remote uuid, never by its local id.
212. **"The target" in a hop chain is `hop.Target`, not the last element; a hop never sends someone else's codes.** (`internal/ssh/session.go` `buildHopChain`, `batch.go` `dialChainFrom`, `auth.go` `hopPasswordMethods`) `BuildJumpChain` / `BuildJumpChainVia` (the shared-bastion pool, VNC, `DialVia`) cut the target off, so their chain ends with a bastion; keying the target's methods (its password override, OTP, prompt) on "last index" offered them to that bastion. A jump hop is built like a non-interactive target: keys, the saved bastion connection's own stored password (`JumpHostSpec.VaultAccount`, filled by `ExpandJumpRefs`, never saved) and the credential's, then keyboard-interactive answered from those. It prompts only under `WithPrompts` (gotcha 215); without it `kiAutofill.noPrompt` makes an unanswerable question fail. A credential the hop did not choose - the target's (the hop has none) or one the expansion filled in from a saved bastion (`JumpHostSpec.AuthInherited`) - marks the hop `TargetAuth`: it signs in with it but its TOTP is not sent. `JumpPrefixKey` carries a hash of the vault account and the TargetAuth flag, so the pool never lends a client to a hop that would sign in differently. Name a field that holds a vault account "...Account", not "...Password...": CodeQL taints by name.
213. **Anything written after a provider fetch checks the folder stamp.** (`store.DynamicFolderStamp`, `ReplaceDynamicEntriesIf`, `inventory.Manager.Refresh`, `VncOpenPinnedProxmox`) The refresh gate keeps refreshes apart, not a sync pull or an edit of the folder. A result fetched under one provider configuration must not prune the sessions, forwards, prefs and links of another's hosts, nor open a console under another cluster's token. Take the stamp before resolving the config, compare it before the destructive step (inside the write transaction where there is one) and drop the result on a change; the next refresh runs under the stored configuration.
214. **A pull that needs a restart for its secrets stages the vault only; STAGING keeps sync paused.** (`internal/backup/backup.go` `StageVaultOnly`, `StagePending`, `ClearStaleStaging`, `app.go` `SyncPullLive` / startup) The store is already applied live, so the restart swaps only the vault (READY `vault_only`; a copy of the live store is staged beside it for older binaries, which do not know the flag). Startup must not record the store as the synced baseline after such an apply - only the vault segment moves (`rebaseSyncVaultSegment`). A stage writes STAGING before it drops the earlier READY and removes it after the new READY; the auto-sync guard is `StagePending` (READY or STAGING), never a bare READY check. An in-place pull withdraws an earlier pending vault-only stage and a stale STAGING, under `stageMu`; live pulls run one at a time (`syncPullMu`).
215. **Jump hosts prompt only under `WithPrompts(ctx)`, and a hop can be dialled twice.** (`internal/ssh/auth.go` `PromptHop`, `hopLogin`; the hop loops of `Connect` and `dialChainFrom`; `app_jumppool.go`) The same chain code serves a connect and callers with nobody to ask (batch, fleet checks, `DialVia`), so a new interactive caller must mark its context and a new background one must not. The shared-bastion pool remembers how a build was started (`jumpEntry.quiet`): a waiter that can ask builds again after a quiet build failed, instead of taking its "no username". Changing the account at the password prompt cannot be done inside a handshake (SSH fixes the user per attempt), so the prompt sets `hopLogin.stop` and `ClientConfig.AuthCallback` (`nextMethod`) ends it - an error returned from one auth method does not, x/crypto moves on to the next one and asks again, a cancel included - and the loop dials the hop again with `typedLogin`: the typed password, then the keys, no stored password or TOTP of the other account, and no second question about the host key just accepted. What the user asked to keep runs from `hopLogin.done`, after the hop let them in; a prompt that asks again must return a `Commit` of its own (even an empty one), or the wrong password ticked before is saved.
216. **A dropdown row that opens a dialog from inside a `<label>` needs `preventDefault`.** (`frontend/src/lib/SearchableSelect.svelte` `onNew`) The row is gone by the time the browser runs the label's default action, so the click goes to the label's control: the list opens again and the dialog that just opened sees a click outside itself and closes.
217. **Coloured words use the `-text` tokens, icons and fills the plain ones.** (`frontend/src/style.css`) `--green`, `--red`, `--blue` and the rest are too light as text on the light theme's panels (1.7 to 4.3:1), so `color:` on words takes `--green-text` and so on, the primary button `--primary` / `--primary-hover`. In the dark themes they are the same colour, so a wrong one shows only in the light theme. On a tint of its own hue (a chip) no shade reads well: write `color: var(--tint-text, var(--green-text))`, `--tint-text` is set only in the light theme. Words on a solid `--yellow` take `--on-yellow`, never `--on-accent` (white there in the light theme).

218. **An event sent while a Start call is still running is heard by nobody.** (`internal/ssh/logtail.go`, `LogTailModal.svelte`) The window subscribes to `<thing>_event:<id>` only after the call returned the id, so a "needs password" sent from inside it is lost and the window waits forever. Keep the last state on the handle and return it with the snapshot; the window subscribes first, reads the snapshot second.

219. **A WireGuard device that is up has not connected to anything.** (`internal/wg/manager.go`) `dev.Up()` succeeds with a dead endpoint; only `last_handshake_time_sec` says the other side answered, and it shakes hands only when there is something to send (the start sends one on purpose). A dial that times out with no fresh handshake is a `SilentError` naming the VPN. Netstack's timeouts are plain `errors.New`, not `net.Error`.

220. **Do not start a call's clock before the way there stands.** (`transportGate` in `app_sshchan.go`) Database drivers and franz-go give one dial 20 s, and a dial through a LazySSH includes the host key and login prompts. Calls go through `dbReady` / `kafkaReady`, which wait for the transport first.

221. **Secrets that belong to a machine have to survive every way a pulled vault comes in.** (`isVaultMachineLocalAccount`, `internal/creds/adopt.go`) There are three: the live merge, the adoption with a new passphrase, and the file swap at the next start, where nothing can be written before the user types the passphrase (`vault.enc.own` waits for the first unlock). A new `sync:` or per-machine account belongs in that function; the change signal keeps its own, older list on purpose.

222. **A concurrent SFTP write that fails can leave a hole, and one fed by a broken source can look complete.** (`dropAfterHole`, `copier.file` in `internal/ssh`) `ReadFromWithConcurrency` returns the bytes it READ, not a safe length: writes behind the failed one may have landed. The safe length is the file offset it leaves; cut the `.part` there, since a resume compares only the tail. It also takes `io.ErrUnexpectedEOF` from the reader for the end of the file, so a copy from another connection has to look at that side's own error before it renames the `.part`.

223. **A row under a connection in the tree can have the focus without the selection.** (`Sidebar.svelte`, the tree's key handler) The arrow keys focus every `treeitem` but select only folders and connections, so a key that acts on the selection acts on the connection behind the row. A new `data-kind` goes into the Delete guard there (sessions have their own, `treeSessions.focusOnExtra`).

224. **A setting that is each user's own choice has to be kept out of catalogs in every direction.** (`confirm_open`, `kafka_in_tree`) Not published and kept in the publisher's layer (`settings`, `localChoice` in `publish.go`), not taken from a catalog (`droppedKeys` in `materialise.go`), personal in Match my connections (`matchPersonal`), and cleared by the editor while a catalog record is edited (`recordMode` in `DetailPane.svelte`).

225. **A partial file is a beginning only of the source it was made from.** (`copier.partName` in `internal/ssh/sftp_copy.go`) A copy between servers names it after the source server, path, size and time, so an ordinary `x.part`, an upload's, or the rest of another version is neither resumed nor overwritten. Uploads and downloads still use the plain `<name>.part` and compare its tail.

226. **A check of a login must not go over what is already signed in.** (`WithCheck` in `internal/ssh/check.go`) The shared bastion pool holds a connection made with the old password, so Connect skips it there. A hop with nothing saved is dialled and left alone: a try with an empty login can get the address banned.

227. **Whether a WireGuard peer lives is only told by asking it.** (`asking` in `internal/wg/manager.go`) A handshake is good for three minutes, so its age says nothing about a peer that died a minute ago. No data coming back says nothing either: a living peer in front of a dead host is just as quiet, its keepalive takes ten seconds. A slow dial therefore asks for a new handshake before its deadline. wireguard-go drops such a request within `RekeyTimeout` of the last one without a word, so a peer that answered in the last seconds is not asked and counts as living.

228. **A Bitwarden server asks which client is calling, and believes the answer.** (`clientVersion` in `internal/bitwarden/client.go`) Vaultwarden 1.38 refuses every login without `Bitwarden-Client-Version` (`version_header_missing`), and older ones quietly leave SSH-key items (type 5) out of `/api/sync` without it. The value is a promise about formats, not a label: from 2026.10.1 on the server also hands over V2 accounts, whose keys and fields are COSE (enc string type 7, XChaCha20-Poly1305; read in `internal/bitwarden/cose.go`). Raise it only after checking what the new version adds. The sealed copy on disk, its hash and the sync time are written after the vault opened, under `m.mu` together with the generation check: written earlier, an answer the app cannot read, or one from the address the registration named before, takes the last usable copy with it. A refusal is a `RefusedError`: a connect still falls back to the cached copy, a sync asked for by hand reports it.

229. **An SSH session over a dead path looks alive for a long time.** (`askJump` in `internal/ssh/dialvia.go`, `LazySSH.Guard` / `Explain` in `internal/sshchan/lazy.go`) Behind a VPN or NAT that died nothing closes: writes succeed and channel opens just wait. The shared bastion pool then hands out a dead client and the error blames the server behind it. A slow dial through a jump host therefore asks the jump host for an answer; silent means the shared client is dropped from the pool (`JumpPrefixDropHook`, keyed by client, so a late drop cannot take its successor) and the connect goes the whole way once more. Only a shared client gets that second try: one this connect made itself would fail the same way again. Calls over a tab's session must take their context from `lazy.Guard` and pass the result through `overSSH(call(ctx))(ctx, lazy)`; a plain timeout context waits the whole 90 seconds, and a library may even return a half answer with no error (franz-go does). A session taken for dead takes every query and open transaction of the tab with it, so received data counts as an answer (`heardConn`) and the limit is long.

230. **A tunnel entry with `only` is not a tunnel.** (`tunnelEntry.only` in `app_tunnels.go`) Connect & start on an ordinary connection keeps its forwards in the tunnel list, because that is where shell-less sessions live. Whatever asks "does this connection run as a tunnel" (a terminal leaving its auto-start forwards out, the detail pane, the tree) must skip these (`TunnelInfo.Single`), or a terminal opened beside one comes up without its forwards. `only` holds what runs on that session and nothing else: a forward started in a terminal must not be booked there.

231. **An `Include` in an ssh config splits the section it stands in.** (`ParseFiles` in `internal/importer/sshconfig`) What follows the line still belongs to that `Host` block, and the blocks of the included file count only where it applies, so putting the text in place of the line gives other hosts the settings. The section is resumed with the answer it gave before (`block.again`), not asked again: a `Match user` could answer differently by then. Relative paths start at `~/.ssh` whatever file they are in. `TestSSHConfigAgreesWithSSH` holds the parser against `ssh -G`; extend it before touching the rules.

232. **A provider that reads a file of this machine does not speak for the profile.** (`ssh_config` in `internal/inventory/manager.go`, `ContentFingerprint`) In a synced profile the same folder lists other hosts on every machine. Its refresh must not prune what is remembered per host (`keep` stays nil), or one machine deletes the other's logins and links, and its rows must stay out of the sync fingerprint, or two machines push at each other for ever. (Of the other providers only folders without a timer count there: a host that comes and goes would push on every refresh. In return a pull keeps the newer of the two lists by `last_pulled_at`, reuses the row ids of hosts on both sides, and `SyncTimers` starts the timer of a folder the pull brought and refreshes the ones whose list it replaced.) A pull (`MirrorFromWith`) keeps this machine's rows, because an open session is tied to its host's row id, and `ReloadLocalFiles` reads the file again right after for a folder that came with the pull. Related: what a provider keeps in `Raw` for the connect has to be in `connectSettings`, because the timed refresh writes nothing when the compared fields are equal and `Raw` is not one of them.

233. **A host written into an ssh config counts only if ssh gets to it first.** (`internal/inventory/ssh_config_own.go`) The first value read wins, and an `Include` under a `Host` line is about that host only. So the app never decides from the text whether its file "is included": it reads the config with the change in place, before anything is written, and compares the host with what was asked for. Only when that differs does the `Include` line go to the very top. The line is written before the hosts' file: an `Include` of a file that is not there does no harm, the other way round leaves a host nobody reads. Temporary files and the backup start with a dot, or an `Include config.d/*` would read them. The app's file is one for all folders: a name that is in it already is refused in a folder whose config does not read it, and so is an `Include` that would change another host. For a `Match` block nobody can judge, the host is read once more as if the block applied (`Parsed.Possible`): when that changes a value asked for, the line goes in above it. Which section of a name is the app's own cannot be told from the parsed text. Right before the rename the file is read once more: an editor may have saved meanwhile. A circle of jump hosts is refused as well: the app cuts it, `ssh` starts itself again without end, also for a `Host * / ProxyJump gate` that reaches `gate`. A pattern such as `ProxyJump a-%h,b-%h` makes new names at every step, and `%h.%h` one twice as long, so a walk along jump hosts needs a limit on the number of names and on their length, not only on depth (`usedNames`).

234. **noVNC reads the server's version and then waits for another message, even with the rest already there.** (`relay` in `internal/ssh/vnc.go`) A server that refuses ("Too many security failures") sends version, refusal and reason in one packet and hangs up, so the reason was never looked at and the console said "Connection closed unexpectedly". The bridge sends the 12 bytes of the version as a websocket message of its own. It also gives the server's last words a moment when the way to it fails first: noVNC's answer to the version meets a closed connection.

235. **The local shell's ssh: what looks simpler does not work.** (`internal/shellssh`, `cmd/ssh-tool-shell`, `internal/local/env.go`) Measured on Windows, WSL and Linux before it was built. The programs in front of PATH have to be real console `.exe` files: a `.bat` that calls a `.cmd` without `call` ends there. They stay in one directory per version, since the first start of a new `.exe` waits seconds for the virus scanner. Who calls is told by the shell's job object (Windows) or session (Unix), not by walking up the parents: the ssh of Git for Windows always loses its parent, and so does anything in the background. The user's own config is included under `Match originalhost *,!name,...`, or its `Host *` reaches the tree's names; `Host` in place of `originalhost` fails when that config has `Match final`, since ssh then reads it all again with the resolved HostName. `folder/name` cannot name a connection: scp takes it for a file. In the bridge `CloseWrite` comes after stdout AND stderr, x/crypto writes no stderr after it. The start files in `rc/` read the user's own first and put PATH and the names for the Tab key after them; a shell given PATH alone loses it to a `.bashrc` that sets its own. The helper is built by the Taskfile and embedded; `go build` alone gives a Linux or macOS app that uses itself instead, and a Windows app that says it has no helper. A name that is left out (Sensitive, Off, disabled) must not be routed to the app only to say why: the user's own config may know it, often because the tree was imported from there. So ssh keeps its way, and the reason comes from `Match ... exec` with a script that is never true (Unix, WSL) or from our `ssh.exe` after a failure (Windows), both only when `ssh -G` shows no way in and the address does not resolve.

236. **A name or a path that comes from others is not what it looks like.** Rules that hold in several places: (1) In the local shell only the operator's own connections may take any name. An entry with `Given` (inventory, catalog) gets a bare name only when it has no dot and is no address, or is the host's own address, and never one of a left-out entry; a folder counts only when the user named it, which a catalog's folders (`GivenFolders`) are not (`names.takes` in `internal/shellssh`); ask for `n.aliases(e)`, not `aliases(e)`. ssh drops a whole pattern list for one name of 1023 bytes, hence `aliasMax`. (2) On a server set owner and mode on the open file (`f.Chmod`), not by path, and open a `.part` through `openPart`: whoever may write to the directory can put a link there. (3) encoding/json matches keys in any letter case, so deleting a key from a map before decoding needs the exact-name filter, nested objects included (`onlyKeys` in `internal/catalog/materialise.go`). (4) A saved password for sudo goes through `resolveSudoCandidate`, which compares the session's server with the saved one. (5) A path from an import goes through `carry.OnShare`, which reads the text, since the profile may be synced to Windows later: Windows signs in to the computer a `\\host` path names. (6) A loopback port a browser still uses stays bound (`browserProxy.held`). (7) What is sealed for the machine opens without the passphrase, so this machine's secrets are sealed that way only with auto-unlock on (`Vault.MaySealOwn`). Without it a pull whose vault has another passphrase stages nothing: the vault is held in memory while the window asks (`pulledVault`), and the generation is recorded only once it is applied, so a cancelled pull is one the remote is still ahead of. A stage that waits on disk was tried and needs rules for older versions, a changed sync passphrase, locking and pushes.

237. **A pane that moves is a new component.** (`frontend/src/lib/sftpPaneState.svelte.ts`) A split, a tab dropped on a pane and a grid merge put the leaf at another place of the pane tree, so everything under `PaneNode` is built anew, and the new one before the old one goes: `onDestroy` is too late to hand anything over. What must survive lives in a store by pane id and is written as it changes. A listener that has to hear the end of something (a transfer) must not be tied to the component either.

238. **What belongs to a row but should survive an older app goes into `app_settings`.** (`internal/store/snippet_targets.go`, `host_shell.go`) An app from before a new column mirrors the snapshot without it and pushes the loss back; a setting it does not know it carries along. Such a setting must be signed in `ContentFingerprint` by hand, and only when there is one, or auto-sync never sees the edit (or pushes after an upgrade).

239. **`Username` and `AuthRef` in `ResolvedSettings` are also the jump hosts'.** (`internal/store/models.go`, `buildHopChain`) A hop without a login of its own inherits them, so whatever is meant for the server alone goes into the `Target*` fields (`TargetUser`, `TargetAuthRef`, `TargetNoCred`, ...), never over the two; read the server's own credential through `TargetCredential()`. `NetworkProfileID` nil has two meanings as well: `NetworkDirect` tells a picked Direct from nothing picked, and only the second takes over a saved bastion's profile. On a catalog's connection `""` can also be the publisher's "nothing set" (copies of bastions), so there it still takes it over; the frontend's `networkOf` follows the same rule, and a row that becomes local gets that profile written onto it (`keepNetworks`). A reference to a Bitwarden custom field that shares its name with an own field is `custom:<name>`; `FieldTotp` is no value a credential can hold. A new column that names a credential belongs in `CredentialUsage`, or Delete lets go of one in use.

240. **A grant, a mark or a name read before a question is old once it is answered.** (`app_mcp.go`) Every MCP tool that asks reads the grant again afterwards (`mcpStillAllowed`, `llmSensitiveRefusal`, `mcpManageAllowed`, `planOffLimits`), and a question must show all that is written: `optText` is for the activity list, `fullText` for the question. Inside `db.WithTx` nothing may read through `a.db`: the store has one connection, so the read waits for ever. An approval dialog needs three things: a `{#key}` per request, `StrayClick` on the button that approves, and `showHidden` around text from outside. Database read-only checks go by how the server reads a statement (a lone CR ends a comment on PostgreSQL and SQL Server, not on MySQL); try a new rule on the server, not on the manual.

241. **A credential's row and its secret are one pair.** (`internal/creds/pair.go`) They live in two files, so what writes both runs under `creds.EditPair` and what copies or replaces both (a backup, a live pull) under `creds.HoldPair`. An `EditPair` may start inside another; a `HoldPair` inside an `EditPair` waits for itself. The locks `catRT().apply`, `secretEditMu` and `stagedOwnMu` are taken before the pair, never inside it, and no `HoldPair` calls into the staging code (`backup.ClearStaleStaging`): a stage holds its own lock while it waits for the pair. Nothing that asks the user or waits for the network belongs inside. A new place that stores a secret and names it in a row needs the `EditPair` too.

242. **READY is written after the files it names and removed before them.** (`internal/backup/backup.go`, `ApplyPending`) An error there is fatal at startup, so every state a stop can leave behind must be one the next start can finish: READY is written by rename, one cut short is dropped, and with its staged file gone the restore counts as applied. READY that cannot be removed is an error: applied again at the next start, it would undo what was changed since.

243. **One process per profile, by `profile.lock`.** (`profile_lock_desktop.go`) Each instance writes back the whole vault as it knows it. The hand-over port is no proof that nobody runs: a starting instance has none yet, a quitting one none any more. The file itself means nothing, only the OS lock on it does. A quitting app writes a mark in place of its port first (`markInstanceQuitting`), so a start in that time waits for the lock (`startWait`) instead of being handed to a window that is about to go.

244. **A push is stamped with what it took, and known by its commit.** (`app.go` `syncPushLocked`, `sync_known.go`, `internal/syncer/syncer.go`) The fingerprint is read BEFORE the snapshot is sealed: read after the upload, an edit made meanwhile counts as pushed. The generation is only a number that two machines can both reach, so compare `Meta.Commit()` too. No storage lock is shared by all backends, so two pushes can cross within the few requests around the commit. `commit` ends on one whole push: who holds the record puts its own snapshot back, who holds the snapshot under another's record writes its own record, and never return between `Move` and the record otherwise - the remote is unusable until the next push then. `snapshot_sha256` keeps a pull from taking a mix. The machine whose push is gone finds another commit under its generation and turns dirty. A push may have landed although it returned an error; `Attempt` in `sync_known_v1` settles that at the next look at the remote. Pushes and pulls of one machine run under `syncPullMu`; quit only tries it.

245. **The fingerprint signs rows by content, and leaves out empty values.** (`internal/store/db.go` `rowsSignature`) A new column on a signed table must default to NULL, 0 or "": any other default moves the fingerprint of every machine at the upgrade, and they all push at once. A column that moves without an edit goes into `notSigned`. A change of the signature itself needs a new format tag and the old body kept for one comparison (`ContentFingerprintFP6`, `reconcileSyncStampOnStart`). `app_settings` are not signed (except `host_shell:`): a changed setting travels with the next push of something else.

246. **A session can end before anyone listens.** (`internal/ssh/session.go` `SetOnClose`/`finish`, `app_session_ended.go`) A server that refuses the shell closes it within a round trip, before the connect has set the close hook and long before the tab subscribes to `session_state`. A late `SetOnClose` runs the hook at once, so everything the hook reads (pool entry, meta) must be in place before that call, and what is taken after it must check `Ended()` (`wgTrackSession`, `ForwardPool.register`). The tab asks (`SshEndedState`, `ended` in the scrollback snapshot) after it has subscribed.

247. **The close hook comes after the last output.** (`session.go`, `internal/local/local.go` `awaitOutput`) The hook ends the recording and takes the session out of the pool, so it waits for the output pump, with a limit. A local PTY may never report its end (ConPTY, a program left in the background), so there a short silence counts; closing it first throws away what is still in it.

248. **Every transfer reserves its destination.** (`internal/ssh/sftp_copy.go` `reserve`) Uploads, downloads and server-to-server copies share one list, keyed by the server's name (`App.serverOf`) and path. A new way to write a file over SFTP has to go through it, or it shares a `.part` with another one.

249. **The LLM's command never shares a moment with the sudo password.** (`internal/ssh/runsudo.go`, `app_mcp_sudo.go`) `sudo -S` on the command itself would do for `sudo x`, but the command could then print the prompt itself and read the answer. So the app starts `sudo -v` first, answers its prompt (a random text) once, stops answering at the mark that follows, and only then the same process turns into the shell that runs the command, with `/dev/null` as input. That the process stays the same is what makes it work: without a terminal sudo keeps its login per parent process, so `exec` keeps it and a subshell or a script does not have it (`sudoAdvice` tells the LLM to use one `sudo sh -c`). A shell that is given a lone `sudo x` turns into sudo, which then has the wrong parent; hence `eval` with an `exit` behind it. The command comes over stdin once sudo is open, with an end mark, for a broken connection ends the input too: fish and csh read quotes and backslashes in their own way, and one argument holds 128 KB at most. `SudoAsks` probes with `-k`, else a login that the server shares between sessions (`timestamp_type=global`) would pass for a sudo that asks nothing. Such a shared login is closed after the command (`closeSharedSudo`). `TestLiveRunCaptureSudo` runs it against real servers (`SUDOTEST_*`); checked with sudo 1.8.21, 1.9.5, 1.9.15 and sudo-rs 0.2.8, and with bash, dash, zsh and fish.

250. **A browser sign-in belongs to the machine, not to the profile.** (`app_vpn_signin.go`, the plugins' `signin.go` / `login.go`) The vault and the profile row sync whole, so neither may hold the peer's key: two machines with one key knock each other off. NetBird's key is sealed with `creds.SealForThisUser` in `DataDir/netbird/<id>/identity`, and one that does not open counts as none. NetBird's embed takes ONE credential and wants the token at every start, so the plugin registers its own key with the token through the management client and starts with the key alone. Traps there: embed hides why a login is needed ("invalid setup-key"), so the plugin asks management first; management takes each token once, so a refused registration needs a new login; the redirect port is the account's, so two sign-ins at once must queue; the deadline in the network map does not follow a renewal. The first plugin version that knows `--login` is in `browserLoginSince`; an older one stops on the unknown flag with no event. What ends the use of a network has to sign the machine out of the server it joined, which the profile may no longer name (a pull changed or deleted it): the record in `signin.json` does, `settleVPNMachine` checks it at every start and `sweepVPNMachines` after a pull. A start does that inside `Options.Before`, where it is the only one of its profile; anything else takes `settleIdleVPN`, for a start that waits for the browser already has a state directory and no record. An app from before 1.9 drops the `login` field when it saves a profile, so no login and no key credential means the browser (`vpnLoginOf`). The plugin's `--logout` runs without a stdin, so it must not take an ended stdin for a closed app.

---

# Archive

Traps that aren't actively biting anymore but stay useful when modifying
the relevant subsystem. Cross-reference when working in the named module.

## RDM importer

### Jump-only entry skip
Before pass3 creates connection rows, the importer flags entries
whose `Group + "\" + Name` matches an existing folder path. Those
entries (e.g. "proxy" sitting next to a "proxy/" folder) are
registered in `connByName` for VPN resolution but NOT created as
standalone connections. Without this skip the tree ends up with a
phantom connection alongside its own folder of children.

A folder is only flagged as "existing" if some other entry's `Group`
references it, so a lone entry with no same-named children stays a
normal connection.

### Username location for key entries
`PrivateKeyOverrideUsername` (added to the Credentials struct)
carries the username for key-type RDM entries. Their `UserName`
field is empty; the importer reads from
`PrivateKeyOverrideUsername` instead.

### `PVE.VPNGroupName` and `Terminal.SSHGateways[]`
RDM's VPN reference shape is split across two field positions
depending on the entry vintage. The importer handles both. If you
see jump-host wiring break after a new RDM dump, check whether
either field shape changed.

---

## Wails v2 → v3 port history

### Autogenerated bindings location moved
v2 emitted into `frontend/wailsjs/`; v3 emits into
`frontend/bindings/`. The v2 path is gone. Strict-TS friction with
the autogenerated `convertValues` member persists in v3 - `api.ts`
still casts at the boundary.

### v3 dialog API split
v3 alpha.95 split open/save dialog builders;
`SaveFileDialogStruct` has no `SetTitle`. Save uses `SetMessage(...)`
instead. The shim in `wails3_runtime.go` papers over it.

### Wails v2 `EventsEmit` shape compatibility
The frontend `wailsRuntime.ts` shim was originally written so v2
subscription sites could survive the v3 wrapping (`WailsEvent.data`).
That shim now ships with the main branch as well - don't remove it.

### Promise<T | null> for pointer returns
v3 binding generator declares Go pointer returns as
`Promise<T | null>` because nil maps to JS null. `api.ts` exposes
`nn()` that throws on null and wraps the few callsites where we
deref (`sshConnect`, `connectionsCreate` etc).

### WSL GTK4 fragility
Without `WEBKIT_DISABLE_DMABUF_RENDERER=1` the webview either blanks
or the process hangs at start. `GDK_BACKEND=x11` forces X11 via
WSLg. Native Windows build doesn't hit this.

### `build/ios` placeholder breaks `go build ./...`
`build/ios/main_ios.go` depends on iOS-only files. Use `go build .`
(root only) or `task <os>:build`.

### Drag-out-of-window uses dragover heartbeat, not dragleave
`dragleave` fires whenever the pointer enters a child of the
listening node - can't be trusted to mean "left the container". We
track a timestamp on every `dragover` on the tabbar; when no event
has arrived in ~80ms while a tab drag is in flight, treat the
gesture as "dropped outside". See commit `0ea8394`.

### Windows tray icon needs `.ico`, not `.png`
`tray.SetIcon([]byte)` accepts raw image bytes by docs, but the
alpha.95 Windows backend silently drops PNGs or shows a blank
notification-area slot. Embed `build/windows/icon.ico` (real
multi-size .ico) for the tray to show. Other platforms haven't been
smoke-tested.

### Detached tab id is stable across reconstructions
Detached window's `paneTabs.addTab(...)` mints a fresh tabId when
it rebuilds its pane tree on boot. The window itself is addressed
by the *original* tabId (`detached-<originalTabId>`). Drag-to-
redock has to register the drag payload under the original key,
NOT under the local fresh tabId. See commit `afc85e3`.

### Detach + redock session lifecycle
- `WindowDetachTab(tabID, sessionIDs)` opens a new window
  with URL `/?detached=<tabId>&sessions=<csv>`.
- `WindowStartTabDrag(tabID, sessions)` registers a pending
  cross-window drag payload.
- `WindowAcceptTabDrag()` pops the payload (one-shot).
- `WindowCancelTabDrag(dragID)` from the source's dragend is deferred
  (1.5s) and keyed by a per-gesture drag id. The source's dragend and
  the main window's drop reach Go within ~1ms in either order (measured
  on WebView2), so an immediate cancel threw the payload away about
  half the time; a deferred cancel keyed by tab id then killed the
  user's next attempt of the same tab. The main window accepts the drop
  anywhere (window-level handler on the `application/x-ssh-tool-tab`
  type), the tab bar on any type.
- `WindowRedockTab(...)` emits `window_redock` so the main window
  restores the tab.
- `WindowCloseSelf(name)` closes a named window without touching
  sessions.

Sessions live in the shared backend pool throughout; scrollback
survives the move (xterm scrollback is on the backend session, not
the Terminal component).

---

## Connect flow

### Initial command: CR on the local PTY, LF over SSH
The two transports terminate a line differently and the terminators are
NOT interchangeable. The local PTY path (`internal/local/local.go`) must
send `\r`: ConPTY's line reader (PowerShell, cmd) acts on CR only, and an
LF renders the command but leaves the cursor above it waiting for a real
Enter. The SSH path (`internal/ssh/session.go`) sends `\n` and always has;
a remote Unix PTY maps CR to NL anyway. `initcmd.Send` takes the
terminator as an argument for exactly this reason - do not "unify" it.

### Initial command with a delay must not run on the connect goroutine
A multi-line initial command can carry a per-line pause
(`InitialCommandLineDelayMs`, added v0.85.0) because a line like
`sudo su - deploy` replaces the shell that would read the next line.
The pause runs on its own goroutine: sending inline would leave the
terminal unusable for `delay * (lines-1)` before the user saw anything,
and on the local path `Start()` would not return so the tab would not
render. A zero delay deliberately keeps the OLD synchronous path -
no timer, no goroutine - so the default behaviour is byte-identical to
before the setting existed. The sequence is bound to the session's
lifetime (`s.closed` for SSH, `s.done` for local); without that, a
session that dies mid-sequence keeps typing into a dead PTY.
Note 0 is a real value here, not "unset": `firstNonNilU32` is correct in
the resolver only because the field is a `*uint32`, so an explicit 0
override still beats a non-zero folder value.

### Jump host JSON shape
`{kind:"none"}` or `{kind:"chain", chain:{...JumpHostSpec...}}`.
`UnmarshalJSON` also accepts the legacy Rust-era flat shape
`{kind:"chain", hostname:...}` for backwards compatibility with
vaults from before the migration. See `internal/store/models.go`.

### Initial PTY output race
`pumpOutput` goroutines start inside `Connect()` before it returns
to `SshConnect`. By the time the JS Promise resolves and Terminal
mounts + calls `EventsOn`, the shell has already emitted its prompt
- dropped. Fix: at the end of Terminal.svelte's `onMount` (after
EventsOn is wired), a 50ms `setTimeout(() => notifyResize(), 50)`
fires SIGWINCH, which causes bash/zsh to redraw the prompt line.
Do NOT remove this timeout.

### Per-connection password (migration 7)
`connections.password_vault_key` stores a vault reference (key
`conn_pass:{connectionID}`) for direct password override.
`ResolvedSettings.PasswordOverride` carries the decrypted password
to the SSH layer - it has `json:"-"` so it never appears in the
resolved-settings preview or API responses. In `session.go`
Connect(), `ssh.Password()` is appended (after any key/agent
methods) only for the last hop (target). A connection with no
credential but a password set is valid - the early
`AuthRef == nil` bail in `SshConnect` was relaxed accordingly.

### Username fallback from credential
`session.go` Connect() and `app.go SshConnect` both fall back to
`cred.DefaultUsername` when the connection/hop has no explicit
username. Required for RDM-imported credentials that carry the
username in `default_username`, not in the connection overrides.

---

## Terminal

### Pane tree is a binary tree
`PaneNode = PaneLeaf | PaneSplit`. When you split a leaf, the OLD
leaf becomes one child of the new split; we never mutate the old
object's identity. Closing collapses single-child splits
automatically.

### Paste guard intercepts at the host div in capture phase
The capture-phase listener fires BEFORE xterm's textarea consumes
the paste. Single-line clipboard (counting a lone trailing newline
as still single-line) passes through unchanged; multi-line opens
PasteGuard. Per-session opt-out is component-local state - resets
on fresh tab.

### Shift+Enter needs preventDefault, not just return false
The terminal maps Shift+Enter to ESC+CR (`\x1b\r`) - the bytes
Alt+Enter already produces, which Claude Code and similar TUIs read
as "newline, do not submit". Returning `false` from
`attachCustomKeyEventHandler` is NOT enough: xterm still emitted a
second bare CR via onData, so the PTY got ESC+CR then CR and the
trailing CR read as a submit. You MUST also
`e.preventDefault(); e.stopPropagation()` to suppress that second
CR. (Confirmed by logging onData bytes: Alt+Enter = [27,13]; the
stray [13] is the one to kill.)

### Clipboard writes must go through writeClipboard(), not navigator
The mac WKWebView refuses `navigator.clipboard.writeText` in most
contexts ("clipboard unavailable") because the app isn't a secure
context with a guaranteed user gesture - the LLM system-prompt copy
hit this. `clipboard.ts` `writeClipboard()` tries the native Go
clipboard (`api.clipboardSetText`) FIRST, then falls back to
navigator; it always works on mac. `copyText` / `copySensitive`
route through it. Any new copy button must use one of those, never
raw `navigator.clipboard.writeText`. (The terminal selection copy
happened to work via navigator because the pane has focus, but it
was switched to writeClipboard too for consistency.)

### macOS notifications need a signed .app (UNErrorDomain error 1)
`RequestNotificationAuthorization` fails with `UNErrorDomain error 1`
(not-allowed) for an unsigned `.app` or a bare `bin/` binary - the
Wails notifier's `Startup` also refuses a binary with no bundle
identifier outright. There is NO code fix: macOS notifications
require the `.app` to be code-signed + notarized with an Apple
Developer ID, and the user to grant permission in System Settings.
The auth failure is logged best-effort and does not break anything
else (`SendNotification` just no-ops after). Windows/Linux are
unaffected.

---

## Dynamic inventory

### Provider config carries credential reference, not secret
`Manager.resolveSecrets` reads `api_token_credential_id` from the
config, looks up the credential, pulls the vault secret, and
inlines it as `api_token_secret` (plus `api_token_id` if the
credential has a token id - Hetzner doesn't). The on-disk config
keeps only the credential id. Providers stay unaware of the
indirection.

### Hostname source picker (Hetzner)
Hetzner has no DNS auto-record. The config has `hostname_source`:
`"name"` / `"public_ipv4"` / `"private_ipv4"`. `pickHetznerHostname`
falls back to name if the requested IP is missing.

### Proxmox cluster load-balancer
`/cluster/resources` returns the whole cluster regardless of which
node answers, so a single URL is sufficient - no per-node failover
logic needed.

### Dynamic entries don't persist as connections
`SshConnectDynamic` constructs a synthetic `store.Connection` in
memory from the cached entry + the dynamic folder's inherit
cascade, then runs through the standard resolver. No persistent
connection row is created. Tab connection_id is `dyn:<entryID>`.

### The dynamic connect path has its own close hook - keep it in sync
`sshConnectDynamicInternal` registers a `SetOnClose` of its own
(app.go, near the `dyn:<entryID>` wiring) rather than sharing one
with `SshConnect`. It is a near-copy: forwards teardown, MCP grant,
recording cleanup, pool remove, share end, wg release, meta delete,
foreground-service sync, auto-reconnect. "Near" is the trap - it was
missing the broadcast-group eviction that the other two close paths
(saved connection, local shell) both had.

The symptom was a badge that never went down. Broadcast 24 dynamic
sessions, send Ctrl-D to end them all, and every id stayed a group
member: the status bar kept showing `24`, and the Broadcast Manager
read `24 of 1 selected` - 24 ghosts against one live session. Nothing
crashed, because fan-out to a missing session id is a no-op; the state
was simply wrong forever.

The eviction now lives in one place, `evictFromBroadcastGroups`, and
all three hooks call it. Two tests in `app_broadcast_evict_test.go`
hold that line by parsing app.go: one asserts every `SetOnClose`
literal calls the helper, the other rejects a new inline
`delete(g, id)` over `a.broadcastGroups` outside the helper and the
`Broadcast*` IPC. A fourth close path that forgets fails the build,
not the user's status bar.

Rule for anything session-scoped: if you add cleanup to one close
hook, grep for `SetOnClose` and check you did not just create a
third copy that will drift.

### Ansible inventory: `-J` is the shorthand for ProxyJump
The ProxyJump regex only knew the long `-o ProxyJump=` form
originally, so inventories using the short `-J root@bastion`
(very common form in `ansible_ssh_extra_args`) silently fell
through and the user had to add the bastion chain manually.
`AnsibleParseJumpHosts` now tries `-J`, then `ProxyJump=`,
then `ProxyCommand=ssh -W`.

### Ansible jump credential needs explicit pick
Target host credentials almost never authenticate against the
bastion. The Ansible inventory file carries the jump *host*
but not its credentials, so the dynamic folder config gets a
**Jump host credential** picker (`jump_credential_id`). The
backend stamps that credential onto every parsed hop's
`AuthRef` at connect time. Without it the connect through a
bastion fails with "no auth method".

### Ansible host kind: `server`, not `guest_vm`
First version of the parser marked every Ansible host as
`KindGuestVM` so it landed in the "Guests" bucket alongside
cloud VMs. Wrong - Ansible has no hypervisor concept and the
"VM" badge was misleading. New `KindServer` ("server") buckets
them under "Hosts" with the same tower icon plain SSH
connections use.

---

## Multi-window

### Detached window close disconnects sessions
The detached window's close handler iterates its owned sessions
and calls `SshDisconnect`. The session count in the main window
then decrements via the existing `session_state` event.

### Visible counter is liveCount, not raw tab count
Terminal counter in the top bar reads `liveCount` from
SessionStore, not `tabs.length`. Otherwise closed/dead tabs that
hung around in the pool would still inflate the badge.

### Detach / redock must ship the full pane tree, not session IDs
Original detach IPC sent only a comma-separated list of session
IDs. The detached window then rebuilt the tab via `addTab()`
once per session, which flattened every split pane into its own
flat tab; redock did the same in reverse and the layout was
lost forever. Detach + redock now ship a URL-safe base64 JSON
blob of the full `PaneTab` (title, pane tree, group meta)
alongside the session list; both ends prefer the blob and fall
back to flat reconstruction only when it's missing. Internal
pane / split / tab ids are regenerated on restore so the moved
tab can't collide with ids already in the destination window.

---

## Misc

### A counter that stands for many sessions shows the loudest one
The status-bar MCP and share counters each collapse several sessions into
one number. Both were fixed colours (blue / green) regardless of what the
sessions behind them allowed, so "3" looked identical whether all three
were read-only or one was auto-running commands - the calmest possible
reading of the riskiest possible state. They now take the loudest grant
among their members: `mcpShared.highestLevel` folds the map with
`loudestMcpLevel` (mcpLevel.ts, which owns the severity order and ranks
an unrecognised level at the BOTTOM so a string from a newer build can
never mask one this build understands), and `shareShared.anyControlled`
reports whether any guest can type.

Keep the two title helpers apart: `mcpLevelTitle` describes exactly one
session's own grant (pane header, tab badge), `mcpCounterTitle` describes
n sessions summarised by their loudest. Swapping them silently produces a
tooltip that under-reports.

### Windows auto-update: CREATE_NO_WINDOW, not DETACHED_PROCESS
The helper `.cmd` that swaps the running .exe used to be spawned
with `DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP`. After every
auto-update a stray CMD window stayed on the user's desktop.
DETACHED_PROCESS only severs the *parent's* console; when we
exec'd `cmd.exe` (a console-subsystem binary), cmd allocated its
own console because none was inheritable. Swapped to
`CREATE_NO_WINDOW | CREATE_NEW_PROCESS_GROUP` so the window-less
behaviour is the actual flag, not a side effect.

### A downloaded update the user never restarted into was lost
Windows cannot overwrite its own running .exe, so `Download`
stages `ssh-tool.exe.new` and writes an apply `.cmd` that swaps
it in after the process exits. The path to that script lived only
in `App.updateApplyScript` - in memory. Download, then close the
app instead of clicking "Restart and install", and the next
launch started the OLD binary knowing nothing about the staged
one: the update check offered the same version again and the user
re-downloaded the whole binary, forever.

`internal/updater/staged.go` writes a sidecar
(`ssh-tool-update.json`, next to the exe) recording the staged
path, script and digest. `applyPendingUpdate()` in
`main_desktop.go` consumes it at launch - after the relaunch
handshake, so an update child does not re-apply what it just
installed, and before the store or window exist, so the swap sees
a binary held only by this process. `PendingStaged()` re-hashes
the staged file rather than trusting the manifest: a truncated
download swapped over a working exe leaves the user with nothing
that runs, which is the one failure this pipeline must not have.

`DownloadUpdate` also checks for a valid staged copy of the same
version first and returns it instead of re-fetching ~40 MB.

### Testing the updater without publishing a release
The update path is the one feature you cannot test the normal way:
exercising it needs a published newer release AND an older build to
run it from, so every fix to it was untestable until after it
shipped - which is how the two bugs above survived.

`scripts/update-test-server.sh <windows|linux>` closes that. It
builds the same code twice with different stamped versions, and
serves a fake `/api/latest` matching the release server's JSON
shape. `resolveLatestRelease` skips GitHub entirely when the
`update_check_base_url` setting is set, so pointing the old build
at the script's URL runs the real check -> download -> stage ->
apply -> relaunch path against unreleased code.

Two traps the script already handles: the asset key must be exactly
`GOOS-GOARCH` (`platformAssetKey()`), or the client unmarshals a
release with no downloadable asset and reports "no downloadable
asset for this platform"; and Linux builds need `CGO_ENABLED=1`
for GTK/WebKit while the Windows build is pure Go and
cross-compiles from Linux.

Remember to delete the `update_check_base_url` row afterwards, or
the app keeps checking a server that is no longer running.

### "Restart and install" did not restart on Linux/macOS
`updater.Apply` is a no-op off Windows (the rename already
happened during `Download`, since Unix allows renaming a running
binary), and `ApplyUpdate` then just called `os.Exit(0)`. The
button labelled "The app will close and relaunch" closed the app
and never came back - the user had to find the icon again.
`ApplyUpdate` now calls `relaunchApp()` on non-Windows, which
already handles the pieces this needs: `SSH_TOOL_WAIT_PID` so the
child waits for store.db to be released, and `setsid` so it
survives the systemd scope teardown that `Quit()` triggers on
Linux. `relaunchApp` returns nil without quitting when `a.app` is
unset, so a delayed hard exit backs it up - otherwise that path
leaves two instances running.

### "Follow system" theme resolves in JS, not CSS
The UI theme is a class on `<html>` (`theme-light` / `theme-hc`), not
a `prefers-color-scheme` media query, so "follow system" cannot be a
CSS rule - it has to resolve to a palette before any class is
toggled. `uiTheme.ts` keeps the two ideas apart: `UITheme` is what
the user picked (including `"system"`), `ResolvedTheme` is what gets
painted. `resolveTheme()` maps one to the other. Nothing downstream
knows `"system"` exists, and there is deliberately no
`theme-system` class to accidentally match.

Resolution reads `matchMedia("(prefers-color-scheme: dark)")`, which
every desktop webview forwards from the OS - with caveats:

- **Windows**: WebView2 follows the *app* mode setting, which is a
  separate toggle from *Windows* mode in Personalization > Colors.
  App light + system dark gives a light app, correctly.
- **Linux**: WebKitGTK reads the GTK / GNOME color-scheme. GNOME 42+
  is fine; an older desktop (or `color-scheme: default`, which is
  what a bare WSL session reports) may resolve light.
- **macOS**: WKWebView follows Appearance including Auto.

An unsupported or failed query resolves to **dark**, not light: dark
is the app's own default, so a failure keeps the user where they
were instead of flipping them.

If a platform turns out to report wrongly, Wails has native
detection to fall back on - `application.Env.IsDarkMode()` plus the
`events.Common.SystemThemeChanged` application event (D-Bus on
Linux, registry on Windows). That is a Go IPC hop plus a bindings
regen, so it is not worth reaching for unless matchMedia is actually
observed to be wrong.

Terminal colours are a separate preference and deliberately do NOT
follow the app theme: a terminal scheme is picked for contrast
against shell output, not to match window chrome.

### Concurrent connects on one opkssh credential each start a login
`EnsureFreshCert` read the vault, decided a refresh was needed, and ran
the browser OIDC flow with nothing serialising it. Connecting N hosts
that inherit one opkssh credential therefore started N logins: every
connect read the vault before any of them had written a cert back, so
all N decided to refresh. Only the first could bind the OIDC callback
port; the rest died with `bind: address already in use` - each having
opened its own browser tab first. 25 dynamic hosts meant 25 tabs and
24 failed connects.

The logs make the fix obvious: once one login lands, every later host
logs `cert age 10s, no refresh needed` and authenticates fine. One
login was always enough.

`certLoginLock(credentialID)` serialises it. Two things about it:

- The lock must cover the vault READ, not just the login. Releasing
  it after the browser flow but before `vault.Put` lets the next
  waiter re-read a still-empty vault and log in again - the original
  bug with extra steps.
- Keyed per credential, so unrelated credentials still authenticate
  concurrently. A slow browser login for one must not stall connects
  using another.

The lock is a channel, not a `sync.Mutex`, because it must be
waitable with a context. A goroutine blocked in `Mutex.Lock()` cannot
be released by cancelling its context - and the holder here may be
sitting out an OIDC login timeout for a browser tab the user
already closed. With a plain mutex every queued connect showed
"Connecting..." behind a Cancel button that could not do anything.
`lockCtx` selects on the lock and `ctx.Done()`, so Cancel works while
waiting. It also checks `ctx.Err()` first, so an already-cancelled
connect never jumps a free lock and opens a browser tab of its own.

A locked vault silently threw the cert away. `vault.Put` refuses while
the vault is locked - correctly, since a secret the user typed must not
end up living only in RAM - but `EnsureFreshCert` discarded the error
with `_ =`. So the freshly issued cert was never stored, the next
connect on that credential found an empty vault, and opened the browser
again. With a locked vault, connecting a folder of hosts asked for one
sign-in per host, defeating the single-flight lock entirely (the log
gives it away: a different cert fingerprint per host). It also broke
cancellation, because each host then formed its own one-member login
party.

`vault.PutEphemeral` is the fallback: memory-mirror only, invisible as
such to `Get`, gone on restart. That lifetime is right for an opkssh
cert - regenerable material from an interactive login, not something
the user typed. The errors are logged now instead of dropped.

So with a locked vault the working state is one sign-in per app RUN
(not per host, which was the bug), and it does not survive a restart.
Unlocking the vault is what makes a cert persist for its full validity.
Worth knowing because a cert sitting in ~/.ssh is NOT a workaround for
a locked vault: nothing reads certs from disk. `KeyBasename` survives
in OpksshConfig from the old shell-out implementation and is unused -
key and cert live only in the vault.

Cancelling has a second problem the lock alone does not solve: the user
cannot tell WHICH host owns the browser tab. They see a row of hosts on
"Connecting..." and press Cancel on whichever one they are looking at,
which is almost never the one performing the login. Cancelling a waiter
frees that waiter and leaves the login running - holding the lock and
the callback port for the rest of its login timeout.

So the login does not run on the winning connect's context. It runs on
a per-credential `loginParty` context, refcounted over everyone
interested (the performer plus every queued waiter) and cancelled when
the LAST one leaves. Cancel one host and the others still get their
cert; cancel all of them and the browser flow is abandoned at once.
Join the party BEFORE queuing on the lock, or a waiter would not count
as interested while it waits.

The performer's own cancellation still has to reach the login, though:
its ctx is not the party ctx, so cancelling the very host that opened
the browser did nothing - the most natural thing for a user to try,
since that is the host they were looking at when the tab appeared.
`bridgeCancel` joins the two: the login ends if EITHER the party is
cancelled or this connect is.

Cancelling the performer ABANDONS the whole party rather than just
dropping that member. Merely dropping out frees the lock, and the next
waiter starts a fresh login - so cancelling four queued hosts took four
cancels and opened four browser tabs, each one handing the sign-in to
the next host in line. Cancel means the user does not want to sign in,
not that they want a different host to ask them. Waiters therefore
re-check `partyAbandoned` after acquiring the lock and report
"sign-in was cancelled" instead of inheriting the flow. The abandoned
party is removed from the map, so a later Connect builds a clean one.

The wait itself is also reported now: `tryLock` distinguishes an
uncontended acquire from one about to block, and a blocking one logs
and pushes a "Waiting for browser sign-in" progress stage. Without it
a queued connect is completely silent - which read as "nothing
happened, the button does nothing".

Related: the dynamic-entry view had no Cancel button at all, so a
dynamic host stuck on login could not be aborted from the UI even
though the backend had registered a cancel handle for it. The key it
registers under is the synthetic `dyn:<entryID>`, which is what
`DynamicEntryDetail` derives - matching by construction, but worth
knowing if either side changes (MCP uses a different, longer form;
see `uiConnectionID`).

### xterm swallows Ctrl+Tab / Ctrl+1..9
xterm.js' `attachCustomKeyEventHandler` defaults to returning
true (let xterm handle the key) for combos without a named
binding. Tab cycle / number-jump shortcuts therefore never
bubbled up to the window-level handler in `App.svelte` while a
terminal had focus. Terminal.svelte now explicitly returns false
for `Ctrl+Tab`, `Ctrl+1..9`, and `Ctrl+Shift+W/T` so the global
handler gets them.

On Linux GTK4 also binds Ctrl+Tab / Ctrl+Shift+Tab on the window to
focus navigation, and runs it even when the page handled the keydown:
the tab switched, but GTK focus left the WebView and the next
keystrokes were lost until a second Ctrl+Tab. `tabkey_linux.go` takes
both combos in a capture-phase key controller on the GtkWindow and
sends `tab_cycle_key` to that window instead; on Linux the page never
sees the keydown.

### Tab switch leaves focus on the previous tab's xterm
Activating a new tab via shortcut or click flips
`.tab-content.active` in the DOM but doesn't move focus - the
previous tab's `.xterm-helper-textarea` keeps it, so keystrokes
go nowhere visible. Shared `focusActivePane()` helper
(`paneFocus.ts`) waits two `requestAnimationFrame` hops (display
flip + xterm settle) then targets the textarea inside
`.tab-content.active .term-wrap.active`. Selector must include
the `.tab-content` gate - every Terminal component renders
`.term-wrap.active` because pane focus is per-pane and unrelated
to which tab is shown.

Not every tab is a terminal. A VNC tab's keyboard target is the
noVNC canvas (`.vnc-screen canvas`, `tabIndex -1` so it is
focusable only programmatically), and when the helper only knew
about xterm the console was not merely left unfocused - focus
STAYED on the previous tab's terminal, so typing at a console
went into another host's shell. The helper now falls back to the
canvas, and to blurring a stale xterm textarea when the active
tab has neither (a console still connecting, or showing its
password form). The canvas does not exist until RFB connects, so
`VncPane.onConnect` also calls `rfb.focus()` - guarded by
`isVisible()`, or a background tab completing its handshake
would steal the keyboard.

### QuickPalette modal stopPropagation killed its own nav
The palette stops keydown propagation on its modal so typed
input doesn't trigger global shortcuts (Ctrl+K, tab cycle, …).
That same stop also blocked the palette's own
`svelte:window onkeydown` listener - Arrow / Enter / Esc no
longer worked once focus was inside the search input. Nav now
runs inside the modal's keydown handler directly; the window
subscription was dropped.

### Argon2id was loosened from OWASP defaults
m=19MiB / t=2 / p=1 (interactive). OWASP recommends m=64MiB; that
took 10+s on WSL2 to derive. Threat model is a local file with
0600 perms, not offline brute force at attacker scale.

### Rotating log file
`DataDir/logs/app.log` (5 MiB, three historical files retained).
Path shown in Settings → Logs. `log_file.go` sets a MultiWriter
fanning into stderr + ring buffer + file. Per-process, single-
writer - don't run two app instances against the same log dir.

### Global `text-align: center` was inherited into tree rows
From `src/style.css` (Wails template default), made short names
look centered and the indent unreadable. Now `text-align: left`
explicitly on tree rows.

### Connect error visibility
DetailPane.svelte connect errors auto-scroll into view and have
`.connect-err` styling. `connectErrors.ts` maps 10+ Go/SSH error
substrings to friendly summary + hint; raw error hidden behind a
`<details>` toggle. Hop-prefix recognition ("Failed at jump host
bastion1") preserves which hop failed.

### tcpdump capture lives above the pane tree, not inside it
PaneNode is rebuilt on every layout mutation (split, SFTP-split,
closing one side of a split, drag, redock - all go through
`replaceLeaf`, which creates fresh split nodes). Anything
capture-related mounted inside that subtree dies on the rebuild.
So the tcpdump overlay is mounted once per session in
`TerminalArea` (above the tree), keyed by the stable `sessionId`,
and tracked in a window-local store (`tcpdumpStore.svelte.ts`).
PaneNode only reads the store for its toolbar icon. The capture
itself is a backend goroutine keyed by session, independent of
any window - `App.tcpdumpBySession` lets a window that received a
session via detach re-attach (`TcpdumpActiveForSession` +
`TcpdumpSnapshot`) instead of starting a second capture. The
modal's `onDestroy` deliberately does NOT stop the backend
capture (an unmount is usually a detach); only the explicit ✕
(`closeCapture`) does.

### tcpdump store: two version counters, not one
`tcpdumpStore` bumps `membershipVersion` on open/minimize/close
and `statsVersion` on setStats - separately. The mounted modal
pushes stats from an `$effect` on every render; if that bump also
invalidated the host's mount list, the host would re-render the
modal, re-running its effect, calling setStats again → infinite
loop (`effect_update_depth_exceeded`, which freezes the whole UI
mid-render). Mount/mode consumers read membershipVersion; stats
consumers (chip / status bar) read statsVersion; neither crosses.
setStats also guards against no-op equal-value writes.

### rAF is paused while a tab/modal is hidden
`requestAnimationFrame` doesn't fire when the element is
`display:none` (minimised modal) or the browser tab is
backgrounded. TcpdumpModal's packet flush coalesces via rAF, so a
minimised capture would queue packets that never flush. Fixed
with a `setTimeout(250)` fallback alongside the rAF - whichever
lands first flushes and cancels the other.

### tcpdump TCP flag parsing needs the proto fixed up
tcpdump prints TCP packets as `... 443: Flags [S], ...` with no
literal "tcp" token, so `ParseTcpdumpLine`'s L4-word capture used
to land on "Flags" and fall back to proto "ip". The insight
analyzer switches on `p.Proto`, so half-open / RST detectors
never ran on real captures. `Flags [` is now treated as an
unambiguous TCP marker in the parser. The plain unit tests built
`ParsedPacket` structs by hand and missed this; the integ tests
feed real tcpdump lines through the actual parser to catch it.

### tcpdump DHCP decode rejects mislabeled non-BOOTP
PacketCable / DOCSIS MTA provisioning rides UDP port 67 (the DHCP
app reuses 67 as source when forwarding to a collector), so
tcpdump labels it BOOTP/DHCP and prints garbage: op `unknown
(0xNN)`, `htype/hlen/hops 136`, scrambled IPs, one repeated xid
(which collapsed into a fake DORA with a dozen "Reply" stages).
`decodeDHCP` bails when the header shows a non-Ethernet htype/hlen
or an unknown op - the filter is on header content, NOT port, so
genuine DHCP on a non-standard port still decodes.

### tcpdump insight analyzer must evict flows (continuous-capture leak)
`InsightAnalyzer` keeps per-flow tracking state in `flows`
(keyed by the 4-tuple) and a `seen` de-dupe set. Both used to grow
without bound: a continuous capture on a busy host sees a new
ephemeral-port 4-tuple for every short-lived connection, so the
maps ballooned to multiple GB within seconds. Fixed by stamping
`lastSeen` on each flow, evicting flows idle past `flowIdleTTL`
(30s) in `Sweep` (already on a 1s ticker), and hard-capping both
maps (`maxFlows` / `maxSeen` = 20000) with oldest-first eviction
in `Observe` as a backstop. The ring buffer and the frontend
packet list were already capped - the analyzer was the one
unbounded structure. Regression guard:
`TestFlowTableBoundedUnderManyFlows` /
`TestIdleFlowsEvictedOnSweep`.

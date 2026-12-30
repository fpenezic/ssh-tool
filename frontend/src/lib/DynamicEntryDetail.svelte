<script module lang="ts">
  // The order of the saves of "Use in the local shell", for all pages: one that
  // is still to be written when its page closes must not undo a later pick.
  const shellRevs: Record<string, number> = {};
  let shellSaves = Promise.resolve();
</script>

<script lang="ts">
  import { askOpen } from "./askOpen";
  import { untrack } from "svelte";
  import { tree, credentials, selection, sessions, paneTabs, view } from "./stores.svelte";
  import { connectionActions, withTakeover } from "./connectionActions.svelte";
  import { connectionCheck } from "./connectionCheck.svelte";
  import { api } from "./api";
  import { isMobile } from "./platform";
  import {
    IconGlobe, IconX, dynamicEntryIcon,
    IconHost, IconUser, IconLock, IconClipboardCopy, IconTerminal, IconFolder,
  } from "./iconMap";
  import { sshHostModal, ownSshHost } from "./sshHostModal.svelte.ts";
  import { dynRef } from "./jumpRefs";
  import { explain as explainConnectError, unwrapRaw as unwrapConnectErr, errMsg } from "./connectErrors";
  import { toast } from "./toast.svelte";
  import { copyText, copySensitive, writeClipboard } from "./clipboard";
  import { showPrompt } from "./promptModal.svelte.ts";
  import { showConfirm } from "./confirmModal.svelte.ts";
  import PasswordInput from "./PasswordInput.svelte";
  import TriState from "./TriState.svelte";
  import { decodeBool, encodeBool, type TriValue } from "./triState";
  import { shellNameOf, shellReachInherited } from "./shellReach";
  import { shellSshSetting } from "./shellReach.svelte";
  import PortForwards from "./PortForwards.svelte";

  interface Props {
    folderId: string;
    entryId: string;
  }
  let { folderId, entryId }: Props = $props();

  // Pull the last connect-error for this dynamic entry out of the
  // shared connectionActions store. Same source the tree's double-
  // click path writes into, so the panel reflects failures from
  // both the in-pane Connect button AND tree double-click.
  const synthConnId = $derived("dyn:" + entryId);
  const connectErr = $derived(
    connectionActions.lastConnectError[synthConnId]?.message ?? null,
  );

  // Per-attempt override knobs - see DetailPane.svelte for the
  // same UX on regular connections.
  let overrideCredId = $state<string>("");
  let overrideUsername = $state<string>("");
  let overridePassword = $state<string>("");
  let overrideJumpHost = $state<string>("");
  let overrideJumpCredId = $state<string>("");
  let showOverride = $state(false);
  // Store the override's credential / username for this host after a
  // successful connect (dynamic_entry_prefs).
  let rememberOverride = $state(false);

  // What is remembered for this host. Reloaded when the entry changes and
  // whenever a connect to it ends (the username prompt can remember too).
  let pref = $state<{ username: string; credential_id: string } | null>(null);
  // A password saved at the connect prompt (in the vault, not in pref).
  // "unknown" while the vault is locked: it cannot be read then.
  let hasPass = $state<"yes" | "no" | "unknown">("no");
  // A Forget that failed (vault locked): the section stays with its button
  // for the retry after the unlock, even while presence reads "unknown".
  let forgetRetry = $state(false);
  // Bumped by every read and every write: a read that started before a
  // newer read or a Forget / Remember must not put its stale result back.
  let prefGen = 0;
  async function loadPref() {
    const id = entryId;
    const gen = ++prefGen;
    try {
      const [p, hp] = await Promise.all([api.dynamicEntryPrefGet(id), api.dynamicEntryHasPassword(id)]);
      if (gen === prefGen && id === entryId) {
        pref = p && (p.username || p.credential_id) ? p : null;
        hasPass = hp;
      }
    } catch {
      // A failed read leaves presence unknown, so a Forget still tries
      // the password.
      if (gen === prefGen && id === entryId) { pref = null; hasPass = "unknown"; }
    }
  }
  $effect(() => {
    void entryId;
    forgetRetry = false;
    // The pane is reused for the next host: the override draft (and what
    // was filled in from the last host's remembered settings) belongs to
    // the host it was typed for. The fields fill again from this host's.
    untrack(() => {
      overrideCredId = "";
      overrideUsername = "";
      overridePassword = "";
      overrideJumpHost = "";
      overrideJumpCredId = "";
      rememberOverride = false;
      prefilledFor = "";
      // A pref read for the last host must not be shown for this one.
      pref = null;
      hasPass = "no";
    });
  });
  $effect(() => {
    void entryId;
    void inFlight;
    if (!inFlight) untrack(() => void loadPref());
  });
  // Opening the override panel shows what is remembered for this host in its
  // fields, so the panel reads as "these are the settings" and Save can edit
  // them. Only empty fields are filled (a pref that loads late never
  // overwrites typing); once per opening and host.
  let prefilledFor = "";
  $effect(() => {
    if (!showOverride) { prefilledFor = ""; return; }
    const p = pref;
    const id = entryId;
    untrack(() => {
      if (!p || prefilledFor === id) return;
      prefilledFor = id;
      if (!overrideCredId && p.credential_id) overrideCredId = p.credential_id;
      if (!overrideUsername.trim() && p.username) overrideUsername = p.username;
    });
  });
  // The fields differ from what is remembered: Save has something to do and
  // Connect is a real override.
  const overrideDiffers = $derived(
    (overrideCredId || "") !== (pref?.credential_id || "") || overrideUsername.trim() !== (pref?.username || ""),
  );
  let savingPref = $state(false);
  // Store the credential + username shown now, without connecting. Empty
  // fields clear that part (normal resolution: Ansible vars, then the
  // folder). A saved password is left alone; Forget clears that.
  async function savePref() {
    const id = entryId;
    const user = overrideUsername.trim();
    const cid = overrideCredId;
    prefGen++;
    savingPref = true;
    try {
      await api.dynamicEntryPrefSet(id, user, cid);
      toast.ok(user || cid ? "Saved for this host" : "Cleared the remembered credential and username");
    } catch (e) {
      toast.err("Could not save: " + errMsg(e));
    } finally {
      savingPref = false;
      if (id === entryId) await loadPref();
    }
  }
  const prefCredName = $derived(
    pref?.credential_id ? (credentials.list.find((c) => c.id === pref!.credential_id)?.name ?? "(deleted credential)") : "",
  );
  async function forgetPref() {
    prefGen++;
    // The host asked about, not whichever one is selected when the first
    // write returns.
    const id = entryId;
    const hadPass = hasPass;
    const prev = pref;
    try {
      // The password first: unknown counts as present (a locked vault
      // hides it), and a locked vault refuses, so nothing is cleared and
      // Forget stays for a retry after the unlock.
      if (hadPass !== "no") await api.dynamicEntryForgetPassword(id);
      await api.dynamicEntryPrefSet(id, "", "");
      if (id === entryId) {
        // Fields filled from what was just forgotten would send it again
        // on the next Connect; typed values stay.
        if (prev && overrideCredId === prev.credential_id) overrideCredId = "";
        if (prev && overrideUsername.trim() === prev.username) overrideUsername = "";
        pref = null; hasPass = "no"; forgetRetry = false;
      }
    } catch (e) {
      if (id === entryId) forgetRetry = true;
      toast.err("Could not forget: " + errMsg(e) + " (unlock the vault and Forget again)");
    } finally {
      await loadPref();
    }
  }
  // SshConnect blocks until auth+PTY succeed (can be seconds, longer with an
  // opkssh browser flow). Without a busy state the Connect button looks idle
  // and the user taps again - especially easy to do on mobile where there's
  // no other feedback. Disable + relabel while a connect is in flight.
  let connecting = $state(false);
  // In-flight state comes from the store, not a local flag, so this pane
  // reflects a connect started anywhere - tree double-click, multi-select,
  // or this pane's own button. A local flag only ever knew about the last.
  const storeStage = $derived(connectionActions.connectStage[synthConnId]);
  const inFlight = $derived(connecting || storeStage !== undefined);


  // SSH-capable credentials only (password/key/agent/opkssh) for
  // the jump host picker.
  const sshCreds = $derived(
    credentials.list.filter(
      (c) => c.kind === "password" || c.kind === "key" || c.kind === "agent" || c.kind === "opkssh",
    ),
  );

  const folder = $derived.by(() => {
    void tree.version;
    return tree.folderById(folderId);
  });
  const meta = $derived.by(() => {
    void tree.version;
    return tree.dynamicFolders[folderId] ?? null;
  });
  const sshConfigPath = $derived(String(tree.dynamicFolders[folderId]?.config?.path ?? "").trim() || "~/.ssh/config");
  const entry = $derived.by(() => {
    void tree.version;
    const list = tree.dynamicEntries[folderId] ?? [];
    return list.find((e) => e.id === entryId) ?? null;
  });
  const provider = $derived(meta?.provider ?? "");
  // What an empty jump host field means here: only two providers bring
  // jump hosts of their own.
  const jumpBlank = $derived(
    provider === "ansible" ? "(leave blank to use the inventory's)"
    : provider === "ssh_config" ? "(leave blank to use the ssh config's)"
    : "(leave blank to use the folder's)",
  );
  // Where in the user's files the host is written. Read again with every
  // refresh of the folder, as lines move.
  let place = $state<{ path: string; line: number } | null>(null);
  let placeOf = "";
  $effect(() => {
    const [fid, name] = provider === "ssh_config" && entry && !ownSshHost(entry) ? [folderId, entry.external_id] : ["", ""];
    let gone = false;
    if (fid + "/" + name !== placeOf) place = null;
    placeOf = fid + "/" + name;
    if (name) api.sshConfigHostPlace(fid, name).then((p) => { if (!gone) place = p; }, () => { if (!gone) place = null; });
    return () => { gone = true; };
  });
  // Disabled on its own (toggled here) or through a folder above it.
  const ownOff = $derived(!!entry?.disabled);
  const folderOff = $derived(tree.isFolderDisabled(folderId));

  // Saved as it is picked, like Disable. What was picked shows until the list is
  // read again.
  let shellPicks = $state<Record<string, TriValue>>({});
  const shellValue = $derived(shellPicks[entryId] ?? encodeBool(entry?.shell_ssh));
  const shellInherited = $derived(shellReachInherited(undefined, tree.foldersAbove(folderId)));
  function setShell(value: TriValue) {
    const id = entryId, fid = folderId;
    const rev = (shellRevs[id] = (shellRevs[id] ?? 0) + 1);
    shellPicks[id] = value;
    // In order, and only what is still picked a moment later: the arrow keys
    // pass On on the way from Inherit to Off.
    const settled = new Promise((r) => setTimeout(r, 300));
    shellSaves = shellSaves.then(async () => {
      await settled;
      if (shellRevs[id] !== rev) return;
      try {
        await api.dynamicEntrySetShell(id, value);
        // Also when the list below cannot be read just now.
        const saved = tree.dynamicEntries[fid]?.find((e) => e.id === id);
        if (saved) saved.shell_ssh = decodeBool(value);
        await tree.loadDynamicEntries(fid);
      } catch (e) {
        toast.err(`Not saved: ${errMsg(e)}`);
      }
      if (shellRevs[id] === rev) delete shellPicks[id];
    });
  }
  const shellNote = $derived.by(() => {
    if (shellName) return `There it is: ssh ${shellName}`;
    if (ownOff || folderOff) return "Not while it is disabled.";
    if (!(decodeBool(shellValue) ?? shellInherited.value)) return "Left out of the local shell.";
    if (!shellSshSetting.on) return "Needs Connections in the local shell on in Settings > Shells.";
    const namesake = tree.dynamicEntries[folderId]?.some((e) => e.id !== entryId && shellNameOf(e.name) === shellNameOf(entry?.name ?? "") && (e.disabled || e.shell_ssh === false));
    return namesake && shellValue !== "on" ? "Another host with this name is left out. Pick On to give the name to this one." : "";
  });
  // What the local shell calls this host.
  let shellName = $state("");
  $effect(() => {
    const id = entryId;
    void entry?.shell_ssh;
    void entry?.disabled;
    void tree.folders;
    void shellSshSetting.changes;
    shellName = "";
    if (isMobile) return;
    if (untrack(() => shellSshSetting.on) === null) { // Settings has not been open yet
      api.settingsGet("shell_ssh").then((v) => { shellSshSetting.on ??= v === "true"; }).catch(console.warn);
    }
    let stale = false;
    api.shellSshName("dyn:" + id).then((n) => { if (!stale) shellName = n; }).catch(console.warn);
    return () => { stale = true; };
  });

  // ----- provider-specific decoders -----
  // Proxmox raw is the cluster/resources row (type, node, vmid, tags,
  // maxcpu, maxmem, maxdisk, cpu/mem/disk current, uptime).
  type Facts = Array<{ label: string; value: string; mono?: boolean }>;

  const facts = $derived.by<Facts>(() => {
    if (!entry) return [];
    const out: Facts = [];
    out.push({ label: "Name", value: entry.name });
    out.push({ label: "Hostname", value: entry.hostname, mono: true });
    // Skip Status for providers that don't have one (Ansible static
    // inventory has no running/stopped notion); cloud providers fill
    // it with "running" / "stopped" and benefit from showing it.
    if (entry.status) {
      out.push({ label: "Status", value: entry.status });
    }
    out.push({ label: "Kind", value: humanKind(entry.kind) });
    const r = (entry.raw ?? {}) as any;
    if (provider === "proxmox") {
      if (r.type) out.push({ label: "Resource type", value: r.type, mono: true });
      if (r.node) out.push({ label: "Hosting node", value: r.node, mono: true });
      if (r.vmid) out.push({ label: "VMID", value: String(r.vmid), mono: true });
      if (r.maxcpu) out.push({ label: "vCPUs", value: String(r.maxcpu) });
      if (r.maxmem) out.push({ label: "Memory", value: humanBytes(r.maxmem) });
      if (r.maxdisk) out.push({ label: "Disk", value: humanBytes(r.maxdisk) });
      if (r.uptime) out.push({ label: "Uptime", value: humanDuration(r.uptime) });
    } else if (provider === "hetzner") {
      if (r.id) out.push({ label: "Server ID", value: String(r.id), mono: true });
      if (r?.server_type?.name) out.push({ label: "Server type", value: r.server_type.name, mono: true });
      if (r?.datacenter?.name) out.push({ label: "Datacenter", value: r.datacenter.name });
      if (r?.image?.name) out.push({ label: "Image", value: r.image.name, mono: true });
      if (r?.public_net?.ipv4?.ip) out.push({ label: "Public IPv4", value: r.public_net.ipv4.ip, mono: true });
      if (r?.public_net?.ipv6?.ip) out.push({ label: "Public IPv6", value: r.public_net.ipv6.ip, mono: true });
      if (Array.isArray(r.private_net) && r.private_net.length > 0 && r.private_net[0].ip) {
        out.push({ label: "Private IPv4", value: r.private_net[0].ip, mono: true });
      }
      if (r.created) out.push({ label: "Created", value: r.created });
    } else if (provider === "digitalocean") {
      if (r.id) out.push({ label: "Droplet ID", value: String(r.id), mono: true });
      const v4 = (r.networks?.v4 ?? []) as Array<{ ip_address?: string; type?: string }>;
      const pub = v4.find((n) => n.type === "public")?.ip_address;
      const prv = v4.find((n) => n.type === "private")?.ip_address;
      if (pub) out.push({ label: "Public IPv4", value: pub, mono: true });
      if (prv) out.push({ label: "Private IPv4", value: prv, mono: true });
    } else if (provider === "linode") {
      if (r.id) out.push({ label: "Linode ID", value: String(r.id), mono: true });
      if (r.region) out.push({ label: "Region", value: r.region, mono: true });
      if (Array.isArray(r.ipv4)) {
        const pub = (r.ipv4 as string[]).find((ip) => !ip.startsWith("10.") && !ip.startsWith("192.168.") && !ip.startsWith("172."));
        const prv = (r.ipv4 as string[]).find((ip) => ip.startsWith("10.") || ip.startsWith("192.168.") || ip.startsWith("172."));
        if (pub) out.push({ label: "Public IPv4", value: pub, mono: true });
        if (prv) out.push({ label: "Private IPv4", value: prv, mono: true });
      }
    } else if (provider === "vultr") {
      if (r.id) out.push({ label: "Instance ID", value: String(r.id), mono: true });
      if (r.region) out.push({ label: "Region", value: r.region, mono: true });
      if (r.main_ip && r.main_ip !== "0.0.0.0") out.push({ label: "Main IPv4", value: r.main_ip, mono: true });
      if (r.internal_ip) out.push({ label: "Internal IPv4", value: r.internal_ip, mono: true });
    } else if (provider === "scaleway") {
      if (r.id) out.push({ label: "Server ID", value: String(r.id), mono: true });
      if (r?.public_ip?.address) out.push({ label: "Public IPv4", value: r.public_ip.address, mono: true });
      if (r.private_ip) out.push({ label: "Private IPv4", value: String(r.private_ip), mono: true });
    } else if (provider === "aws_ec2") {
      if (r.InstanceID) out.push({ label: "Instance ID", value: r.InstanceID, mono: true });
      if (r.PublicIP) out.push({ label: "Public IPv4", value: r.PublicIP, mono: true });
      if (r.PrivateIP) out.push({ label: "Private IPv4", value: r.PrivateIP, mono: true });
      if (r.PublicDNS) out.push({ label: "Public DNS", value: r.PublicDNS, mono: true });
    } else if (provider === "netbird") {
      if (r.fqdn) out.push({ label: "NetBird name", value: r.fqdn, mono: true });
      if (r.ipv6) out.push({ label: "IPv6", value: r.ipv6, mono: true });
      out.push({ label: "State", value: !r.online ? "offline" : r.connected ? "online, tunnel open" : "online" });
      if (r.ssh_host_key) out.push({ label: "NetBird SSH host key", value: "published (trusted without a prompt)" });
      if (r.version) out.push({ label: "Agent version", value: r.version, mono: true });
    } else if (provider === "ssh_config") {
      const h = r.ssh_config ?? {};
      if (h.user) out.push({ label: "User", value: h.user, mono: true });
      if (h.port) out.push({ label: "Port", value: String(h.port), mono: true });
      if (h.jumps?.length) {
        const hop = (j: any) => j.alias ?? `${j.user ? j.user + "@" : ""}${j.host}${j.port ? ":" + j.port : ""}`;
        out.push({ label: "Jump via", value: h.jumps.map(hop).join(" → "), mono: true });
      }
      if (h.identity_files?.length) out.push({ label: "Key file (not read)", value: h.identity_files.join(", "), mono: true });
      if (h.not_applied?.length) out.push({ label: "Not applied", value: h.not_applied.join("; "), mono: true });
    } else if (provider === "ansible") {
      // Ansible payload is { name, groups, vars }. Surface the
      // vars that matter for connect (user/port/host already
      // shown above as Hostname; show the override + any jump
      // chain). The full vars map is in the Raw payload below.
      const vars = (r.vars ?? {}) as Record<string, string>;
      if (vars.ansible_user) out.push({ label: "Ansible user", value: vars.ansible_user, mono: true });
      if (vars.ansible_port) out.push({ label: "Ansible port", value: vars.ansible_port, mono: true });
      const jumpArgs = vars.ansible_ssh_common_args || vars.ansible_ssh_extra_args || "";
      if (jumpArgs) {
        const hops = parseAnsibleJumpHops(jumpArgs);
        if (hops.length > 0) {
          out.push({ label: "Jump via", value: hops.join(" → "), mono: true });
        } else {
          out.push({ label: "SSH args", value: jumpArgs, mono: true });
        }
      }
    }
    return out;
  });

  // Lightweight mirror of the Go-side AnsibleParseJumpHosts. Used
  // purely for display - connect still re-parses on the backend.
  // Recognises ProxyJump=h1,h2 and ProxyCommand=ssh ... -W %h:%p HOST.
  function parseAnsibleJumpHops(args: string): string[] {
    // -J shorthand for -o ProxyJump=. Matches the Go-side
    // AnsibleParseJumpHosts.
    const dj = /(?:^|\s)-J\s+([^\s"']+)/.exec(args);
    if (dj) {
      return dj[1].split(",").map((s) => s.trim()).filter(Boolean);
    }
    const pj = /\bProxyJump\s*=\s*([^\s"']+)/i.exec(args);
    if (pj) {
      return pj[1].split(",").map((s) => s.trim()).filter(Boolean);
    }
    const pc = /\bProxyCommand\s*=\s*(.+?)(?:"|'|$)/i.exec(args);
    if (!pc) return [];
    const cmd = pc[1].trim();
    const tokens = cmd.split(/\s+/);
    if (tokens.length === 0 || !tokens[0].endsWith("ssh")) return [];
    let host = "";
    let hasW = false;
    const takesArg = new Set(["-W","-o","-i","-p","-l","-F","-L","-R","-D","-J","-B","-b","-c","-E","-e","-I","-m","-Q","-S","-w"]);
    for (let i = 1; i < tokens.length; i++) {
      const t = tokens[i];
      if (t === "-W") { hasW = true; i++; continue; }
      if (t.startsWith("-") && takesArg.has(t)) { i++; continue; }
      if (t.startsWith("-")) continue;
      if (!host) host = t;
    }
    return hasW && host ? [host] : [];
  }

  // Current load percentages (Proxmox only - Hetzner doesn't expose
  // live usage in /servers).
  const usage = $derived.by(() => {
    if (provider !== "proxmox") return null;
    const r = (entry?.raw ?? {}) as any;
    const cpu = (typeof r.cpu === "number" && typeof r.maxcpu === "number" && r.maxcpu > 0)
      ? r.cpu * 100 : null;
    const mem = (typeof r.mem === "number" && typeof r.maxmem === "number" && r.maxmem > 0)
      ? (r.mem / r.maxmem) * 100 : null;
    const disk = (typeof r.disk === "number" && typeof r.maxdisk === "number" && r.maxdisk > 0)
      ? (r.disk / r.maxdisk) * 100 : null;
    if (cpu === null && mem === null && disk === null) return null;
    return { cpu, mem, disk };
  });

  let rawOpen = $state(false);
  const rawJSON = $derived(entry?.raw ? JSON.stringify(entry.raw, null, 2) : "");

  function humanKind(k: string): string {
    if (k === "guest_vm") return "VM";
    if (k === "guest_lxc") return "LXC container";
    if (k === "host") return "Host / node";
    if (k === "server") return "Host";
    return k;
  }
  function humanBytes(n: number): string {
    if (!Number.isFinite(n) || n <= 0) return "-";
    const units = ["B", "KiB", "MiB", "GiB", "TiB"];
    let u = 0;
    while (n >= 1024 && u < units.length - 1) { n /= 1024; u++; }
    return `${n.toFixed(n >= 10 || u === 0 ? 0 : 1)} ${units[u]}`;
  }
  function humanDuration(s: number): string {
    if (!Number.isFinite(s) || s <= 0) return "-";
    const d = Math.floor(s / 86400);
    const h = Math.floor((s % 86400) / 3600);
    const m = Math.floor((s % 3600) / 60);
    if (d > 0) return `${d}d ${h}h`;
    if (h > 0) return `${h}h ${m}m`;
    return `${m}m`;
  }
  function pct(n: number | null): string {
    return n === null ? "-" : `${n.toFixed(n < 10 ? 1 : 0)}%`;
  }
  function pctClass(n: number | null): string {
    if (n === null) return "";
    if (n >= 85) return "high";
    if (n >= 60) return "med";
    return "low";
  }

  async function connect() {
    if (!entry || connecting) return;
    if (ownOff || folderOff) {
      toast.info(folderOff ? tree.dynamicDisabledHint(entry.name, folderId) : `${entry.name} is disabled - enable it to connect`, 5000);
      return;
    }
    if (entry.status === "stopped") {
      const ok = await showConfirm({
        title: "Host is stopped",
        message:
          `${entry.name} is stopped in the provider.\n\nConnect anyway? ` +
          `(useful if the VM is reachable on another address or the status is stale.)`,
        okLabel: "Connect",
      });
      if (!ok) return;
    }
    const askedFor = entry.id;
    if (!(await askOpen(["dyn:" + askedFor])) || entry?.id !== askedFor || connecting) return; // another host by now
    connectionActions.clearConnectError(synthConnId);
    // What equals the remembered settings is not an override: a plain
    // connect applies those anyway, and sending them as one would change
    // how it authenticates (a credential override skips the password saved
    // at the prompt). The fields only show them.
    const cid = overrideCredId && overrideCredId !== (pref?.credential_id || "") ? overrideCredId : "";
    const ouser = overrideUsername.trim() && overrideUsername.trim() !== (pref?.username || "") ? overrideUsername : "";
    const opass = overridePassword;
    const ojumpHost = overrideJumpHost.trim();
    const ojumpCred = overrideJumpCredId;
    const keep = rememberOverride && (cid || ouser.trim());
    // The pane may show another host by the time the connect ends: the
    // entry and what it remembered are captured now.
    const keepEntryId = entry.id;
    rememberOverride = false;
    overrideCredId = "";
    overrideUsername = "";
    overridePassword = "";
    overrideJumpHost = "";
    overrideJumpCredId = "";
    const hasJump = ojumpHost || ojumpCred;
    const hasAdvanced = cid || ouser || opass;
    connecting = true;
    try {
      // Dynamic hosts route their first hop through the folder's network
      // profile; withTakeover surfaces the take-over dialog if that
      // profile is live on another machine instead of a raw failure.
      const outcome = await withTakeover(() => hasJump
        ? api.sshConnectDynamicWithJumpOverride(folderId, entry.id, cid, ouser, opass, ojumpHost, ojumpCred)
        : hasAdvanced
          ? api.sshConnectDynamicAdvanced(folderId, entry.id, cid, ouser, opass)
          : api.sshConnectDynamic(folderId, entry.id));
      if (!outcome.ok && outcome.cancelled) return; // user declined - quiet
      if (!outcome.ok) {
        connectionActions.recordConnectError(synthConnId, outcome.error);
        return;
      }
      const res = outcome.value;
      if (keep) {
        prefGen++;
        // Merge with what is stored now (not a snapshot from before the
        // connect: a Forget or a pending read may have changed it).
        try {
          const cur = await api.dynamicEntryPrefGet(keepEntryId);
          await api.dynamicEntryPrefSet(keepEntryId, ouser.trim() || cur?.username || "", cid || cur?.credential_id || "");
        } catch (e) {
          toast.err("Could not remember the settings: " + errMsg(e));
        }
        if (keepEntryId === entryId) void loadPref();
      }
      sessions.add({
        sessionId: res.session_id,
        connectionId: "dyn:" + entry.id,
        name: entry.name,
        hostname: entry.hostname,
        status: "connected",
      });
      paneTabs.addTab(res.session_id, entry.name);
      view.setTab("terminal");
    } finally {
      connecting = false;
    }
  }

  // Abort a connect stuck on opkssh OIDC login (closed browser tab, wrong
  // config) without restarting the app. The backend registers the cancel
  // handle under the same synthetic "dyn:<entryID>" key this view derives,
  // so it reaches the right in-flight attempt.
  //
  // We do not clear `connecting` here: the awaited connect() rejects and its
  // own finally does it, and flipping it from two places races.
  async function cancelConnect() {
    // A host still queued behind the bulk-connect throttle has not called the
    // backend yet, so SshCancelConnect would find nothing to abort. Drop it
    // from the queue instead - the pool skips it when its turn comes.
    if (connectionActions.cancelQueued(synthConnId)) return;
    if (!entry) return;
    try {
      await api.sshCancelConnect(synthConnId);
    } catch (e) {
      console.warn(e);
    }
  }

  async function copyHost() {
    if (!entry) return;
    try { await copyText(entry.hostname, { label: "Hostname" }); } catch {}
  }

  // Quick actions, mirroring the saved-connection pane. These resolve the
  // synthetic "dyn:<entryID>" backend-side (resolveAnyConnection), so the
  // username, password and ssh command come off the same folder cascade an
  // actual Connect uses - not off the raw inventory row, which only knows a
  // hostname. Before this the pane offered "Copy host" alone.
  let actionHint = $state<string | null>(null);
  let actionHintTimer: ReturnType<typeof setTimeout> | null = null;
  function flashAction(msg: string, ms = 3500) {
    actionHint = msg;
    if (actionHintTimer) clearTimeout(actionHintTimer);
    actionHintTimer = setTimeout(() => { actionHint = null; }, ms);
  }

  async function copyResolvedField(field: "username" | "password" | "ssh") {
    if (!entry) return;
    try {
      if (field === "password") {
        const pw = await api.connectionRevealPassword(synthConnId);
        await copySensitive(pw, { toast: false });
        flashAction("Password copied (clears in 30s)");
        return;
      }
      if (field === "ssh") {
        const cmd = await api.sshSystemCommand(synthConnId);
        await writeClipboard(cmd);
        flashAction("Copied: " + cmd);
        return;
      }
      const info = await api.connectionCopyInfo(synthConnId);
      if (!info.username) { flashAction("No username resolved - it inherits from the folder"); return; }
      await writeClipboard(info.username);
      flashAction("Username copied");
    } catch (e: any) {
      // errMsg, not e.message: Wails wraps the Go error in a JSON envelope.
      // The backend explains a missing password in a full sentence, so this
      // is shown unprefixed.
      flashAction(errMsg(e), 5000);
    }
  }

  async function launchInSystemTerminal() {
    if (!entry) return;
    const id = synthConnId;
    if (!(await askOpen([id]))) return;
    try {
      await api.sshLaunchInSystemTerminal(id);
      flashAction("Launched system terminal", 3000);
    } catch (e: any) {
      flashAction("Launch failed: " + errMsg(e), 5000);
    }
  }

  async function refreshFolder() {
    try {
      await api.dynamicFolderRefreshNow(folderId);
    } catch (e) {
      console.warn("dyn refresh failed", e);
    }
  }

  let pinning = $state(false);
  async function pinAsConnection() {
    if (!entry || pinning) return;
    const defaultName = entry.name;
    const proposed = await showPrompt(
      "Pin this dynamic host as a permanent connection. Name for the new connection:",
      defaultName,
    );
    if (proposed == null) return;
    const name = proposed.trim() || defaultName;
    pinning = true;
    try {
      const conn = await api.pinDynamicEntry({
        folder_id: folderId,
        entry_id: entry.id,
        target_folder_id: folderId,
        name,
        override_credential_id: overrideCredId || "",
        tags: entry.tags ?? [],
      });
      toast.ok(`Pinned "${name}". Edit it like any other connection.`);
      void tree.load();
      // Select the new connection so the user lands on it.
      if (conn && (conn as any).id) {
        selection.select({ kind: "connection", id: (conn as any).id });
      } else {
        selection.select({ kind: "none" });
      }
    } catch (e: any) {
      toast.err("Pin failed: " + (e?.message || e));
    } finally {
      pinning = false;
    }
  }
</script>

{#if !entry}
  <div class="empty">
    <p>Entry not found. It may have been removed in the latest refresh.</p>
    <button class="plain" onclick={() => selection.select({ kind: "none" })}>Clear</button>
  </div>
{:else}
  {@const HeadIcon = dynamicEntryIcon(entry.kind)}
  <header class="head">
    <h1>
      <span class="ico"><HeadIcon size={18} /></span>
      {entry.name}
      {#if entry.status}
        <span class="status status-{entry.status}">{entry.status}</span>
      {/if}
      {#if ownOff || folderOff}
        <span class="status status-disabled" title={folderOff ? tree.dynamicDisabledTitle(folderId) : "Disabled"}>disabled</span>
      {/if}
    </h1>
    <div class="head-actions">
      {#if !folderOff}
        <button
          title={ownOff ? "Enable this host again" : "Park this host: greyed out, cannot be opened, hidden from the LLM"}
          onclick={() => connectionActions.setDynamicDisabled([{ folderId, entryId: entry.id }], !ownOff)}
        >{ownOff ? "Enable" : "Disable"}</button>
      {/if}
      <button class="primary" onclick={connect} disabled={inFlight || ownOff || folderOff}>
        {inFlight
          ? (storeStage ? storeStage : "Connecting…")
          : overrideCredId && overrideDiffers ? "Connect (override)" : "Connect"}
      </button>
      {#if inFlight}
        <!-- Abort a connect stuck on opkssh OIDC login (closed browser /
             wrong config). Without this the button sits on "Connecting..."
             until the login's own timeout expires, with no way out. -->
        <button class="ghost" title="Cancel the connection attempt" onclick={cancelConnect}>
          Cancel
        </button>
      {/if}
      {#if entry.hostname && !inFlight}
        <button disabled={ownOff || folderOff} onclick={() => void connectionCheck.open("dyn:" + entry!.id)}
          title="Try the VPN, every jump host and the login, step by step, without opening a shell. Uses the saved settings.">Check connection</button>
      {/if}
      {#if provider === "proxmox" && (entry.kind === "guest_vm" || entry.kind === "guest_lxc" || entry.kind === "host")}
        <button
          disabled={ownOff || folderOff}
          title={entry.kind === "host"
            ? "Open the Proxmox node shell (needs a VNC console login set on the dynamic folder)"
            : "Open the Proxmox noVNC console for this guest in a new tab"}
          onclick={() => connectionActions.openVncProxmox(folderId, entry.id)}
        >
          Open console
        </button>
      {/if}
      <button
        class="ghost"
        class:on={showOverride}
        aria-expanded={showOverride}
        title={showOverride ? "Hide the credential fields" : "Use a different credential just for the next connect attempt"}
        onclick={() => (showOverride = !showOverride)}
      >
        Use different credential…
      </button>
      {#if ownSshHost(entry)}
        <button onclick={() => sshHostModal.edit(folderId, entry!.name)} title="Change the address, user, port or jump host in your ssh config">Edit…</button>
      {/if}
      <button onclick={refreshFolder} title="Refresh inventory">Refresh</button>
      <button
        onclick={pinAsConnection}
        disabled={pinning}
        title="Promote this host to a permanent connection. Future inventory refreshes will skip its external ID."
      >
        {pinning ? "Pinning…" : "Pin as connection…"}
      </button>
    </div>
  </header>

  {#if pref || hasPass === "yes" || forgetRetry}
    <div class="remembered">
      <span>Remembered for this host:</span>
      {#if pref?.username}<span>user <code>{pref.username}</code></span>{/if}
      {#if pref?.credential_id}<span>credential <code>{prefCredName}</code></span>{/if}
      {#if hasPass === "yes"}<span>a saved password</span>{:else if forgetRetry && hasPass === "unknown"}<span>a saved password, if any (vault locked)</span>{/if}
      <button type="button" class="forget" onclick={forgetPref}>Forget</button>
    </div>
  {/if}

  {#if showOverride}
    <div class="cred-override">
      <div class="ov-head">
        <strong>Different credential for this host</strong>
        <button type="button" class="ov-close" title="Hide these fields" onclick={() => (showOverride = false)}><IconX size={12} /> Close</button>
      </div>
      <label class="cred-row">
        <span>Credential</span>
        <select bind:value={overrideCredId}>
          <option value="">(use the folder's inherited credential)</option>
          {#each credentials.list as c (c.id)}
            <option value={c.id}>{c.name} ({c.kind})</option>
          {/each}
        </select>
      </label>
      <label class="cred-row">
        <span>Username</span>
        <input
          type="text"
          placeholder="(leave blank to inherit)"
          bind:value={overrideUsername}
          autocomplete="off"
        />
      </label>
      <label class="cred-row">
        <span>Password</span>
        <PasswordInput
          placeholder="(leave blank to use the credential)"
          bind:value={overridePassword}
          autocomplete="off"
        />
      </label>
      <label class="cred-row">
        <span>Jump host</span>
        <input
          type="text"
          placeholder={jumpBlank}
          bind:value={overrideJumpHost}
          autocomplete="off"
        />
      </label>
      <label class="cred-row">
        <span>Jump credential</span>
        <select bind:value={overrideJumpCredId}>
          <option value="">(use the folder's jump credential)</option>
          {#each sshCreds as c (c.id)}
            <option value={c.id}>{c.name} ({c.kind})</option>
          {/each}
        </select>
      </label>
      <div class="cred-row remember-row">
        <label class="remember-check">
          <input type="checkbox" bind:checked={rememberOverride} disabled={!overrideCredId && !overrideUsername.trim()} />
          <span>Remember the credential and username after the connect works</span>
        </label>
        <button type="button" class="save-pref plain" onclick={savePref} disabled={savingPref || !overrideDiffers}
          title="Remember this credential and username for this host now, without connecting">
          {savingPref ? "Saving…" : "Save for this host"}
        </button>
      </div>
      <p class="hint inline">
        The credential and username start from what is remembered
        for this host. <strong>Save for this host</strong> stores them
        now; an emptied field goes back to {provider === "ansible" ? "the inventory's variables, then the folder" : provider === "ssh_config" ? "your ssh config, then the folder" : "the folder's settings"}. The other
        fields are for the next Connect only and are never saved. Jump host accepts
        <code>[user@]host[:port]</code> and replaces the
        whole jump chain this host has now.
      </p>
    </div>
  {/if}

  {#if connectErr}
    {@const friendly = explainConnectError(connectErr)}
    {@const raw = unwrapConnectErr(connectErr)}
    <div class="err connect-err">
      <div class="err-summary">⚠ {friendly.summary}</div>
      {#if friendly.hint}<div class="err-hint">{friendly.hint}</div>{/if}
      {#if friendly.summary !== raw}
        <details class="err-raw">
          <summary>Show raw error</summary>
          <pre>{raw}</pre>
        </details>
      {/if}
      <button class="err-clear" onclick={() => connectionActions.clearConnectError(synthConnId)}>Clear</button>
    </div>
  {/if}

  <p class="sub">
    <span class="dyn-pill"><IconGlobe size={11} /> {provider || "dynamic"}</span>
    {#if folder}
      <span class="muted">from <code class="mono">{folder.name}</code></span>
    {/if}
    <span class="muted">·</span>
    <span class="muted small">{ownSshHost(entry) ? "added in this app, in your ssh config" : place
      ? `written in ${place.path}, line ${place.line} - change it there, the folder follows`
      : provider === "ssh_config" ? `written in ${sshConfigPath} or a file it includes - change it there, the folder follows`
      : "read-only - comes from the provider"}</span>
    {#if place && !isMobile}
      <button class="open-line" onclick={() => api.sshConfigHostOpen(folderId, entry!.external_id).catch((e) => toast.err(errMsg(e)))}
        title="Opens the file in your text editor">Open at this line</button>
    {/if}
  </p>

  <section class="facts-grid">
    {#each facts as f}
      <div class="fact">
        <span class="fact-label">{f.label}</span>
        <span class="fact-value" class:mono={f.mono}>{f.value}</span>
      </div>
    {/each}
  </section>

  <section class="quick-actions">
    <h3>Quick actions</h3>
    <div class="actions-row">
      <button onclick={copyHost} title="Copy host to clipboard">
        <IconHost size={13} /> Host
      </button>
      <button onclick={() => copyResolvedField("username")} title="Copy the username this entry inherits">
        <IconUser size={13} /> User
      </button>
      <button onclick={() => copyResolvedField("password")} title="Copy password (clears clipboard after 30s)">
        <IconLock size={13} /> Password
      </button>
      <span class="actions-sep" aria-hidden="true"></span>
      <button onclick={() => copyResolvedField("ssh")} title="Copy `ssh …` invocation to clipboard">
        <IconClipboardCopy size={13} /> ssh command
      </button>
      <button onclick={launchInSystemTerminal} title="Open this host in your OS terminal (Windows Terminal / Terminal.app / gnome-terminal / …)">
        <IconTerminal size={13} /> Launch in system terminal
      </button>
    </div>
    {#if actionHint}<div class="ok-hint">{actionHint}</div>{/if}
  </section>

  {#if !isMobile && entry.hostname}
    <div class="shell-reach">
      <TriState label="Use in the local shell" bind:value={() => shellValue, (v) => setShell(v as TriValue)}
        inherited={shellInherited.value} from={shellInherited.from}
        title="Whether ssh, scp, sftp and git in the app's local shell may go to this host by name, with the login the app has. Works only when it is switched on in Settings > Shells. git@ with the host's own address uses your own ssh keys instead, unless On is picked here or on a folder above (Inherit with the default is not enough), or the host signs in as git with a credential of its own."
        note={shellNote} />
    </div>
  {/if}

  <!-- Tunnels and SOCKS bookmarks of this host, kept across refreshes by
       the provider's id. They start on an open session or connect first. -->
  <section class="forwards">
    <PortForwards connection={{ id: synthConnId, name: entry.name, hostname: entry.hostname }} />
  </section>

  {#if entry.tags.length > 0}
    <section class="tags">
      <h3>{provider === "hetzner" ? "Labels" : "Tags"}</h3>
      <div class="tag-row">
        {#each entry.tags as t}
          <span class="tag">{t}</span>
        {/each}
      </div>
    </section>
  {/if}

  {#if usage}
    <section class="usage">
      <h3>Current load</h3>
      <div class="bars">
        <div class="bar-row">
          <span class="bar-label">CPU</span>
          <div class="bar"><div class="bar-fill {pctClass(usage.cpu)}" style="width: {Math.min(100, usage.cpu ?? 0)}%"></div></div>
          <span class="bar-val mono">{pct(usage.cpu)}</span>
        </div>
        <div class="bar-row">
          <span class="bar-label">Memory</span>
          <div class="bar"><div class="bar-fill {pctClass(usage.mem)}" style="width: {Math.min(100, usage.mem ?? 0)}%"></div></div>
          <span class="bar-val mono">{pct(usage.mem)}</span>
        </div>
        <div class="bar-row">
          <span class="bar-label">Disk</span>
          <div class="bar"><div class="bar-fill {pctClass(usage.disk)}" style="width: {Math.min(100, usage.disk ?? 0)}%"></div></div>
          <span class="bar-val mono">{pct(usage.disk)}</span>
        </div>
      </div>
    </section>
  {/if}

  {#if entry?.external_id && (tree.bastionMap.get(dynRef(folderId, entry.external_id)) ?? []).length}
    {@const jumpUsers = tree.bastionMap.get(dynRef(folderId, entry.external_id)) ?? []}
    <section class="jump-users">
      <h3>Jump host for ({jumpUsers.length})</h3>
      <ul>
        {#each jumpUsers as u (u.kind + u.id)}
          <li>
            <button class="usage-link" type="button" title={`Reveal ${u.label} in the connections tree`}
              onclick={() => view.reveal(u.kind, u.id)}>
              {#if u.kind === "folder"}
                <IconFolder size={13} /> <strong>{u.label}</strong> <span class="muted">- everything in it</span>
              {:else}
                <IconHost size={13} /> <strong>{u.label}</strong> <span class="muted">- {tree.connectionById(u.id)?.hostname ?? ""}</span>
              {/if}
            </button>
          </li>
        {/each}
      </ul>
    </section>
  {/if}

  {#if rawJSON}
    <section class="raw">
      <button class="raw-toggle" onclick={() => rawOpen = !rawOpen}>
        {rawOpen ? "▾" : "▸"} Raw provider payload
      </button>
      {#if rawOpen}
        <pre class="raw-pre mono">{rawJSON}</pre>
      {/if}
    </section>
  {/if}
{/if}

<style>
  /* This pane renders inside DetailPane's <section class="detail">, which
     pads the sides but NOT the top - the saved-connection header supplies
     its own top padding, so it looks right and this one used to sit flush
     against the tab bar. Mirror that header exactly (sticky, centered,
     underlined, same 1.1rem title) so switching between a pinned host and
     an inventory host doesn't visibly shift the layout. */
  .head {
    display: flex; align-items: center; justify-content: space-between;
    border-bottom: 1px solid var(--surface0);
    position: sticky;
    top: 0;
    z-index: 5;
    background: var(--base);
    /* Pull out to the container's side padding and re-pad, so the sticky
       background covers the full width and sits flush at top:0. */
    margin: 0 -1.25rem 1rem;
    padding: 1rem 1.25rem 0.5rem;
    flex-wrap: wrap;
    gap: 0.4rem 0.5rem;
  }
  .head h1 { margin: 0; font-size: var(--fs-lg); font-weight: 600; display: flex; align-items: center; gap: 0.55rem; flex-wrap: wrap; }
  .head .ico { color: var(--teal); display: inline-flex; }
  .head-actions { display: flex; gap: 0.5rem; flex-wrap: wrap; }
  .head-actions button { background: var(--surface0); color: var(--text); border: 1px solid var(--surface1); border-radius: var(--r-sm); padding: 0.35rem 0.8rem; cursor: pointer; }
  .head-actions button:hover { background: var(--surface1); }
  .head-actions button.on { background: var(--surface1); }
  .head-actions button.primary { background: var(--primary); color: var(--on-accent); border-color: var(--blue); font-weight: 600; }
  .head-actions button.primary:hover { filter: brightness(1.08); }

  /* The header now carries its own 1rem bottom margin and an underline, so
     the old 1.25rem gap below this row left the provider line stranded
     between two separators. Pull it up against the header. */
  .sub { color: var(--subtext0); font-size: var(--fs-sm); margin: -0.35rem 0 1rem; display: flex; align-items: center; gap: 0.5rem; flex-wrap: wrap; }
  .open-line { background: none; border: 0; padding: 0; font: inherit; font-size: var(--fs-sm); color: var(--blue-text); cursor: pointer; }
  .open-line:hover { text-decoration: underline; }
  .sub .muted { color: var(--overlay0); }
  .sub .small { font-size: var(--fs-sm); }
  .sub code { background: var(--surface0); padding: 0.05rem 0.4rem; border-radius: var(--r-sm); color: var(--text); }
  .dyn-pill {
    color: var(--tint-text, var(--teal-text));
    background: color-mix(in oklab, var(--teal) 16%, var(--bg-panel));
    font-size: var(--fs-xs);
    text-transform: uppercase;
    letter-spacing: 0.05em;
    padding: 0.1rem 0.45rem;
    border-radius: var(--r-sm);
    display: inline-flex;
    align-items: center;
    gap: 0.25rem;
  }

  .status { font-size: var(--fs-xs); padding: 0.1rem 0.5rem; border-radius: var(--r-sm); text-transform: uppercase; letter-spacing: 0.05em; }
  .status-running { color: var(--tint-text, var(--green-text)); background: color-mix(in oklab, var(--green) 12%, var(--bg-panel)); }
  .status-stopped { color: var(--tint-text, var(--yellow-text)); background: color-mix(in oklab, var(--yellow) 14%, var(--bg-panel)); }
  .status-disabled { color: var(--overlay1); background: color-mix(in oklab, var(--overlay1) 14%, var(--bg-panel)); }

  .facts-grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(180px, 1fr));
    gap: 0.5rem;
    margin-bottom: 1.5rem;
  }
  .fact {
    background: var(--base);
    border: 1px solid var(--surface0);
    border-radius: var(--r-sm);
    padding: 0.5rem 0.65rem;
    display: flex;
    flex-direction: column;
    gap: 0.15rem;
  }
  .fact-label { color: var(--overlay1); font-size: var(--fs-xs); text-transform: uppercase; letter-spacing: 0.05em; }
  .fact-value { color: var(--text); font-size: var(--fs-md); word-break: break-all; }
  .fact-value.mono { font-family: ui-monospace, monospace; font-size: var(--fs-sm); }

  /* Quick actions mirror the saved-connection pane, down to the icon
     tinting, so the two panes read as the same app rather than two
     different ones. Heading matches the .tags/.usage h3 style here
     (DetailPane uses h2 for its sections). */
  .quick-actions { margin-bottom: 1.5rem; }
  .forwards { margin-bottom: 1.5rem; }
  .quick-actions h3 { margin: 0 0 0.5rem; font-size: var(--fs-sm); text-transform: uppercase; color: var(--subtext0); letter-spacing: 0.05em; }
  .actions-row { display: flex; gap: 0.4rem; flex-wrap: wrap; align-items: center; }
  .actions-row > button {
    display: inline-flex; align-items: center; gap: 0.35rem;
    background: var(--surface0); color: var(--text);
    border: 1px solid var(--surface1); border-radius: var(--r-sm);
    padding: 0.35rem 0.7rem; cursor: pointer;
  }
  .actions-row > button:hover { background: var(--surface1); }
  .actions-row > button:nth-child(1) :global(svg) { color: var(--blue); }
  .actions-row > button:nth-child(2) :global(svg) { color: var(--mauve); }
  .actions-row > button:nth-child(3) :global(svg) { color: var(--peach); }
  .actions-row > button:nth-child(5) :global(svg) { color: var(--green); }
  .actions-sep {
    display: inline-block; width: 1px; height: 1.4em;
    background: var(--surface0); margin: 0 0.3rem;
  }
  .ok-hint {
    color: var(--green-text); background: var(--crust);
    padding: 0.45rem 0.75rem; border-radius: var(--r-sm);
    border-left: 3px solid var(--green);
    font-family: ui-monospace, monospace;
    font-size: var(--fs-sm);
    margin-top: 0.5rem;
    /* The no-password explanation is a sentence; break-all would snap
       words mid-character (see DetailPane's .ok-hint). */
    overflow-wrap: break-word;
    word-break: normal;
  }
  .tags { margin-bottom: 1.5rem; }
  .tags h3 { margin: 0 0 0.5rem; font-size: var(--fs-sm); text-transform: uppercase; color: var(--subtext0); letter-spacing: 0.05em; }
  .tag-row { display: flex; flex-wrap: wrap; gap: 0.35rem; }
  .tag {
    background: var(--surface0);
    color: var(--text);
    padding: 0.15rem 0.55rem;
    border-radius: var(--r-sm);
    font-size: var(--fs-sm);
    font-family: ui-monospace, monospace;
  }

  .usage { margin-bottom: 1.5rem; }
  .usage h3 { margin: 0 0 0.6rem; font-size: var(--fs-sm); text-transform: uppercase; color: var(--subtext0); letter-spacing: 0.05em; }
  .bars { display: flex; flex-direction: column; gap: 0.4rem; }
  .bar-row { display: grid; grid-template-columns: 60px 1fr 60px; align-items: center; gap: 0.65rem; }
  .bar-label { color: var(--subtext0); font-size: var(--fs-sm); }
  .bar { background: var(--surface0); height: 6px; border-radius: var(--r-sm); overflow: hidden; }
  .bar-fill { height: 100%; background: var(--blue); transition: width 0.3s ease-out; }
  .bar-fill.low { background: var(--green); }
  .bar-fill.med { background: var(--yellow); }
  .bar-fill.high { background: var(--red); }
  .bar-val { color: var(--text); font-size: var(--fs-sm); text-align: right; }

  .raw { margin-top: 1.5rem; }
  .raw-toggle {
    background: transparent;
    border: none;
    color: var(--subtext0);
    font-size: var(--fs-sm);
    cursor: pointer;
    padding: 0.25rem 0;
  }
  .raw-toggle:hover { color: var(--text); }
  .raw-pre {
    background: var(--mantle);
    border: 1px solid var(--surface0);
    border-radius: var(--r-sm);
    padding: 0.75rem;
    font-size: var(--fs-sm);
    color: var(--text);
    max-height: 320px;
    overflow: auto;
    white-space: pre-wrap;
    word-break: break-all;
  }
  .mono { font-family: ui-monospace, monospace; }
  .empty { color: var(--subtext0); padding: 2rem 0; }

  .ghost {
    background: transparent;
    border: 1px solid var(--surface1);
    color: var(--subtext0);
  }
  .ghost:hover { background: var(--surface0); color: var(--text); }
  .cred-override {
    margin-bottom: 0.75rem;
    padding: 0.5rem 0.75rem;
    background: var(--crust);
    border: 1px solid var(--surface0);
    border-radius: var(--r-sm);
    font-size: var(--fs-sm);
  }
  .ov-head { display: flex; align-items: center; justify-content: space-between; gap: 0.5rem; margin-bottom: 0.3rem; }
  .ov-close {
    display: inline-flex; align-items: center; gap: 0.3rem;
    background: none; border: 0; border-radius: var(--r-sm); padding: 0.15rem 0.4rem;
    color: var(--subtext0); font-size: var(--fs-sm); cursor: pointer;
  }
  .ov-close:hover { background: var(--surface0); color: var(--text); }
  .cred-override label {
    display: flex; gap: 0.5rem; align-items: center; flex-wrap: wrap;
  }
  .cred-row { margin: 0.25rem 0; }
  .cred-row > span:first-child {
    display: inline-block;
    min-width: 80px;
    color: var(--subtext0);
    font-size: var(--fs-sm);
  }
  .cred-override select,
  .cred-override input {
    background: var(--mantle);
    color: var(--text);
    border: 1px solid var(--surface0);
    border-radius: var(--r-sm);
    padding: 0.25rem 0.4rem;
    font: inherit; font-size: var(--fs-sm);
    min-width: 220px;
  }
  .hint.inline { display: inline; padding: 0; margin: 0.3rem 0 0; font-size: var(--fs-sm); color: var(--subtext0); }
  .cred-override .remember-row input { min-width: 0; }
  .cred-override .remember-row { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 0.5rem; }
  .cred-override .remember-check { display: flex; align-items: center; gap: 0.4rem; }
  .cred-override .save-pref { font-size: var(--fs-sm); padding: 0.2rem 0.7rem; }
  .remembered {
    display: flex; gap: 0.6rem; align-items: center; flex-wrap: wrap;
    margin-bottom: 0.5rem; font-size: var(--fs-sm); color: var(--subtext1);
    padding: 0.35rem 0.6rem; border: 1px solid var(--surface1); border-left: 3px solid var(--accent);
    border-radius: var(--r-sm); background: var(--mantle);
  }
  .remembered > span:first-child { color: var(--text); font-weight: 600; }
  .remembered code { color: var(--text); }
  .remembered .forget {
    background: none; border: 1px solid var(--surface1); border-radius: var(--r-sm);
    color: var(--subtext1); font: inherit; font-size: var(--fs-xs); padding: 0.05rem 0.45rem; cursor: pointer;
  }
  .shell-reach { margin: 1rem 0; }
  .remembered .forget:hover { color: var(--text); border-color: var(--overlay0); }

  /* Connect-error styles mirror DetailPane.svelte's so the failure
     panel looks identical whether the user clicked Connect on a
     regular connection or a dynamic-inventory entry. */
  .err {
    color: var(--red-text); background: var(--crust);
    padding: 0.5rem 0.75rem; border-radius: var(--r-sm);
    border-left: 3px solid var(--red);
    margin-bottom: 0.75rem;
  }
  .connect-err {
    font-size: var(--fs-sm); word-break: break-word;
    position: relative;
  }
  .err-summary { font-weight: 600; }
  .err-hint {
    font-weight: 400; color: var(--pink-text);
    margin-top: 0.2rem; font-size: var(--fs-sm);
  }
  .err-raw { margin-top: 0.35rem; font-size: var(--fs-sm); }
  .err-raw summary {
    cursor: pointer; color: var(--subtext0); font-weight: 400; user-select: none;
  }
  .err-raw summary:hover { color: var(--text); }
  .err-raw pre {
    margin: 0.3rem 0 0;
    padding: 0.4rem 0.55rem;
    background: var(--mantle);
    border: 1px solid var(--surface0);
    border-radius: var(--r-sm);
    color: var(--red-text);
    white-space: pre-wrap;
    word-break: break-word;
  }
  .err-clear {
    position: absolute; top: 0.4rem; right: 0.5rem;
    background: transparent; border: 1px solid var(--surface1);
    color: var(--subtext0); padding: 0.1rem 0.5rem;
    border-radius: var(--r-sm); cursor: pointer; font: inherit;
    font-size: var(--fs-xs);
  }
  .err-clear:hover { background: var(--surface0); color: var(--text); }
  .jump-users ul { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: 0.15rem; }
  .usage-link {
    display: inline-flex; align-items: center; gap: 0.35rem;
    background: none; border: 0; padding: 0.1rem 0.2rem; color: var(--text);
    font: inherit; font-size: var(--fs-sm); cursor: pointer; border-radius: var(--r-sm);
  }
  .usage-link:hover { background: var(--surface0); }
  .muted { color: var(--overlay1); }
</style>

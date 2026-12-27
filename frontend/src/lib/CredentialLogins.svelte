<script lang="ts">
  // Under a credential's "Used by": checks every connection that signs in with
  // it, and after a change of the secret says what still runs on the old one.
  import { api, type CredentialRef, type CredentialSession } from "./api";
  import { sessions, tree } from "./stores.svelte";
  import { untrack } from "svelte";
  import { checkLogin, connectionsWith, keyFilesBeside, lastChecks, withResult, type LoginResult } from "./credentialLogins";
  import { askOpen } from "./askOpen";
  import { openTogether } from "./openTogether";
  import LoginResults from "./LoginResults.svelte";

  // changed counts the replacements of the secret on this page.
  let { cred, changed }: { cred: CredentialRef; changed: number } = $props();

  const hosts = $derived(connectionsWith(cred.id).filter((c) => !tree.isConnectionDisabled(c.id)));
  // What is open on a secret it no longer has. Asked for: tunnels and tabs in
  // other windows are not in this window's list.
  let old = $state<CredentialSession[]>([]);
  $effect(() => {
    const id = cred.id;
    void changed; // look at once
    let t: ReturnType<typeof setTimeout>, over = false, seq = 0;
    look = async () => {
      clearTimeout(t);
      const mine = ++seq;
      const now = await api.credentialSessions(id).catch(() => null);
      if (over || mine !== seq) return; // a later look has the say
      if (now) old = now;
      // Always again: a login under way may still end on the old one.
      t = setTimeout(look, 3000);
    };
    void look();
    return () => { over = true; clearTimeout(t); };
  });
  let look: () => Promise<void> = async () => {};
  const here = $derived(new Set(sessions.tabs.map((t) => t.sessionId)));
  const shells = $derived(old.filter((s) => s.kind === "ssh"));
  const data = $derived(old.filter((s) => s.kind === "db" || s.kind === "kafka"));
  const dataTabs = $derived(data.length);
  const dataNames = $derived([...new Set(data.flatMap((s) => sessions.tabs.find((t) => t.sessionId === s.id)?.name ?? []))].join(", "));
  const bastions = $derived(old.filter((s) => s.kind === "bastion").map((s) => s.id));
  const away = $derived(shells.filter((s) => !here.has(s.id)).length);
  let files = $state<string[]>([]);
  $effect(() => {
    if (changed && cred.kind === "key") void keyFilesBeside(cred.id).then((f) => { files = f; });
  });

  // Another credential is another component ({#key}).
  const last = untrack(() => lastChecks.get(cred.id));
  let results = $state<LoginResult[]>(last?.results ?? []);
  let total = $state(last?.total ?? 0);
  let at = $state(last?.at ?? "");
  let running = $state(false);
  let run = ""; // the check under way, for its cancel
  let stopped = false;

  let done = $state(0), going = $state(0);
  // only: these again, whose host keys are trusted by now.
  async function checkAll(only?: string[]) {
    const list = hosts.filter((c) => !only || only.includes(c.id)).map((c) => ({ id: c.id, name: c.name }));
    if (running || !list.length || (!only && !(await askOpen(list.map((c) => c.id))))) return;
    const credId = cred.id; // another one may be selected before this ends
    running = true;
    stopped = false;
    if (!only) { results = []; total = list.length; }
    going = list.length;
    done = 0;
    at = new Date().toLocaleTimeString();
    lastChecks.set(credId, { at, total, results });
    // One answer about a VPN counts for all of them.
    await openTogether(list.map((c) => c.id), async () => {
      for (const c of list) {
        if (stopped) break;
        run = crypto.randomUUID();
        const r = await checkLogin(c, run);
        if (stopped) break;
        // Cleared meanwhile: a pull may have brought another secret.
        if (!lastChecks.has(credId)) { results = []; break; }
        results = withResult(results, r);
        done++;
        lastChecks.set(credId, { at, total, results });
      }
    });
    running = false;
  }
  function stop() {
    stopped = true;
    if (running) void api.connectionCheckCancel(run);
  }
  // Leaving the credential ends it, and so does a new secret: what was found
  // is about the old one then, and goes.
  let known = untrack(() => changed);
  $effect(() => {
    if (changed !== known) { known = changed; results = []; }
    return stop;
  });

  // Not database and Kafka tabs: those ask first about an open transaction.
  function closeOld() {
    for (const s of shells) {
      if (here.has(s.id)) sessions.autoCloseSession(s.id, true);
      else void api.sshDisconnect(s.id).catch((e: unknown) => console.warn("close session:", s.id, e));
    }
    setTimeout(() => void look(), 500);
  }
  const secret = $derived(cred.kind === "key" ? "key" : "password");
  const n = (k: number, one: string) => `${k} ${one}${k === 1 ? "" : "s"}`;
</script>

{#if old.length || (changed && files.length)}
  <div class="note">
    {#if shells.length}
      <p>{n(shells.length, "open session")} signed in before the change and {shells.length === 1 ? "stays" : "stay"} on the old {secret}, with the jump hosts on the way.{#if away}{" "}{away === shells.length ? (away === 1 ? "It is a tunnel or in another window." : "They are tunnels or in other windows.") : `${away} of them ${away === 1 ? "is a tunnel or" : "are tunnels or"} in another window.`}{/if}
        <button type="button" onclick={closeOld}>Close {shells.length === 1 ? "it" : "them"}</button></p>
    {/if}
    {#if dataTabs}
      <p>{n(dataTabs, "database or Kafka tab")}{dataNames ? ` (${dataNames})` : ""} {dataTabs === 1 ? "runs" : "run"} over the old {secret} too. Close {dataTabs === 1 ? "it" : "them"} yourself: an open transaction would be lost.</p>
    {/if}
    {#if bastions.length}
      <p>The shared connection to {bastions.join(", ")} stays on the old {secret} until everything that goes through it is closed. New connections sign in with the new one.</p>
    {/if}
    {#if files.length}
      <p>Your ssh config names {files.length === 1 ? "a key file" : "key files"} for these hosts: <code>{files.join(", ")}</code>. <code>ssh</code> in a terminal still uses {files.length === 1 ? "it" : "them"} until you replace {files.length === 1 ? "that file" : "those files"} too.</p>
    {/if}
  </div>
{/if}

{#if hosts.length > 0}
  <div class="all">
    <button type="button" onclick={() => checkAll()} disabled={running} title="Sign in on each with what is saved, one after another, without opening a shell">
      {running ? `Checking ${Math.min(done + 1, going)} of ${going}...` : hosts.length === 1 ? "Check the login" : `Check all ${hosts.length} logins`}
    </button>
    {#if running}<button type="button" onclick={stop}>Stop</button>{/if}
    <span class="muted">Every connection that signs in with it, through folders too.</span>
  </div>
  {#if results.length}
    <p class="muted">{running ? "" : results.length < total ? `Stopped after ${results.length} of ${total}, started ` : "Checked "}{running ? "" : at}</p>
    <LoginResults {results} {running} recheck={(l) => void checkAll(l)} />
  {/if}
{/if}

<style>
  .note {
    border-left: 3px solid var(--yellow); background: color-mix(in oklab, var(--yellow) 10%, transparent);
    padding: 0.5rem 0.7rem; margin: 0.5rem 0; font-size: var(--fs-sm); border-radius: 0 var(--r-sm) var(--r-sm) 0;
  }
  .note p { margin: 0.2rem 0; overflow-wrap: anywhere; }
  .all { display: flex; align-items: center; gap: 0.5rem; margin: 0.5rem 0; flex-wrap: wrap; }
  .muted { color: var(--overlay0); font-size: var(--fs-xs); }
  button {
    background: var(--surface0); color: var(--text); border: 0; border-radius: var(--r-sm);
    padding: 0.3rem 0.7rem; font: inherit; font-size: var(--fs-sm); cursor: pointer;
  }
  button:hover:not(:disabled) { background: var(--surface1); }
  button:disabled { opacity: 0.6; cursor: default; }
</style>

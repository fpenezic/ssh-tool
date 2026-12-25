<script lang="ts">
  import { onDestroy, onMount } from "svelte";
  import { api, type CheckStep } from "./api";
  import { errMsg, explain } from "./connectErrors";
  import { checkSummary, checkedName, connectionCheck } from "./connectionCheck.svelte";
  import { IconBastion, IconHost, IconVpn } from "./iconMap";
  import { EventsOn } from "./wailsRuntime";
  import FleetShell from "./FleetShell.svelte";

  let { connId }: { connId: string } = $props();
  const name = $derived(checkedName(connId));
  let steps = $state<CheckStep[]>([]);
  let running = $state(false);
  let error = $state("");
  let raw = $state(false);

  const runId = `${Date.now()}-${Math.random()}`; // this window's runs, one after the other
  const off = EventsOn(`connection_check:${runId}`, (s: CheckStep[]) => { if (running) steps = s; });
  async function run() {
    running = true;
    error = "";
    raw = false;
    steps = [];
    try {
      steps = (await api.connectionCheck(connId, runId)) ?? [];
    } catch (e: any) {
      error = errMsg(e);
    } finally {
      running = false;
    }
  }
  onMount(run);
  onDestroy(() => {
    off();
    if (running) void api.connectionCheckCancel(runId);
  });
  const close = () => (connectionCheck.connId = null);

  const summary = $derived(running ? null : checkSummary(steps));
  const failed = $derived(steps.find((s) => s.state === "failed"));
  const why = $derived(failed?.error ? explain(failed.error) : null);
  const MARK: Record<CheckStep["state"], string> = { waiting: "", running: "…", ok: "✓", open: "✓", failed: "✕", reached: "?", more: "?", unused: "-" };
  function said(s: CheckStep): string {
    switch (s.state) {
      case "ok": return s.kind === "network" ? "up" : "signed in";
      case "open": return "answers";
      case "failed": return "failed";
      case "reached": return "answers, login is asked for";
      case "more": return "answers, asks for more";
      case "running": return s.kind === "network" ? "bringing it up" : "connecting";
      case "unused": return "not needed, reached directly";
      default: return running ? "" : "not tried";
    }
  }
</script>

<FleetShell title={`Check ${name}`} sub="Goes the whole way with the saved settings and logins, opens no shell, and closes again." onClose={close}>
  <ol>
    {#each steps as s, i (i)}
      <li class={s.state}>
        <span class="mark">{MARK[s.state]}</span>
        <span class="ico">{#if s.kind === "network"}<IconVpn size={14} />{:else if s.kind === "jump"}<IconBastion size={14} />{:else}<IconHost size={14} />{/if}</span>
        <span class="who">{s.name}{#if s.address}<span class="fdim fmono addr">{s.address}</span>{/if}{#if s.borrowed}<span class="fdim borrowed">No login of its own: takes {s.borrowed}, set for a host behind it.</span>{/if}</span>
        <span class="said">{said(s)}{#if s.ms > 0}<span class="fdim ms">{s.ms} ms</span>{/if}</span>
      </li>
    {/each}
  </ol>
  <div aria-live="polite">
    {#if running && steps.length === 0}<p class="fdim">Starting…</p>{/if}
    {#if summary}<p class={summary.tone === "ok" ? "fok" : summary.tone === "warn" ? "fwarn" : "ferr"}>{summary.text}</p>{/if}
    {#if why}
      <p>{why.summary}{#if why.hint}<br /><span class="fdim">{why.hint}</span>{/if}</p>
      <button class="fbtn" onclick={() => (raw = !raw)}>{raw ? "Hide raw error" : "Show raw error"}</button>
      {#if raw}<pre class="fmono">{failed?.error}</pre>{/if}
    {/if}
    {#if error}<p class="ferr">{error}</p>{/if}
  </div>
  {#snippet footer()}
    <button class="fbtn" onclick={close}>{running ? "Cancel" : "Close"}</button>
    <button class="fbtn primary" onclick={run} disabled={running}>Check again</button>
  {/snippet}
</FleetShell>

<style>
  ol { list-style: none; margin: 0 0 0.7rem; padding: 0; display: flex; flex-direction: column; gap: 0.25rem; }
  li { display: grid; grid-template-columns: 1.1rem 1.2rem 1fr auto; align-items: center; gap: 0.4rem; padding: 0.35rem 0.5rem; background: var(--mantle); border-radius: var(--r-sm); }
  li.waiting { opacity: 0.65; }
  .mark { font-weight: 700; text-align: center; }
  .ico { display: inline-flex; color: var(--subtext0); }
  .who { min-width: 0; overflow-wrap: anywhere; }
  .addr { margin-left: 0.6rem; font-size: var(--fs-xs); }
  .ms { margin-left: 0.6rem; }
  .borrowed { display: block; font-size: var(--fs-xs); }
  li.open .mark, li.ok .mark, li.ok .said { color: var(--green-text); }
  li.failed .mark, li.failed .said { color: var(--red-text); }
  li.reached .mark, li.reached .said, li.more .mark, li.more .said { color: var(--yellow-text); }
  pre { white-space: pre-wrap; overflow-wrap: anywhere; background: var(--mantle); padding: 0.5rem; border-radius: var(--r-sm); }
</style>

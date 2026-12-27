<script lang="ts">
  // Check all logins of a folder or selection: signs in on each with what is
  // saved, one after another, without opening a shell.
  import { onMount } from "svelte";
  import { api } from "./api";
  import { askOpen, openTarget } from "./askOpen";
  import { checkLogin, withResult, type LoginResult } from "./credentialLogins";
  import { fleet, fleetHostName, type FleetOpen } from "./fleetStore.svelte";
  import FleetShell from "./FleetShell.svelte";
  import { tree } from "./stores.svelte";
  import { openTogether } from "./openTogether";
  import LoginResults from "./LoginResults.svelte";

  let { scope }: { scope: FleetOpen } = $props();

  // One that is switched off is not signed in to, as in the check of a credential.
  const ids = $derived(scope.ids.filter((id) => {
    if (!id.startsWith("dyn:")) return !tree.isConnectionDisabled(id);
    const t = openTarget(id);
    return !t?.folderId || !tree.isDynamicEntryDisabled(t.folderId, id.slice(4));
  }));
  let results = $state<LoginResult[]>([]);
  let total = $state(0);
  let running = $state(false);
  let done = $state(0), going = $state(0);
  let stopped = false;
  let run = ""; // the check under way, for its cancel

  // only: these again, whose host keys are trusted by now.
  async function check(only?: string[]) {
    if (running) return;
    running = true;
    stopped = false;
    try {
      const list = [...(only ?? ids)]; // what the question is about, whatever changes meanwhile
      if (!only && !(await askOpen(list))) return;
      if (!only) { total = list.length; results = []; }
      going = list.length;
      done = 0;
      // One answer about a VPN counts for all of them.
      await openTogether(list, async () => {
        for (const id of list) {
          if (stopped) break;
          run = crypto.randomUUID();
          const r = await checkLogin({ id, name: fleetHostName(id) }, run);
          if (stopped) break;
          results = withResult(results, r);
          done++;
        }
      });
    } finally {
      running = false;
    }
  }
  function stop() {
    stopped = true;
    if (running && run) void api.connectionCheckCancel(run);
  }
  onMount(() => { void check(); return stop; });

  const bad = $derived(results.filter((r) => r.tone === "err").length);
  const fresh = $derived(results.filter((r) => r.newKey).length);
  const open = $derived(results.filter((r) => r.tone === "warn").length - fresh);
  const screens = $derived(results.filter((r) => r.untried).length);
  const said = $derived(running ? `Checking ${Math.min(done + 1, going)} of ${going}...`
    : !results.length ? "" : [`${results.length - bad - open - screens - fresh} of ${results.length} sign in`, screens ? `${screens} opened as a screen, tried without a login` : "", bad ? `${bad} do${bad === 1 ? "es" : ""} not` : "", open ? `${open} would ask you for something` : "", fresh ? `${fresh} not tried, the host key is new` : "",
      results.length < total ? `stopped before the other ${total - results.length}` : ""].filter(Boolean).join(", ") + ".");
</script>

<FleetShell
  title="Check all logins"
  sub={`${scope.label} · ${ids.length} host${ids.length === 1 ? "" : "s"} · signs in with what is saved, opens no shell`}
  onClose={() => fleet.close()}
>
  {#if said}<p class="fdim" role="status">{said}</p>{/if}
  <LoginResults {results} {running} recheck={(l) => void check(l)} onLeave={() => fleet.close()} />

  {#snippet footer()}
    <button class="fbtn" onclick={() => fleet.close()}>Close</button>
    {#if running}
      <button class="fbtn" onclick={stop}>Stop</button>
    {:else}
      <button class="fbtn primary" onclick={() => check()}>{results.length ? "Check again" : "Check"}</button>
    {/if}
  {/snippet}
</FleetShell>

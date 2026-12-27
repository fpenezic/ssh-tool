<script lang="ts">
  // Mounted once in App: whichever fleet dialog is open, over its hosts.
  import { onMount } from "svelte";
  import { fleet, fleetHostName } from "./fleetStore.svelte";
  import { savedCommands } from "./savedCommands.svelte";
  import { EventsOn } from "./wailsRuntime";
  import BatchExecModal from "./BatchExecModal.svelte";
  import LoginsModal from "./LoginsModal.svelte";
  import FactsModal from "./FactsModal.svelte";
  import TlsModal from "./TlsModal.svelte";
  import CompareModal from "./CompareModal.svelte";
  import CopyKeyModal from "./CopyKeyModal.svelte";
  import UploadModal from "./UploadModal.svelte";
  import DownloadModal from "./DownloadModal.svelte";

  onMount(() => {
    void fleet.init();
    void savedCommands.load();
    // A pull brings other snippets, a match moves their servers.
    const offs = ["profile_reloaded", "catalog_changed"].map((e) => EventsOn(e, () => { void savedCommands.load(); }));
    offs.push(EventsOn("profile_reloaded", () => fleet.forgetAllFacts()));
    return () => offs.forEach((off) => off());
  });
</script>

<!-- Upload / download stay mounted while minimised, so the transfer keeps
     its progress and results; FleetShell draws nothing meanwhile. -->
{#if fleet.transfer}
  {#key fleet.transfer}
    {#if fleet.transfer.tool === "upload"}
      <UploadModal scope={fleet.transfer} />
    {:else}
      <DownloadModal scope={fleet.transfer} />
    {/if}
  {/key}
{/if}

{#if fleet.open}
  {#key fleet.open}
    {#if fleet.open.tool === "run"}
      <BatchExecModal onClose={() => fleet.close()} hostsOverride={fleet.open.ids.map((id) => ({ connection_id: id, name: fleetHostName(id), hostname: "" }))}
        folderIds={fleet.open.folderIds} saved={fleet.open.saved} />
    {:else if fleet.open.tool === "logins"}
      <LoginsModal scope={fleet.open} />
    {:else if fleet.open.tool === "facts"}
      <FactsModal scope={fleet.open} />
    {:else if fleet.open.tool === "tls"}
      <TlsModal scope={fleet.open} />
    {:else if fleet.open.tool === "compare"}
      <CompareModal scope={fleet.open} />
    {:else}
      <CopyKeyModal scope={fleet.open} />
    {/if}
  {/key}
{/if}

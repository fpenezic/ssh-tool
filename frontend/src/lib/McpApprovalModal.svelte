<script lang="ts">
  // Approval modal for an LLM (MCP bridge) command. For a "run" request the
  // choices are Run (execute via side channel) or Deny. For a "type" request
  // the choice is Type-into-terminal (inject the text at the prompt with NO
  // Enter, so the user reviews and submits) or Deny. A "file" request is
  // download_file wanting to write a remote file to the local disk.
  import { IconBot, IconInfo, IconAlertTriangle, IconKey } from "./iconMap";
  import type { McpDecision } from "./api";
  import { onMount } from "svelte";
  import { modalKeys } from "./modalKeys";
  import { StrayClick } from "./strayClick";
  import { showHidden } from "./hiddenText";

  interface Props {
    sessionName: string;
    kind: "run" | "type" | "connect" | "file";
    command: string;
    // The LLM's own account of the command (unverified) and what ssh-tool
    // spotted in the command itself.
    explanation?: string;
    risks?: string[];
    // Approving gives the saved password to sudo; sudoRemember offers to do
    // that without a question until the session ends.
    sudoPassword?: boolean;
    sudoRemember?: boolean;
    queueLength?: number;
    onRespond: (decision: McpDecision) => void;
  }
  let { sessionName, kind, command, explanation, risks = [], sudoPassword = false, sudoRemember = false, queueLength = 0, onRespond }: Props = $props();

  // Only a click meant for this question approves it: the one before may just
  // have been answered by a double-click.
  const clicks = new StrayClick();
  onMount(() => clicks.watch());
  const approve = (e: MouseEvent, d: McpDecision) => { if (clicks.meant(e)) onRespond(d); };

  let remember = $state(false);

  const title = $derived(
    kind === "run" ? "run a command"
    : kind === "type" ? "type into the terminal"
    : kind === "file" ? "download a file"
    : "open a connection",
  );
</script>

<div class="overlay" role="dialog" aria-modal="true">
  <div class="modal" use:modalKeys={{ onEscape: () => onRespond("deny") }}>
    <header>
      <span class="icon"><IconBot size={18} /></span>
      <h1>LLM wants to {title}</h1>
    </header>
    {#if kind === "connect"}
      <p>
        An external LLM is requesting to open an SSH session for
        <strong>{showHidden(sessionName)}</strong> and work on it. Approving spends the saved
        credentials for this connection.
      </p>
      <p>
        Access once connected:
        <strong>{command === "read" ? "read only (terminal output)" : "read and run (each change asks you first)"}</strong>
      </p>
    {:else}
      <p>
        An external LLM is requesting to
        {kind === "run" ? "run this command on"
          : kind === "file" ? "copy a file from"
          : "type this into"}
        <strong>{showHidden(sessionName)}</strong>. Review it before allowing.
      </p>
      {#if explanation}
        <div class="expl">
          <div class="expl-label">What the LLM says it does <span class="unverified">not verified - check it against the command</span></div>
          <p class="expl-text">{showHidden(explanation)}</p>
        </div>
      {/if}
      <pre class="cmd">{showHidden(command)}</pre>
      {#if risks.length > 0}
        <div class="risks">
          <div class="risks-label"><IconAlertTriangle size={13} /> ssh-tool sees in the command:</div>
          <ul>
            {#each risks as r (r)}<li>{r}</li>{/each}
          </ul>
        </div>
      {/if}
      {#if sudoPassword}
        <div class="sudo">
          <div class="sudo-label"><IconKey size={13} /> sudo asks for a password on this server</div>
          <p>If you allow it, the app gives sudo the password saved for this connection. It is not shown to the LLM.</p>
          {#if sudoRemember}
            <p>On an auto-run session the LLM can change this login's start files without asking, and with them catch a password: allow it only where you would leave the LLM alone as root.</p>
            <label><input type="checkbox" bind:checked={remember} /> Remember for this session</label>
            <p class="hint">Later sudo commands then run without this question, like the rest of an auto-run session, until it disconnects or you stop sharing it.</p>
          {/if}
        </div>
      {/if}
    {/if}

    {#if kind === "file"}
      <p class="hint">
        The file is written to the mcp-downloads folder in the app's data
        directory - the LLM cannot choose the destination. It could already
        read this file; approving lets it land a copy on this machine.
      </p>
    {:else if kind === "type"}
      <p class="hint">
        On approval the text is typed at the prompt without pressing Enter -
        you review it in the terminal and submit it yourself.
      </p>
    {:else if kind === "run"}
      <p class="hint">
        {sudoRemember ? "This session runs commands without asking, but this one needs your saved password."
          : "This command isn't on the read-only allowlist, so it needs your approval."}
        It runs on a side channel and its output goes back to the LLM.
      </p>
    {:else}
      <p class="hint">
        The session opens as if you clicked Connect, and is then shared with the
        LLM. A host-key prompt may still appear the first time.
      </p>
    {/if}

    {#if queueLength > 0}
      <p class="queue-hint">
        <IconInfo size={13} /> <strong>{queueLength}</strong> more request{queueLength === 1 ? "" : "s"} waiting after this one.
      </p>
    {/if}

    <div class="row">
      <button data-autofocus onclick={() => onRespond("deny")}>Deny</button>
      {#if kind === "run"}
        <button class="primary" onclick={(e) => approve(e, sudoRemember && remember ? "run-session" : "run")}>Run command</button>
      {:else if kind === "file"}
        <button class="primary" onclick={(e) => approve(e, "run")}>Download file</button>
      {:else if kind === "connect"}
        <button class="primary" onclick={(e) => approve(e, "run")}>Connect</button>
      {:else}
        <button class="primary" onclick={(e) => approve(e, "type")}>Type into terminal</button>
      {/if}
    </div>
  </div>
</div>

<style>
  .overlay {
    position: fixed; inset: 0;
    background: rgba(0,0,0,0.6);
    display: flex; align-items: center; justify-content: center;
    z-index: 100;
  }
  .modal {
    background: var(--base); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-md);
    width: min(560px, 92vw); padding: 1.25rem;
    /* A long explanation, command and risk list must not push the buttons
       off a short window. */
    max-height: 90vh; overflow-y: auto;
    box-shadow: 0 10px 40px rgba(0,0,0,0.6);
  }
  header {
    display: flex; align-items: center; gap: 0.5rem;
    margin-bottom: 0.75rem;
  }
  .icon { color: var(--blue); display: inline-flex; }
  h1 { margin: 0; font-size: var(--fs-md); font-weight: 600; }
  p { margin: 0.5rem 0; font-size: var(--fs-sm); line-height: 1.5; }
  .hint { color: var(--overlay0); font-size: var(--fs-sm); }
  .cmd {
    background: var(--crust);
    border: 1px solid var(--surface1);
    border-radius: var(--r-sm);
    padding: 0.5rem 0.6rem;
    margin: 0.6rem 0;
    font-family: ui-monospace, monospace;
    font-size: var(--fs-sm);
    color: var(--text);
    white-space: pre-wrap;
    word-break: break-all;
    max-height: 30vh;
    overflow-y: auto;
  }
  .expl {
    border-left: 3px solid var(--blue);
    background: color-mix(in srgb, var(--blue) 8%, transparent);
    border-radius: var(--r-sm);
    padding: 0.4rem 0.6rem;
    margin: 0.6rem 0 0.4rem;
  }
  .expl-label { font-size: var(--fs-xs); color: var(--blue-text); font-weight: 600; }
  .unverified { font-weight: 400; color: var(--overlay1); margin-left: 0.4rem; }
  .expl-text {
    margin: 0.25rem 0 0; white-space: pre-wrap; overflow-wrap: anywhere;
    max-height: 22vh; overflow-y: auto;
  }
  .risks {
    border-left: 3px solid var(--peach);
    background: color-mix(in srgb, var(--peach) 8%, transparent);
    border-radius: var(--r-sm);
    padding: 0.35rem 0.6rem;
    margin: 0.4rem 0;
    font-size: var(--fs-sm);
  }
  .risks-label { color: var(--peach-text); font-weight: 600; font-size: var(--fs-xs); display: flex; align-items: center; gap: 0.3rem; }
  .risks ul { margin: 0.25rem 0 0; padding-left: 1.1rem; }
  .sudo {
    border-left: 3px solid var(--yellow);
    background: color-mix(in srgb, var(--yellow) 8%, transparent);
    border-radius: var(--r-sm);
    padding: 0.35rem 0.6rem;
    margin: 0.4rem 0;
  }
  .sudo p { margin: 0.25rem 0; }
  .sudo-label { font-weight: 600; font-size: var(--fs-xs); display: flex; align-items: center; gap: 0.3rem; }
  .sudo label { display: flex; align-items: center; gap: 0.4rem; font-size: var(--fs-sm); cursor: pointer; }
  .queue-hint :global(svg) {
    vertical-align: -2px;
  }
  .queue-hint {
    background: var(--crust);
    border-left: 3px solid var(--blue);
    color: var(--blue-text);
    font-size: var(--fs-sm);
    padding: 0.4rem 0.6rem;
    margin-top: 0.8rem;
    border-radius: var(--r-sm);
  }
  .row { display: flex; justify-content: flex-end; gap: 0.5rem; margin-top: 1rem; }
  button {
    background: var(--surface0); color: var(--text); border: 0;
    padding: 0.4rem 0.85rem; border-radius: var(--r-sm);
    cursor: pointer; font: inherit;
  }
  button:hover { background: var(--surface1); }
  button.primary { background: var(--primary); color: var(--on-accent); font-weight: 600; }
  button.primary:hover { background: var(--primary-hover); }
</style>

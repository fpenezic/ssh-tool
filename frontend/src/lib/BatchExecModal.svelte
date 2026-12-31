<script lang="ts">
  // Multi-host command runner. Takes the current connection multi-
  // selection, fans out a single command via the backend BatchExec
  // (no PTY, no interactive auth), and renders one row per host with
  // status / stdout / stderr / exit code.
  //
  // The command can be saved as a snippet, with its servers: then it is on
  // Home and in Ctrl+K, and the next run is one click.

  import { onMount } from "svelte";
  import { errMsg } from "./connectErrors";
  import { askOpen } from "./askOpen";
  import { refusedText } from "./refusedLogin";
  import { api, type BatchHostResult, type SnippetInput, type SnippetTargets, type Snippet } from "./api";
  import { savedCommands, targetsForIds } from "./savedCommands.svelte";
  import { showConfirm } from "./confirmModal.svelte.ts";
  import { fillSnippet, LeftToShell, valuesToAsk } from "./snippetVars";
  import { selection, tree } from "./stores.svelte";
  import { clickOutside } from "./clickOutside";
  import { toast } from "./toast.svelte";

  interface Props {
    onClose: () => void;
    // Optional override host list for callers that target sessions
    // outside the regular connection-multi-select (notably the
    // dynamic-inventory bulk pane in DetailPane). When provided,
    // we use these instead of `selection.selectedConnectionIds()`.
    // Each entry needs connection_id (regular id or "dyn:<entryId>"),
    // name, and hostname - names/hostnames feed the per-row labels
    // since we can't look them up via tree.connectionById for
    // dynamic ids.
    hostsOverride?: Array<{ connection_id: string; name: string; hostname: string }>;
    // The folders the hosts came from: everything in them can be saved
    // with the command.
    folderIds?: string[];
    // Opened on a saved command: its servers that are gone, and whether it
    // runs at once.
    saved?: { snippet: Snippet; missing: string[]; start: boolean };
  }
  let { onClose, hostsOverride, folderIds, saved }: Props = $props();

  // svelte-ignore state_referenced_locally
  let command = $state(saved?.snippet.body ?? "");
  // svelte-ignore state_referenced_locally
  let timeoutSeconds = $state(saved?.snippet.targets?.timeout_seconds || 60);
  // The placeholders of the saved command that is loaded, and the values for them.
  // One typed by hand is the shell's own and stays as it is, as does one whose
  // field is left empty: that is asked once for a command.
  const left = new LeftToShell();
  // svelte-ignore state_referenced_locally
  let loadedBody = $state(saved?.snippet.body ?? "");
  // svelte-ignore state_referenced_locally
  let values = $state<Record<string, string>>(Object.fromEntries(valuesToAsk(saved?.snippet.body ?? "").map((v) => [v.name, v.def])));
  const vars = $derived.by(() => {
    const known = new Set(valuesToAsk(loadedBody).map((v) => v.name));
    return valuesToAsk(command).filter((v) => known.has(v.name));
  });
  const valueOf = (v: { name: string; def: string }) => (values[v.name]?.trim() ? values[v.name] : v.def);
  const empty = $derived(vars.filter((v) => !valueOf(v)).map((v) => v.name));
  const unasked = () => empty.filter((n) => !left.has(command.trim(), n));
  // What the shown results are of, values included.
  let ran = $state("");
  let varsEl = $state<HTMLDivElement | null>(null);
  const toVars = () => setTimeout(() => varsEl?.querySelector("input")?.focus(), 0);
  let cmdEl: HTMLTextAreaElement | undefined = $state();

  let running = $state(false);
  // Whether every result row is expanded. Default true so the user
  // sees all stdout at a glance - typical workflow is "run X on N
  // hosts, eyeball output across the board". The earlier default
  // (only error / non-zero rows open) hid clean output and forced
  // a click per host, which defeats the point of running in batch.
  let expandAll = $state(true);
  let results = $state<BatchHostResult[]>([]);
  let errorMsg = $state<string | null>(null);

  // Snippet save state - visible after the user has run something
  // they want to keep.
  // svelte-ignore state_referenced_locally
  let snippetName = $state(saved?.snippet.name ?? "");
  // What is saved as its servers: the ones it has, all in the folders, the
  // ones here, or none.
  // svelte-ignore state_referenced_locally
  let saveServers = $state<"keep" | "folder" | "ids" | "none">(saved ? "keep" : folderIds?.length ? "folder" : "ids");
  let saveOpen = $state(false);
  let saving = $state(false);
  let saveErr = $state<string | null>(null);
  let savedHint = $state<string | null>(null);

  // Snippet picker. Global snippets ("" = all global). The
  // dropdown loads on first open so we don't fetch every modal
  // mount; once loaded it stays cached for the session.
  let snippetPickerOpen = $state(false);
  let availableSnippets = $state<Snippet[]>([]);
  let snippetsLoaded = $state(false);
  let listErr = $state<string | null>(null);
  let snippetQuery = $state("");
  async function ensureSnippetsLoaded(again = false) {
    if (snippetsLoaded && !again) return;
    try {
      // Global only - batch exec runs across N hosts so per-host
      // snippets don't make sense as a single command source.
      availableSnippets = (await api.snippetsList("")) ?? [];
      listErr = null;
    } catch (e) {
      console.warn("load snippets for batch picker:", e);
      listErr = errMsg(e);
      return; // what was read before stays, and the next look tries again
    }
    snippetsLoaded = true;
  }
  const filteredSnippets = $derived(() => {
    const q = snippetQuery.trim().toLowerCase();
    if (!q) return availableSnippets;
    return availableSnippets.filter((s) =>
      s.name.toLowerCase().includes(q) ||
      s.body.toLowerCase().includes(q)
    );
  });
  function loadSnippetIntoCommand(snip: Snippet) {
    command = loadedBody = snip.body;
    values = Object.fromEntries(valuesToAsk(snip.body).map((v) => [v.name, v.def]));
    snippetPickerOpen = false;
    snippetQuery = "";
    if (vars.length) toVars();
    else setTimeout(() => cmdEl?.focus(), 0);
  }

  const ids = $derived(
    hostsOverride
      ? hostsOverride.map((h) => h.connection_id)
      : selection.selectedConnectionIds()
  );
  // Cache override name/hostname lookups for the optimistic
  // placeholder rows (regular ids fall through to tree lookup).
  const overrideById = $derived(
    new Map((hostsOverride ?? []).map((h) => [h.connection_id, h])),
  );
  const hostsPreview = $derived(
    ids.slice(0, 6).map((id) => {
      const o = overrideById.get(id);
      if (o) return o.name;
      return tree.connectionById(id)?.name ?? id;
    }),
  );

  onMount(() => {
    setTimeout(() => cmdEl?.focus(), 0);
    if (saved?.start) {
      // At once when there is nothing to fill in, or it was left to the shell before.
      if (vars.some((v) => valueOf(v)) || unasked().length) toVars();
      else void run();
    }
    return () => { gone = true; };
  });

  let allowed = false;
  let asking = false;
  let gone = false;
  async function run() {
    if (!command.trim()) return;
    if (running || asking) return;
    if (ids.length === 0) { errorMsg = "No connections selected"; return; }
    // The clicks that answer are outside of this dialog, and do not close it.
    asking = true;
    try {
      const ask = unasked();
      if (ask.length) {
        const go = await showConfirm({
          title: `Run without a value for ${ask.join(", ")}?`,
          message: `${ask.map((n) => "${" + n + "}").join(", ")} goes to the server as it is. That is right when the command sets it itself (a loop, for example); otherwise the shell there puts nothing in its place.\n\nNot asked again for this command.`,
          okLabel: "Run as it is",
          danger: true,
          focusCancel: true,
        });
        if (gone) return;
        if (!go) { toVars(); return; }
        left.add(command.trim(), ask);
      }
      // One yes is for these connections while the dialog is open.
      if (!allowed) allowed = await askOpen(ids, true);
    } finally {
      setTimeout(() => { asking = false; }, 0);
    }
    if (!allowed || gone) return;
    const sent = fillSnippet(command.trim(), Object.fromEntries(vars.filter((v) => valueOf(v)).map((v) => [v.name, valueOf(v)])));
    errorMsg = null;
    running = true;
    ran = sent;
    // Optimistic placeholders so the user sees something the moment
    // they hit Run.
    results = ids.map((id) => {
      const c = tree.connectionById(id);
      return {
        connection_id: id,
        hostname: c?.hostname ?? overrideById.get(id)?.hostname ?? "",
        name: c?.name ?? overrideById.get(id)?.name ?? id,
        state: "skipped" as const,
        stdout: "",
        stderr: "",
        exit_code: 0,
        duration_ms: 0,
      };
    });
    try {
      const out = await api.batchExec({
        connection_ids: ids,
        command: sent,
        timeout_seconds: timeoutSeconds || 60,
      });
      // Re-order to match request order even if backend returned out of order.
      const byId = new Map(out.map((r) => [r.connection_id, r]));
      results = ids.map((id) => byId.get(id) ?? results.find((r) => r.connection_id === id)!);
    } catch (e: any) {
      errorMsg = errMsg(e);
    } finally {
      running = false;
    }
  }

  function exitColor(r: BatchHostResult): string {
    if (r.state === "error") return "var(--red)";
    if (r.exit_code === 0) return "var(--green)";
    return "var(--yellow)";
  }

  // Saving under the name of a snippet that is there replaces it.
  const replaces = $derived(
    // Names are not unique: the one that was opened, under its own name.
    saved?.snippet.name === snippetName.trim() && (!snippetsLoaded || availableSnippets.some((s) => s.id === saved.snippet.id)) ? saved.snippet
    : availableSnippets.find((s) => !s.connection_id && s.name === snippetName.trim()));

  function serversToSave(): SnippetTargets | undefined {
    const timeout_seconds = timeoutSeconds === 60 ? undefined : timeoutSeconds || undefined;
    if (saveServers === "none") return { items: [] };
    if (saveServers === "keep") return { items: saved?.snippet.targets?.items ?? [], timeout_seconds };
    if (saveServers === "folder") {
      return { items: (folderIds ?? []).map((id) => ({ folder_id: id, name: tree.folderById(id)?.name ?? "folder" })), timeout_seconds };
    }
    const items = targetsForIds(ids);
    if (items.length < new Set(ids).size) throw new Error("The inventory was refreshed meanwhile. Open Run command again to save its servers");
    return { items, timeout_seconds };
  }

  async function saveAsSnippet() {
    saveErr = null;
    if (saving) return;
    if (!snippetName.trim() || !command.trim()) {
      saveErr = "Name and body required";
      return;
    }
    saving = true;
    try {
      const shown = replaces?.id;
      await ensureSnippetsLoaded(); // whether the name is taken
      if (!snippetsLoaded) throw new Error(`The saved commands could not be read: ${listErr}`);
      const old = replaces;
      if (old && old.id !== shown) {
        saveErr = `"${old.name}" is there already. Press Replace to overwrite it`;
        return;
      }
      const input: SnippetInput = {
        connection_id: null,
        name: snippetName.trim(),
        body: command.trim(),
        tags: old?.tags ?? ["batch"],
        targets: serversToSave(),
      };
      if (old) await api.snippetUpdate(old.id, input);
      else await api.snippetCreate(input);
      await Promise.all([savedCommands.load(), ensureSnippetsLoaded(true)]);
      savedHint = !input.targets?.items.length ? "Saved to the snippets" : "Saved, also on Home";
      setTimeout(() => { savedHint = null; saveOpen = false; }, 1800);
    } catch (e: any) {
      saveErr = errMsg(e);
    } finally {
      saving = false;
    }
  }

  // Aggregates for the header.
  const okCount = $derived(results.filter((r) => r.state === "ok" && r.exit_code === 0).length);
  const nonZeroCount = $derived(results.filter((r) => r.state === "ok" && r.exit_code !== 0).length);
  const errCount = $derived(results.filter((r) => r.state === "error").length);

  // A copied batch is nearly always on its way into a chat window, so what
  // matters is that it lands there readable: the host name as a heading and
  // the output inside a code block, which is exactly what a <pre> becomes when
  // Teams / Slack / Outlook paste HTML. Copying plain text loses that - the
  // whole thing arrives as one undifferentiated wall.
  //
  // Only failures carry their status. On a healthy host the exit code and the
  // timing are noise to whoever receives this; on a host that refused or
  // errored, the absence of output IS the message, so say why.
  function statusNote(r: BatchHostResult): string {
    if (r.state === "error") return errorOf(r);
    if (r.state === "skipped") return "skipped";
    if (r.exit_code !== 0) return `exit ${r.exit_code}`;
    return "";
  }

  function errorOf(r: BatchHostResult): string {
    const why = r.refused ? refusedText(r.refused) : "";
    if (why) return r.refused?.jump ? `Jump host ${r.refused.jump}: ${why}` : why;
    return r.error?.trim() || "failed";
  }

  function hostLabel(r: BatchHostResult): string {
    return r.name && r.name !== r.hostname ? `${r.name} (${r.hostname})` : (r.hostname || r.name);
  }

  function bodyOf(r: BatchHostResult): string {
    const body = [r.stdout, r.stderr].filter((s) => s && s.trim()).join("\n");
    return body.replace(/\s+$/, "");
  }

  const esc = (s: string) =>
    s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");

  function resultsAsHtml(): string {
    const out: string[] = [`<p><code>${esc(ran)}</code></p>`];
    for (const r of results) {
      const note = statusNote(r);
      out.push(`<p><b>${esc(hostLabel(r))}</b>${note ? ` - ${esc(note)}` : ""}</p>`);
      const body = bodyOf(r);
      if (body) out.push(`<pre>${esc(body)}</pre>`);
    }
    return out.join("\n");
  }

  // Plain-text twin, used as the text/plain flavour of the same clipboard write
  // (and as the fallback when the async clipboard API is unavailable).
  function resultsAsText(): string {
    const parts: string[] = [`$ ${ran}`, ""];
    for (const r of results) {
      const note = statusNote(r);
      parts.push(hostLabel(r) + (note ? ` - ${note}` : ""));
      const body = bodyOf(r);
      // A host that failed says so in its header; "(no output)" underneath
      // would just repeat it. Only a host that SUCCEEDED and printed nothing
      // needs the line, otherwise its block would look truncated.
      if (body) parts.push(body);
      else if (!note) parts.push("(no output)");
      parts.push("");
    }
    return parts.join("\n");
  }

  let copiedHint = $state(false);
  async function copyAll() {
    const text = resultsAsText();
    try {
      // Write both flavours: rich targets pick up text/html and render the
      // code blocks, plain targets (an editor, a shell) get the same content
      // without markup.
      if (typeof ClipboardItem !== "undefined" && navigator.clipboard?.write) {
        await navigator.clipboard.write([
          new ClipboardItem({
            "text/html": new Blob([resultsAsHtml()], { type: "text/html" }),
            "text/plain": new Blob([text], { type: "text/plain" }),
          }),
        ]);
      } else {
        await api.clipboardSetText(text);
      }
      copiedHint = true;
      setTimeout(() => { copiedHint = false; }, 1600);
    } catch (e: any) {
      // Rich write can be refused (permissions, unfocused document); plain
      // text through the Go side always works, and is better than nothing.
      try {
        await api.clipboardSetText(text);
        copiedHint = true;
        setTimeout(() => { copiedHint = false; }, 1600);
      } catch {
        toast.err("Copy failed: " + errMsg(e));
      }
    }
  }
</script>

<div class="overlay" role="dialog" aria-modal="true" tabindex="-1"
     onkeydown={(e) => { if (e.key === "Escape" && !running) onClose(); }}>
  <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
  <div class="modal" role="document"
       use:clickOutside={{ onOutside: () => { if (!running && !asking) onClose(); } }}
       onkeydown={(e) => e.stopPropagation()}>
    <header>
      <strong>{saved ? `${saved.snippet.name} on` : "Run command on"} {ids.length === 1 ? hostsPreview[0] : `${ids.length} hosts`}</strong>
      <button class="close" onclick={onClose} title="Close" disabled={running}>✕</button>
    </header>

    {#if ids.length > 1}
    <div class="hosts-preview">
      {hostsPreview.join(", ")}
      {#if ids.length > hostsPreview.length}
        <span class="more">+ {ids.length - hostsPreview.length} more</span>
      {/if}
    </div>
    {/if}

    {#if saved?.missing.length}
      <div class="note">No longer here, left out: {saved.missing.join(", ")}</div>
    {/if}

    <div class="cmd-section">
      <label class="cmd-label" for="batch-cmd">Command</label>
      <textarea
        id="batch-cmd"
        bind:this={cmdEl}
        bind:value={command}
        rows="3"
        placeholder="uname -a"
        spellcheck="false"
        onkeydown={(e) => {
          if ((e.ctrlKey || e.metaKey) && e.key === "Enter" && !running) run();
        }}
      ></textarea>
      {#if vars.length}
        <div class="vars" bind:this={varsEl}>
          {#each vars as v (v.name)}
            <label>
              <span>{v.name}</span>
              <input bind:value={values[v.name]} placeholder={v.def || "value, or empty for the shell"} spellcheck="false" autocomplete="off"
                onkeydown={(e) => { if (e.key === "Enter" && !running) { e.preventDefault(); void run(); } }} />
            </label>
          {/each}
        </div>
      {/if}
      <div class="cmd-row">
        <label class="num">
          <span>Timeout (s)</span>
          <input type="number" min="1" max="600" bind:value={timeoutSeconds} />
        </label>
        <div class="grow"></div>
        <div class="snippet-picker-wrap">
          <button
            onclick={() => {
              snippetPickerOpen = !snippetPickerOpen;
              if (snippetPickerOpen) ensureSnippetsLoaded();
            }}
            title="Load a saved snippet into the command field"
          >
            {snippetPickerOpen ? "Cancel" : "Load snippet…"}
          </button>
          {#if snippetPickerOpen}
            <div class="snippet-picker" role="listbox">
              <input
                type="text"
                class="snippet-search"
                placeholder="Filter snippets…"
                bind:value={snippetQuery}
                onkeydown={(e) => {
                  if (e.key === "Escape") {
                    snippetPickerOpen = false;
                    e.stopPropagation();
                  } else if (e.key === "Enter" && filteredSnippets().length > 0) {
                    loadSnippetIntoCommand(filteredSnippets()[0]);
                    e.preventDefault();
                    e.stopPropagation();
                  }
                }}
              />
              <div class="snippet-list">
                {#if filteredSnippets().length === 0}
                  <div class="snippet-empty">
                    {snippetsLoaded ? "No matches." : listErr ?? "Loading…"}
                  </div>
                {:else}
                  {#each filteredSnippets() as s (s.id)}
                    <button
                      class="snippet-item"
                      onclick={() => loadSnippetIntoCommand(s)}
                      title={s.body}
                    >
                      <span class="snippet-name">{s.name}</span>
                      <span class="snippet-preview">{s.body.slice(0, 80)}</span>
                    </button>
                  {/each}
                {/if}
              </div>
            </div>
          {/if}
        </div>
        <button
          onclick={() => { saveOpen = !saveOpen; saveErr = null; if (saveOpen) void ensureSnippetsLoaded(true); }}
          disabled={!command.trim()}
          title="Keep the command, with its servers if you like, to run it again with one click"
        >
          {saveOpen ? "Cancel save" : "Save…"}
        </button>
        <button class="primary" onclick={run} disabled={running || !command.trim()}>
          {running ? "Running…" : `Run (${ids.length})`}
        </button>
      </div>
      {#if saveOpen}
        <div class="save-row">
          <input
            placeholder="Name, e.g. Morning check"
            aria-label="Name"
            bind:value={snippetName}
            onkeydown={(e) => { if (e.key === "Enter") saveAsSnippet(); }}
          />
          <select bind:value={saveServers} aria-label="Servers saved with it">
            {#if saved}<option value="keep">On its servers: {savedCommands.where(saved.snippet)}</option>{/if}
            {#if folderIds?.length}
              <option value="folder">On everything in {folderIds.map((id) => tree.folderById(id)?.name ?? "the folder").join(", ")}, also what is added later</option>
            {/if}
            <option value="ids">On {ids.length === 1 ? hostsPreview[0] : `these ${ids.length} servers`}</option>
            <option value="none">The command only</option>
          </select>
          <button onclick={saveAsSnippet} disabled={saving || !snippetName.trim()} title={replaces ? `Replaces the saved "${replaces.name}"` : ""}>
            {saving ? "…" : replaces ? "Replace" : "Save"}
          </button>
          {#if savedHint}<span class="ok-pill">{savedHint}</span>{/if}
          {#if saveErr}<span class="err inline">{saveErr}</span>{/if}
        </div>
      {/if}
    </div>

    {#if errorMsg}
      <div class="err">⚠ {errorMsg}</div>
    {/if}

    {#if results.length > 0}
      <div class="summary">
        <span class="pill ok">✓ {okCount}</span>
        {#if nonZeroCount > 0}<span class="pill warn">⚠ {nonZeroCount} non-zero</span>{/if}
        {#if errCount > 0}<span class="pill bad">✕ {errCount}</span>{/if}
        {#if running}<span class="dim">running…</span>{/if}
        <div class="spacer"></div>
        <button
          class="copy-all"
          onclick={copyAll}
          disabled={running}
          title="Copy every host's output, each block labelled with the host it came from"
        >
          {copiedHint ? "✓ Copied" : "Copy all"}
        </button>
        <label class="expand-toggle">
          <input type="checkbox" bind:checked={expandAll} />
          <span>Expand all</span>
        </label>
      </div>
      <div class="results">
        {#each results as r (r.connection_id)}
          <details class="host" open={expandAll || r.state === "error" || (r.state === "ok" && r.exit_code !== 0)}>
            <summary>
              <span class="state-dot" style:background={exitColor(r)}></span>
              <span class="name">{r.name}</span>
              <span class="meta">
                {#if r.state === "error"}
                  error: {errorOf(r)}
                {:else if r.state === "skipped"}
                  pending…
                {:else}
                  exit {r.exit_code} · {r.duration_ms} ms
                {/if}
              </span>
            </summary>
            {#if r.stdout}
              <pre class="stdout">{r.stdout}</pre>
            {/if}
            {#if r.stderr}
              <pre class="stderr">{r.stderr}</pre>
            {/if}
            {#if !r.stdout && !r.stderr && r.state === "ok"}
              <div class="empty-out">(no output)</div>
            {/if}
          </details>
        {/each}
      </div>
    {/if}
  </div>
</div>

<style>
  .overlay {
    position: fixed; inset: 0;
    background: rgba(0, 0, 0, 0.55);
    display: flex; align-items: flex-start; justify-content: center;
    z-index: 320;
    padding-top: 5vh;
  }
  .modal {
    background: var(--base); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-md);
    width: min(900px, 95vw);
    max-height: 88vh;
    display: flex; flex-direction: column;
    overflow: hidden;
    box-shadow: 0 20px 60px rgba(0,0,0,0.6);
  }
  header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 0.55rem 0.9rem;
    background: var(--mantle);
    border-bottom: 1px solid var(--surface0);
    font-size: var(--fs-md);
  }
  .close {
    background: transparent; color: var(--subtext0); border: 0;
    cursor: pointer; font: inherit; padding: 0 0.4rem;
  }
  .close:hover:not(:disabled) { color: var(--red-text); }
  .hosts-preview {
    padding: 0.4rem 0.9rem;
    background: var(--crust);
    border-bottom: 1px solid var(--surface0);
    font-size: var(--fs-sm);
    color: var(--subtext0);
  }
  .more { color: var(--overlay0); }
  .cmd-section {
    padding: 0.55rem 0.9rem;
    border-bottom: 1px solid var(--surface0);
  }
  .cmd-label {
    font-size: var(--fs-sm);
    color: var(--subtext0);
    display: block;
    margin-bottom: 0.25rem;
  }
  textarea {
    width: 100%;
    background: var(--mantle); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-sm);
    padding: 0.45rem 0.6rem;
    font-family: ui-monospace, "JetBrains Mono", monospace;
    font-size: var(--fs-sm);
  }
  .cmd-row {
    display: flex;
    gap: 0.5rem;
    align-items: center;
    margin-top: 0.5rem;
  }
  .cmd-row label.num {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    color: var(--subtext0);
    font-size: var(--fs-sm);
  }
  .cmd-row input[type="number"] {
    width: 4.5rem;
    background: var(--mantle); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-sm);
    padding: 0.25rem 0.4rem;
    font: inherit;
    font-size: var(--fs-sm);
  }
  .grow { flex: 1; }
  .cmd-row button {
    background: var(--surface0); color: var(--text); border: 0;
    border-radius: var(--r-sm); padding: 0.35rem 0.85rem;
    cursor: pointer; font: inherit; font-size: var(--fs-sm);
  }
  .cmd-row button:hover:not(:disabled) { background: var(--surface1); }
  .cmd-row button:disabled { opacity: 0.5; cursor: not-allowed; }
  .cmd-row button.primary { background: var(--primary); color: var(--on-accent); font-weight: 600; }
  .cmd-row button.primary:hover:not(:disabled) { background: var(--primary-hover); }
  .vars { display: flex; flex-wrap: wrap; gap: 0.5rem; }
  .vars label { display: flex; align-items: center; gap: 0.4rem; font-size: var(--fs-sm); color: var(--subtext0); }
  .vars input { background: var(--mantle); color: var(--text); border: 1px solid var(--surface1); border-radius: var(--r-sm); padding: 0.3rem 0.5rem; font: inherit; }
  .save-row {
    display: flex; gap: 0.4rem; align-items: center;
    margin-top: 0.5rem;
  }
  .save-row select { max-width: 24rem; min-width: 0; }
  .save-row input, .save-row select {
    background: var(--mantle); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-sm);
    padding: 0.3rem 0.5rem; font: inherit; font-size: var(--fs-sm);
  }
  .save-row input { flex: 1; max-width: 28rem; min-width: 8rem; }
  .save-row button {
    background: var(--surface0); color: var(--text); border: 0;
    border-radius: var(--r-sm); padding: 0.35rem 0.85rem; flex-shrink: 0;
    cursor: pointer; font: inherit; font-size: var(--fs-sm);
  }
  .save-row button:hover:not(:disabled) { background: var(--surface1); }
  .save-row button:disabled { opacity: 0.5; cursor: not-allowed; }
  .note {
    padding: 0.4rem 0.9rem; font-size: var(--fs-sm); color: var(--yellow-text);
    border-bottom: 1px solid var(--surface0);
  }
  .ok-pill {
    color: var(--green-text); font-size: var(--fs-sm);
  }

  .err {
    padding: 0.45rem 0.9rem;
    background: color-mix(in oklab, var(--red) 14%, var(--bg-panel));
    color: var(--tint-text, var(--red-text));
    font-size: var(--fs-sm);
    border-bottom: 1px solid var(--surface0);
  }
  .err.inline { padding: 0; background: transparent; border: 0; font-size: var(--fs-xs); }

  .summary {
    display: flex; gap: 0.5rem; align-items: center;
    padding: 0.4rem 0.9rem;
    border-bottom: 1px solid var(--surface0);
    background: var(--crust);
  }
  .pill {
    padding: 0.05rem 0.5rem;
    border-radius: 999px;
    font-size: var(--fs-xs);
    font-weight: 600;
  }
  .pill.ok { background: var(--surface0); color: var(--green-text); }
  .pill.warn { background: var(--surface0); color: var(--tint-text, var(--yellow-text)); }
  .pill.bad { background: var(--surface0); color: var(--red-text); }
  .dim { color: var(--overlay0); font-size: var(--fs-xs); }
  .summary .spacer { flex: 1; }
  .copy-all {
    font-size: var(--fs-xs);
    padding: 0.15rem 0.6rem;
    border-radius: var(--r-sm);
    border: 1px solid var(--surface1);
    background: var(--surface0);
    color: var(--subtext1);
    cursor: pointer;
  }
  .copy-all:hover:not(:disabled) { background: var(--surface1); color: var(--text); }
  .copy-all:disabled { opacity: 0.5; cursor: default; }
  .expand-toggle {
    display: flex; align-items: center; gap: 0.3rem;
    font-size: var(--fs-xs); color: var(--subtext0);
    cursor: pointer; user-select: none;
  }
  .expand-toggle input { cursor: pointer; }

  .results {
    flex: 1;
    overflow-y: auto;
    padding: 0.4rem 0.6rem;
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
  }
  .host {
    background: var(--crust);
    border: 1px solid var(--surface0);
    border-radius: var(--r-sm);
  }
  .host summary {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    padding: 0.35rem 0.55rem;
    cursor: pointer;
    list-style: none;
    /* Dragging a selection across several hosts should pick up the host
       names, not just the output blocks - the output is meaningless to
       whoever you paste it to without them. WebKit treats <summary> as a
       control and drops its text from a range selection unless the text is
       explicitly selectable. */
    -webkit-user-select: text;
    user-select: text;
  }
  .host summary::-webkit-details-marker { display: none; }
  .state-dot {
    width: 9px; height: 9px; border-radius: 50%;
    flex-shrink: 0;
  }
  .host .name { color: var(--text); font-size: var(--fs-sm); flex: 1; min-width: 0; }
  .host .meta {
    color: var(--overlay1); font-size: var(--fs-xs);
    overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  }
  pre.stdout, pre.stderr {
    margin: 0;
    padding: 0.4rem 0.6rem;
    background: var(--mantle);
    color: var(--text);
    font-family: ui-monospace, monospace;
    font-size: var(--fs-sm);
    white-space: pre-wrap;
    word-break: break-word;
    border-top: 1px solid var(--surface0);
    max-height: 18rem;
    overflow-y: auto;
  }
  pre.stderr { color: var(--red-text); }
  .empty-out {
    padding: 0.4rem 0.6rem;
    color: var(--overlay0);
    font-size: var(--fs-xs);
    font-style: italic;
    border-top: 1px solid var(--surface0);
  }

  .snippet-picker-wrap { position: relative; }
  .snippet-picker {
    position: absolute;
    bottom: 100%;
    right: 0;
    margin-bottom: 0.3rem;
    width: 380px;
    max-height: 320px;
    display: flex; flex-direction: column;
    background: var(--base);
    border: 1px solid var(--surface1);
    border-radius: var(--r-sm);
    box-shadow: 0 4px 14px rgba(0,0,0,0.4);
    z-index: 50;
  }
  .snippet-search {
    background: var(--mantle);
    color: var(--text);
    border: 0;
    border-bottom: 1px solid var(--surface0);
    padding: 0.4rem 0.6rem;
    font: inherit;
    font-size: var(--fs-sm);
    outline: none;
  }
  .snippet-list {
    overflow-y: auto;
    max-height: 260px;
  }
  .snippet-empty {
    padding: 0.6rem;
    color: var(--overlay0);
    font-size: var(--fs-sm);
  }
  .snippet-item {
    display: flex; flex-direction: column;
    align-items: flex-start;
    gap: 0.15rem;
    width: 100%;
    padding: 0.4rem 0.6rem;
    background: transparent;
    border: 0;
    border-bottom: 1px solid var(--surface0);
    color: var(--text);
    cursor: pointer;
    text-align: left;
    font-size: var(--fs-sm);
  }
  .snippet-item:hover { background: var(--surface0); }
  .snippet-item:last-child { border-bottom: 0; }
  .snippet-name { font-weight: 600; }
  .snippet-preview {
    font-family: ui-monospace, monospace;
    font-size: var(--fs-xs);
    color: var(--subtext0);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
    max-width: 100%;
  }
</style>

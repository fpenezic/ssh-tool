<script lang="ts">
  // A query tab: editor on top, results below. It runs on its own server
  // session (app_db.go), so SET, temp tables and an open transaction carry
  // from one run to the next. The SQL lives in the tab state (dbState), the
  // results in its run state, so a remount shows both again.

  import { untrack } from "svelte";
  import { api, type DbHandleInfo, type DbResult } from "./api";
  import { dbTabs, byteOffset, charIndex, type DbTab } from "./dbState.svelte";
  import DbEditor from "./DbEditor.svelte";
  import DbResultGrid from "./DbResultGrid.svelte";
  import type { SqlEngine } from "./dbSql";
  // "Copy as WHERE" in the grid: the engines with a SQL grammar in dbSql.
  const SQL_ENGINES = ["postgres", "mysql", "oracle", "mssql", "db2"];
  import DbPlanNode from "./DbPlanNode.svelte";
  import { showConfirm } from "./confirmModal.svelte.ts";
  import { errMsg } from "./connectErrors";
  import { IconPlay, IconStop, IconSql, IconX } from "./iconMap";

  interface Props {
    sessionId: string;
    tab: DbTab;
    info: DbHandleInfo;
    databases: string[];
    tables: string[];
    // Where each listed table lives: the columns of the ones the text names
    // are fetched for completion.
    tableRefs?: { database: string; schema: string; name: string }[];
    onChange: () => void;
  }
  let { sessionId, tab, info, databases, tables, tableRefs = [], onChange }: Props = $props();

  // Column completion: a table the script names gets its columns described
  // once (a beat after typing stops), and the editor offers them after the
  // table's name or alias-free in the statement.
  let columns = $state<Record<string, string[]>>({});
  const asked = new Set<string>();
  // A tree reload (new tableRefs) may follow an ALTER TABLE: describe again.
  $effect(() => {
    void tableRefs;
    untrack(() => {
      asked.clear();
      columns = {};
    });
  });
  let colTimer: ReturnType<typeof setTimeout> | undefined;
  $effect(() => {
    const text = sqlText.toLowerCase();
    // The tab's own database only: a same-named table elsewhere would
    // offer its columns here.
    const refs = tableRefs.filter((r) => r.database === tab.database);
    clearTimeout(colTimer);
    colTimer = setTimeout(() => {
      for (const r of refs) {
        const key = `${r.database}/${r.schema}/${r.name}`;
        if (asked.has(key) || !mentions(text, r.name.toLowerCase())) continue;
        asked.add(key);
        api.dbDescribe(sessionId, r.database, r.schema, r.name).then(
          (d) => {
            const cols = (d.columns ?? []).map((c) => c.name);
            const next = { ...columns, [r.name]: cols };
            if (r.schema) next[`${r.schema}.${r.name}`] = cols;
            columns = next;
          },
          () => asked.delete(key), // try again after the next pause
        );
      }
    }, 600);
    return () => clearTimeout(colTimer);
  });
  // Whether text names the table: not inside a longer identifier ($ and
  // non-ASCII letters included, which \b does not handle).
  function mentions(text: string, name: string): boolean {
    // By hand, not a lookbehind: older WebKit has none.
    const word = /[\p{L}\p{N}_$]/u;
    for (let at = text.indexOf(name); at >= 0; at = text.indexOf(name, at + 1)) {
      const before = at > 0 ? text[at - 1] : "";
      const after = text[at + name.length] ?? "";
      if (!(before && word.test(before)) && !(after && word.test(after))) return true;
    }
    return false;
  }


  const run = $derived(dbTabs.peek(sessionId, tab.key));
  const live = () => dbTabs.run(sessionId, tab.key);
  let editor = $state<DbEditor | null>(null);
  let maxRows = $state(500);
  let editorH = $state(220);

  // The editor's text, mirrored into the tab state (which is saved). Each
  // effect tracks one side only, or a keystroke would be undone by the
  // other side's stale value.
  let sqlText = $state(untrack(() => tab.sql ?? ""));
  $effect(() => {
    const s = tab.sql ?? "";
    untrack(() => {
      if (s !== sqlText) sqlText = s;
    });
  });
  $effect(() => {
    const v = sqlText;
    untrack(() => {
      if (v !== (tab.sql ?? "")) {
        tab.sql = v;
        onChange();
      }
    });
  });

  // The selection, else the statement under the cursor (flashed).
  async function statementHere(): Promise<string> {
    const s = editor?.selection();
    if (s?.text) return s.text;
    const st = await api.dbStatementAt(info.engine, sqlText, byteOffset(sqlText, s?.cursor ?? 0));
    if (!st) return "";
    const from = charIndex(sqlText, st.start);
    const to = charIndex(sqlText, st.end);
    editor?.flash(from, to);
    return sqlText.slice(from, to);
  }

  // EXPLAIN of the statement under the cursor as a plan tree (estimates
  // only: the statement itself does not run).
  const explainPrefix = $derived(info.engine === "postgres" ? "EXPLAIN (FORMAT JSON) " : info.engine === "mysql" ? "EXPLAIN FORMAT=JSON " : "");
  const plan = $derived(run.plan ?? null);
  const planErr = $derived(run.planErr ?? null);
  function setPlan(p: { statement: string; tree: unknown } | null, e: string | null) {
    const r = live();
    r.plan = p;
    r.planErr = e;
  }
  let explaining = $state(false);
  async function explain() {
    if (run.running || explaining || !explainPrefix) return;
    let stmt: string;
    try {
      stmt = (await statementHere()).trim().replace(/;\s*$/, "");
      // One statement: the backend would run every statement of a
      // selection, a DELETE after the SELECT included.
      const first = stmt ? await api.dbStatementAt(info.engine, stmt, 0) : null;
      if (first && sqlTextEnd(stmt, first.end) < stmt.length) {
        setPlan(null, "Explain takes one statement: the selection holds more than one.");
        return;
      }
    } catch (e) {
      setPlan(null, errMsg(e));
      return;
    }
    if (!stmt) return;
    if (/^explain\b/i.test(stmt)) {
      setPlan(null, "This is an EXPLAIN already: Run shows its output.");
      return;
    }
    explaining = true;
    try {
      const r = await api.dbRun(sessionId, tab.key, tab.database, explainPrefix + stmt, 10);
      const res = (r.results ?? [])[0];
      if (!res || res.error) {
        setPlan(null, res?.error ?? "no plan came back");
        return;
      }
      if (res.cut_cells > 0) {
        setPlan(null, "The plan is longer than a cell holds here (256 KiB): run the EXPLAIN in the editor to see its text.");
        return;
      }
      const cell = res.rows?.[0]?.[0] ?? "";
      setPlan({ statement: stmt, tree: JSON.parse(cell) }, null);
    } catch (e) {
      setPlan(null, errMsg(e));
    } finally {
      explaining = false;
    }
  }
  // Where the statement found at 0 ends, as a character index, trailing
  // ; and blanks after it included.
  function sqlTextEnd(text: string, endByte: number): number {
    const end = charIndex(text, endByte);
    return end + (text.slice(end).match(/^[\s;]*/)?.[0].length ?? 0);
  }

  // Between the key and the statement on its way there is a look at the
  // connection: a second key in that time must not run it twice.
  async function exec(mode: "statement" | "all") {
    if (run.running || run.starting) return;
    const state = live(); // outlives this view, which goes when another tab is in front
    state.starting = true;
    try {
      await start(mode, tab.key);
    } catch (e) {
      state.error = errMsg(e);
    } finally {
      state.starting = false;
    }
  }

  // key: of the tab it was pressed in. Another one can come to the front while
  // this looks, and `tab` is that one then.
  async function start(mode: "statement" | "all", key: string) {
    setPlan(null, null);
    const database = tab.database; // it can be changed while this looks
    let script = sqlText;
    if (mode === "statement") script = await statementHere();
    if (!script.trim()) return;
    // As it is marked now: the tab may be older than the mark.
    if (!info.read_only && await api.sessionSensitive(sessionId)) {
      const writes = (await api.dbIsWrite(info.engine, script)) ?? [];
      if (writes.length > 0) {
        const list = writes.slice(0, 5).map((w) => (w.length > 160 ? w.slice(0, 160) + "..." : w)).join("\n\n");
        const ok = await showConfirm({
          title: "Change data on a sensitive connection?",
          message: `${writes.length} statement${writes.length === 1 ? " changes" : "s change"} data on ${info.name}:\n\n${list}${writes.length > 5 ? `\n\n... and ${writes.length - 5} more` : ""}`,
          okLabel: "Run",
          danger: true,
        });
        if (!ok) return;
      }
    }
    if (!dbTabs.runs[`${sessionId}\0${key}`]?.starting) return; // the tab was closed meanwhile
    await send(script, database, key);
  }

  async function send(script: string, database = tab.database, key = tab.key) {
    const run = dbTabs.run(sessionId, key);
    run.running = true;
    run.error = undefined;
    try {
      const r = await api.dbRun(sessionId, key, database, script, maxRows);
      const results = r.results ?? [];
      run.results = results;
      // In front: the error, else the last result set, else the last result.
      let shown = results.findIndex((x) => !!x.error);
      if (shown < 0) {
        shown = results.length - 1;
        for (let i = results.length - 1; i >= 0; i--) if (results[i].has_rows) { shown = i; break; }
      }
      run.shown = Math.max(0, shown);
      run.inTx = r.in_tx;
      run.ranAt = Date.now();
    } catch (e) {
      run.error = errMsg(e);
    } finally {
      run.running = false;
    }
  }

  function setDatabase(db: string) {
    if (db === tab.database || run.running || run.starting) return;
    if (run.inTx) {
      live().error = "Commit or roll back the open transaction before switching database.";
      return;
    }
    tab.database = db;
    onChange();
  }

  function label(r: DbResult, i: number): string {
    if (r.error) return `${i + 1}: error`;
    if (r.has_rows) return `${i + 1}: ${(r.rows ?? []).length}${r.truncated ? "+" : ""} rows`;
    return `${i + 1}: ${r.command || (r.rows_affected >= 0 ? `${r.rows_affected} affected` : "done")}`;
  }

  function startDrag(e: PointerEvent) {
    const y0 = e.clientY;
    const h0 = editorH;
    const move = (ev: PointerEvent) => (editorH = Math.max(80, Math.min(window.innerHeight - 200, h0 + ev.clientY - y0)));
    const up = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
  }

  const shownResult = $derived(run.results[run.shown]);
</script>

<div class="qtab">
  <div class="bar">
    <select title="Database this tab runs on" value={tab.database} disabled={run.running || run.starting}
      onchange={(e) => { const sel = e.currentTarget as HTMLSelectElement; setDatabase(sel.value); sel.value = tab.database; /* refused: as it was */ }}>
      {#if !databases.includes(tab.database)}<option value={tab.database}>{tab.database || "(default)"}</option>{/if}
      {#each databases as d (d)}<option value={d}>{d}</option>{/each}
    </select>
    {#if run.running || explaining}
      <button class="stop" title="Stop the running statement" onclick={() => api.dbCancel(sessionId, tab.key)}><IconStop size={13} /> Stop</button>
    {:else}
      <button class="go" title="Run the statement under the cursor, or the selection (Ctrl+Enter)" onclick={() => exec("statement")}><IconPlay size={13} /> Run</button>
      <button title="Run the whole script, statement by statement (Ctrl+Shift+Enter)" onclick={() => exec("all")}><IconSql size={13} /> Run all</button>
      {#if explainPrefix}
        <button title="The server's plan for the statement under the cursor, as a tree (estimates; the statement is not run)" disabled={explaining} onclick={explain}>Explain</button>
      {/if}
    {/if}
    <label class="limit" title="Rows a statement brings back at most; the rest is not read">
      Limit
      <select bind:value={maxRows}>
        {#each [100, 500, 1000, 5000, 20000, 100000] as n (n)}<option value={n}>{n}</option>{/each}
      </select>
    </label>
    <span class="spacer"></span>
    {#if run.inTx}
      <span class="tx" title="This tab's session has an open transaction">in transaction</span>
      <button onclick={() => send("COMMIT")}>Commit</button>
      <button onclick={() => send("ROLLBACK")}>Roll back</button>
    {/if}
    {#if info.read_only}<span class="ro" title="Writes are refused on this connection">read-only</span>{/if}
  </div>
  <div class="editor" style:height="{editorH}px">
    <DbEditor bind:this={editor} bind:value={sqlText} engine={info.engine} {tables} {columns} onRun={exec} />
  </div>
  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <div class="drag" onpointerdown={startDrag} title="Drag to resize"></div>
  <div class="results">
    {#if plan || planErr}
      <div class="plan">
        <div class="plan-head">
          <span class="muted-s">Plan{plan ? ` · ${plan.statement.length > 80 ? plan.statement.slice(0, 80) + "..." : plan.statement}` : ""}</span>
          <span class="spacer"></span>
          <button class="ic" title="Back to the results" onclick={() => setPlan(null, null)}><IconX size={13} /></button>
        </div>
        {#if planErr}
          <pre class="err">{planErr}</pre>
        {:else if plan}
          <div class="plan-body"><DbPlanNode node={plan.tree} /></div>
        {/if}
      </div>
    {:else if run.error}
      <pre class="err">{run.error}</pre>
    {:else if run.running && run.results.length === 0}
      <p class="muted">Running...</p>
    {:else if run.results.length === 0}
      <p class="muted">Results show here. Ctrl+Enter runs the statement under the cursor.</p>
    {:else}
      {#if run.results.length > 1}
        <div class="rtabs">
          {#each run.results as r, i (i)}
            <button class:on={i === run.shown} class:bad={!!r.error} title={r.statement} onclick={() => (live().shown = i)}>{label(r, i)}</button>
          {/each}
        </div>
      {/if}
      {#if shownResult}
        {#if shownResult.error}
          <pre class="err">{shownResult.error}</pre>
          <pre class="stmt">{shownResult.statement}</pre>
        {:else if shownResult.has_rows}
          <div class="gridbox"><DbResultGrid result={shownResult} exportName={`${info.name}-${tab.title}`.replace(/[^\w.-]+/g, "_")} sqlEngine={SQL_ENGINES.includes(info.engine) ? (info.engine as SqlEngine) : null} /></div>
        {:else}
          <p class="done">
            {shownResult.command || "Done"}{shownResult.rows_affected >= 0 && !shownResult.command ? ` - ${shownResult.rows_affected} row${shownResult.rows_affected === 1 ? "" : "s"} affected` : ""} · {shownResult.duration_ms} ms
          </p>
          <!-- What the statement printed: DBMS_OUTPUT (Oracle), PRINT (SQL Server). -->
          {#if shownResult.note}<pre class="out">{shownResult.note}</pre>{/if}
        {/if}
      {/if}
    {/if}
  </div>
</div>

<style>
  .plan { display: flex; flex-direction: column; min-height: 0; flex: 1 1 auto; }
  .plan-head { display: flex; align-items: center; gap: 0.4rem; padding: 0.25rem 0.5rem; border-bottom: 1px solid var(--surface0); }
  .plan-body { overflow: auto; padding: 0.4rem 0.6rem; font-size: var(--fs-sm); }
  .muted-s { font-size: var(--fs-sm); color: var(--subtext0); font-family: var(--mono-font, ui-monospace, monospace); }
  .ic { padding: 0.1rem 0.25rem; background: none; border: 0; color: var(--overlay1); cursor: pointer; display: inline-flex; }
  .ic:hover { color: var(--text); }
  .qtab { display: flex; flex-direction: column; height: 100%; min-height: 0; }
  .bar { display: flex; align-items: center; gap: 0.35rem; padding: 0.3rem 0.5rem; border-bottom: 1px solid var(--surface0); flex-wrap: wrap; }
  .bar select { background: var(--mantle); color: var(--text); border: 1px solid var(--surface0); border-radius: var(--r-sm); padding: 0.15rem 0.3rem; font-size: var(--fs-sm); }
  .bar button {
    display: inline-flex; align-items: center; gap: 0.3rem; font-size: var(--fs-sm); padding: 0.2rem 0.6rem;
    background: var(--surface0); color: var(--text); border: 1px solid var(--surface1); border-radius: var(--r-sm); cursor: pointer;
  }
  .bar button:hover { background: var(--surface1); }
  .bar button.go { background: color-mix(in srgb, var(--green) 22%, var(--surface0)); border-color: color-mix(in srgb, var(--green) 50%, var(--surface1)); }
  .bar button.stop { background: color-mix(in srgb, var(--red) 22%, var(--surface0)); border-color: color-mix(in srgb, var(--red) 50%, var(--surface1)); }
  .limit { display: inline-flex; align-items: center; gap: 0.3rem; font-size: var(--fs-sm); color: var(--subtext0); }
  .spacer { flex: 1 1 auto; }
  .tx { font-size: var(--fs-xs); padding: 0.05rem 0.4rem; border-radius: var(--r-sm); background: color-mix(in srgb, var(--yellow) 25%, transparent); color: var(--tint-text, var(--yellow-text)); }
  .ro { font-size: var(--fs-xs); color: var(--peach-text); }
  .editor { flex: 0 0 auto; min-height: 80px; border-bottom: 1px solid var(--surface0); }
  .drag { flex: 0 0 5px; cursor: row-resize; background: var(--surface0); }
  .drag:hover { background: var(--surface1); }
  .results { flex: 1 1 auto; min-height: 0; display: flex; flex-direction: column; }
  .gridbox { flex: 1 1 auto; min-height: 0; }
  .rtabs { display: flex; gap: 0.25rem; padding: 0.25rem 0.5rem; flex-wrap: wrap; border-bottom: 1px solid var(--surface0); }
  .rtabs button { font-size: var(--fs-xs); padding: 0.1rem 0.45rem; background: var(--surface0); color: var(--subtext0); border: 1px solid transparent; border-radius: var(--r-sm); cursor: pointer; }
  .rtabs button.on { color: var(--text); border-color: var(--blue); }
  .rtabs button.bad { color: var(--red-text); }
  .muted, .done { margin: 0.6rem 0.75rem; font-size: var(--fs-sm); color: var(--subtext0); }
  .done { color: var(--text); }
  pre { margin: 0.5rem 0.75rem; white-space: pre-wrap; font-size: var(--fs-sm); }
  pre.err { color: var(--red-text); }
  pre.stmt { color: var(--overlay1); }
  pre.out { color: var(--subtext1); overflow: auto; min-height: 0; }
</style>

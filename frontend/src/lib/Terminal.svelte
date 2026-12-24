<script lang="ts">
  import { onMount, onDestroy } from "svelte";
  import { EventsOn } from "./wailsRuntime";
  import { sessionCwd, parseOsc7 } from "./sessionCwd.svelte";
  import { parseOsc9, parseOsc777, parseTitleMark, type Osc9 } from "./termOsc";
  import { termProgress } from "./termProgress.svelte";
  import { parseOsc52 } from "./osc52";
  import { userIsTypingElsewhere, keyboardIsClaimed, onKeyboardReleased } from "./paneFocus";
  import { Terminal, type IDecoration, type IMarker } from "@xterm/xterm";
  import { blockRange, fmtStamp, isCommandInput, splitAtMarks } from "./cmdStamps";
  import { FitAddon } from "@xterm/addon-fit";
  import { VS16Addon } from "./unicodeVS16";
  import { DecrqmStripper, stripSnapshot } from "./decrqm";
  import { WebglAddon } from "@xterm/addon-webgl";
  import { CanvasAddon } from "@xterm/addon-canvas";
  import { writeClipboard, readClipboard } from "./clipboard";
  import { SearchAddon } from "@xterm/addon-search";
  import { WebLinksAddon } from "@xterm/addon-web-links";
  import "@xterm/xterm/css/xterm.css";
  import { api } from "./api";
  import { sessions } from "./stores.svelte";
  import { terminalPrefs } from "./terminalPrefs.svelte";
  import { DropScheduler, backgroundRenderers } from "./bgScrollback";
  import { resyncAnsi } from "./ansiResync";
  import { mayDropScrollback, mayReplayOnRestore, terminalHasScrollback } from "./bgScrollbackPolicy";
  import { copyPastePrefs } from "./copyPastePrefs.svelte";
  import { toast } from "./toast.svelte";
  import { broadcast } from "./broadcast.svelte";
  import { keyBarMods } from "./keyBarMods.svelte";
  import type { TerminalTheme } from "./themes";

  // Strip the metadata fields (id, name, isLight) before handing to xterm
  // so its ITheme type-checks cleanly.
  function themeToXterm(t: TerminalTheme) {
    const { id, name, isLight, ...colors } = t;
    // xterm paints the glyph under a block cursor in cursorAccent,
    // which defaults to black. Dark themes get away with it (their
    // cursor is light), but on light themes the cursor block is dark
    // too, so the character under a blinking cursor vanished. The
    // theme background is the correct inverse for every scheme.
    return { ...colors, cursorAccent: t.background };
  }
  import PasteGuard from "./PasteGuard.svelte";
  import TermKeyBar from "./TermKeyBar.svelte";
  import { isMobile } from "./platform";
  import {
    cellFromPoint as cellFromPointAt,
    orderCells,
    selectionLength,
    exceedsSlop,
  } from "./touchSelect";

  interface Props {
    sessionId: string;
    active: boolean;
  }
  let { sessionId, active }: Props = $props();

  // Whether this session is a local PTY (vs SSH). Drives which set
  // of write/resize/scrollback IPCs we call. Looked up at call sites
  // so it tracks store updates if the session shape changes.
  function isLocal(sid: string): boolean {
    return sessions.tabs.find((t) => t.sessionId === sid)?.kind === "local";
  }
  function writeIPC(sid: string, b64: string): Promise<unknown> {
    return isLocal(sid)
      ? api.localShellWrite(sid, b64)
      : api.sshWrite(sid, b64);
  }
  // Input that runs a command goes through the *Command variant so the
  // backend records when (see internal/cmdmarks).
  function writeCommandIPC(sid: string, b64: string): Promise<unknown> {
    return isLocal(sid)
      ? api.localShellWriteCommand(sid, b64)
      : api.sshWriteCommand(sid, b64);
  }
  function resizeIPC(sid: string, cols: number, rows: number): Promise<unknown> {
    return isLocal(sid)
      ? api.localShellResize(sid, cols, rows)
      : api.sshResize(sid, cols, rows);
  }
  function scrollbackIPC(sid: string) {
    return isLocal(sid)
      ? api.localShellGetScrollback(sid)
      : api.sshGetScrollback(sid);
  }

  let host: HTMLDivElement;
  // term/fit are $state so the $effects below re-run once xterm is
  // constructed (onMount is async + awaits display layout, so the
  // effects' first pass typically sees them null and would otherwise
  // drop their work on the floor - silent blank terminal, no resize
  // wired up).
  let term: Terminal | null = $state(null);
  let fit: FitAddon | null = $state(null);

  // ---------- command timestamps + copy ----------
  //
  // One xterm marker per command line. Its decoration sits on the last 8
  // cells of the row and shows the time when that setting is on. Copying a
  // block is a separate overlay (see blockUi below).
  // Markers only live as long as xterm's buffer: a reset (scrollback
  // release, reload, redock) drops them, and the snapshot replay puts them
  // back from the backend's marks.
  type Stamp = { marker: IMarker; at: number; deco?: IDecoration; el?: HTMLElement };
  const STAMP_CELLS = 8; // "HH:MM:SS"
  let stamps: Stamp[] = [];

  function paintStamp(st: Stamp) {
    if (st.el) st.el.textContent = terminalPrefs.commandTimestamps ? fmtStamp(st.at) : "";
  }

  function decorate(st: Stamp) {
    if (st.deco || !term) return;
    const deco = term.registerDecoration({ marker: st.marker, anchor: "right", width: STAMP_CELLS, layer: "top" });
    if (!deco) return;
    deco.onRender((el) => {
      st.el = el;
      el.classList.add("cmd-stamp");
      // Set here rather than trusted to xterm: with anchor "right" and no
      // x offset it leaves `right` unset (the element sits at the left
      // edge), and the element has no colour of its own - it inherited one
      // that was invisible on a dark theme. Measured via the app log.
      el.style.right = "0";
      el.style.left = "auto";
      el.style.color = term?.options.theme?.foreground ?? "";
      paintStamp(st);
    });
    st.deco = deco;
  }

  function termState() {
    return {
      altScreen: term!.buffer.active.type === "alternate",
      sendFocusMode: term!.modes.sendFocusMode,
      mouseTrackingMode: term!.modes.mouseTrackingMode,
    };
  }

  function addStamp(at: number) {
    if (!term) return;
    const marker = term.registerMarker(0);
    if (!marker) return;
    const st: Stamp = { marker, at };
    stamps.push(st);
    marker.onDispose(() => {
      st.deco?.dispose();
      stamps = stamps.filter((x) => x !== st);
      if (blockUi?.st === st) blockUi = null;
    });
    decorate(st);
  }

  function clearStamps() {
    for (const st of stamps) {
      st.deco?.dispose();
      st.marker.dispose();
    }
    stamps = [];
    blockUi = null;
    blockIdx = null;
  }

  $effect(() => {
    void terminalPrefs.commandTimestamps;
    for (const st of stamps) paintStamp(st);
  });

  // Live stamps in buffer order, so "previous" and "next" mean what they say.
  function liveStamps(): Stamp[] {
    return stamps.filter((s) => s.marker.line >= 0).sort((a, b) => a.marker.line - b.marker.line);
  }

  function rangeOf(st: Stamp): [number, number] | null {
    if (!term) return null;
    const list = liveStamps();
    const idx = list.indexOf(st);
    if (idx < 0) return null;
    const buf = term.buffer.active;
    return blockRange(list.map((s) => s.marker.line), idx, buf.baseY + buf.cursorY);
  }

  // Copy a command's block. Goes through xterm's own selection so wrapped
  // lines and trailing blanks come out exactly as a drag-select would give.
  async function copyBlock(st: Stamp) {
    const r = rangeOf(st);
    if (!term || !r) return;
    const hadSel = term.hasSelection();
    term.selectLines(r[0], r[1]);
    const text = term.getSelection();
    if (!hadSel) term.clearSelection();
    try {
      await writeClipboard(text);
      const lines = text.split("\n");
      const cmd = lines[0].trim();
      const more = lines.length - 1;
      toast.ok(`Copied: ${cmd.length > 40 ? cmd.slice(0, 40) + "..." : cmd}${more > 0 ? ` + ${more} line${more === 1 ? "" : "s"}` : ""}`);
    } catch (e) {
      console.warn("clipboard write failed", e);
    }
  }

  // Copy overlay. With the mouse resting anywhere inside a command's block
  // (the command line through its last output line), a faint Copy button
  // floats at the block's right edge, centred on the part of the block that
  // is on screen. The block is shaded only while the button itself is
  // hovered, as a preview of what will be copied. A per-row target at the
  // edge was too small to hit; shading on every hover was distracting.
  let wrapEl: HTMLDivElement | undefined = $state();
  let blockUi = $state<{ st: Stamp; top: number; height: number; left: number; width: number } | null>(null);
  let lastMouseY: number | null = null;
  let lastMouseX = 0;
  let copyHover = $state(false);

  // The block under a screen point, with its on-screen geometry, or null.
  // Only the right-hand strip of the terminal counts (COPY_ZONE): the
  // button lives there, and hovering the text itself - reading it,
  // selecting it - should not bring it up.
  // A fixed number of cells, not a fraction: 20% of a full-screen
  // terminal was 50+ columns of text.
  const COPY_ZONE_CELLS = 14;
  function blockAt(clientX: number, clientY: number): { st: Stamp; top: number; height: number; left: number; width: number } | null {
    if (!term || !wrapEl || !terminalPrefs.commandCopy || stamps.length === 0) return null;
    const screen = term.element?.querySelector(".xterm-screen");
    if (!screen) return null;
    const rect = screen.getBoundingClientRect();
    if (clientY < rect.top || clientY >= rect.bottom) return null;
    const zone = (rect.width / term.cols) * COPY_ZONE_CELLS;
    // Past the right edge (the host padding, the scrollbar) still counts.
    if (clientX < rect.right - zone) return null;
    const cellH = rect.height / term.rows;
    const buf = term.buffer.active;
    const line = buf.viewportY + Math.floor((clientY - rect.top) / cellH);
    let st: Stamp | null = null;
    for (const x of liveStamps()) {
      if (x.marker.line <= line) st = x;
      else break;
    }
    const r = st ? rangeOf(st) : null;
    if (!st || !r || line > r[1]) return null;
    const first = Math.max(r[0], buf.viewportY);
    const last = Math.min(r[1], buf.viewportY + term.rows - 1);
    if (first > last) return null;
    const wrap = wrapEl.getBoundingClientRect();
    return {
      st,
      top: rect.top - wrap.top + (first - buf.viewportY) * cellH,
      height: (last - first + 1) * cellH,
      left: rect.left - wrap.left,
      width: rect.width,
    };
  }

  // Hover intent, as for any button that appears on hover: it shows after
  // the mouse rests briefly in a block, and it does NOT vanish the moment
  // the mouse leaves that block - the way to the button can cross other
  // rows. It stays for COPY_HIDE_MS, and entering the button keeps it.
  const COPY_SHOW_MS = 150;
  const COPY_HIDE_MS = 600;
  let showTimer: ReturnType<typeof setTimeout> | null = null;
  let hideTimer: ReturnType<typeof setTimeout> | null = null;
  function clearTimers() {
    if (showTimer) { clearTimeout(showTimer); showTimer = null; }
    if (hideTimer) { clearTimeout(hideTimer); hideTimer = null; }
  }

  function onBlockHover(e: MouseEvent) {
    // Not while a mouse button is down: that is a drag-select in progress.
    if (e.buttons !== 0) { hideBlockUi(); return; }
    lastMouseY = e.clientY;
    lastMouseX = e.clientX;
    if (copyHover) return; // on the button itself
    const cand = blockAt(e.clientX, e.clientY);
    if (blockUi && cand?.st === blockUi.st) {
      // Still in the block that owns the button: keep it, drop any
      // pending hide or switch.
      clearTimers();
      blockUi = cand; // geometry may have changed (output grew)
      return;
    }
    if (showTimer) clearTimeout(showTimer);
    showTimer = setTimeout(() => {
      showTimer = null;
      if (hideTimer) { clearTimeout(hideTimer); hideTimer = null; }
      blockUi = lastMouseY === null ? null : blockAt(lastMouseX, lastMouseY);
    }, COPY_SHOW_MS);
    if (blockUi && !hideTimer) {
      hideTimer = setTimeout(() => { hideTimer = null; if (!copyHover) blockUi = null; }, COPY_HIDE_MS);
    }
  }
  function onCopyEnter() {
    clearTimers();
    copyHover = true;
  }
  function hideBlockUi() {
    clearTimers();
    blockUi = null;
    copyHover = false;
  }
  function onBlockLeave() {
    lastMouseY = null;
    hideBlockUi();
  }
  // Scrolling moves the block under a still mouse: re-measure the one shown.
  function updateBlockUi() {
    if (!blockUi || lastMouseY === null) return;
    const cand = blockAt(lastMouseX, lastMouseY);
    blockUi = cand && cand.st === blockUi.st ? cand : null;
  }

  // Ctrl+Shift+Up / Down walk the commands, selecting one block at a time;
  // the usual copy key then copies it. blockIdx is the selected command.
  let blockIdx: number | null = null;
  function selectBlock(dir: -1 | 1): boolean {
    if (!term) return false;
    const list = liveStamps();
    if (list.length === 0) return false;
    let idx = blockIdx === null || !term.hasSelection()
      ? (dir < 0 ? list.length - 1 : null)
      : blockIdx + dir;
    if (idx === null || idx < 0) idx = 0;
    if (idx >= list.length) {
      blockIdx = null;
      term.clearSelection();
      term.scrollToBottom();
      return true;
    }
    blockIdx = idx;
    const r = rangeOf(list[idx]);
    if (!r) return false;
    term.selectLines(r[0], r[1]);
    const buf = term.buffer.active;
    if (r[0] < buf.viewportY || r[0] >= buf.viewportY + term.rows) term.scrollToLine(Math.max(0, r[0] - 1));
    return true;
  }
  let search: SearchAddon | null = null;
  let webLinks: WebLinksAddon | null = null;

  // Search bar state. Open/close toggled by Ctrl+F (or Cmd+F on mac).
  let searchOpen = $state(false);
  let searchQuery = $state("");
  let searchEl: HTMLInputElement | undefined = $state();
  let webgl: WebglAddon | null = null;
  let canvas: CanvasAddon | null = null;
  let resizeObs: ResizeObserver | null = null;
  let onSearchEvent: ((e: Event) => void) | null = null;

  // ---------- broadcast input gate ----------
  //
  // xterm's onData fires for BOTH user input (keystrokes, paste) AND
  // terminal report responses (DA1, cursor-position / DSR, OSC 10-11
  // colour queries) that the REMOTE app - vim, less, tmux - requests. We
  // must write all of it to THIS session's PTY (the remote asked for the
  // report), but we must NOT broadcast the report responses to other
  // members: they never asked, so the bytes land in their shells as
  // garbage ("^[[>0;276;0c", "rgb:1111/...", ran as commands).
  //
  // userInput is set right before genuine user input reaches the PTY
  // (onKey, key-bar sendKeys, paste) and consumed by the very next
  // onData. Report responses are emitted by the parser during term.write
  // of remote output, with no preceding user action, so userInput is
  // false for them -> written locally, never broadcast.
  let userInput = false;

  // replaying is true while we write the scrollback snapshot into a freshly
  // mounted terminal (initial mount, and crucially detach/redock into a new
  // window). The replayed bytes can contain the remote app's terminal QUERIES
  // (Device Attributes `ESC[c`, OSC 10/11 colour, cursor position); xterm
  // answers them via onData, and without this guard those answers get written
  // straight to the PTY, landing at the remote shell prompt as garbage like
  // `2RR0;276;0c10;rgb:4c4c/...`. The remote already received the real answers
  // when the queries first ran live, so re-sending them on replay is always
  // wrong. Suppress non-user onData while replaying.
  let replaying = false;

  // ---------- paste guard ----------
  //
  // We intercept the browser-level `paste` event on the terminal host
  // BEFORE xterm gets to handle it. If the clipboard text contains a
  // newline (real multi-line, not a trailing CR), we pop a modal asking
  // the user to confirm. A per-session "don't ask again" toggle lets
  // power users opt out for the duration.

  let pendingPasteText = $state<string | null>(null);
  let sessionPasteOptOut = $state(false);

  function isMultilinePaste(text: string): boolean {
    // Strip a single trailing newline (very common when copying terminal
    // lines that include the final \n) - that one alone shouldn't trigger.
    const trimmed = text.replace(/\n$/, "");
    return /\n/.test(trimmed);
  }

  function sendPaste(text: string) {
    // xterm `paste()` handles bracketed-paste mode (if the remote supports
    // it) and CR/LF normalization. Prefer it over raw write so the remote
    // sees a clean pasted block.
    if (term) {
      // A paste is user input -> let the resulting onData broadcast (see
      // the userInput gate). term.paste fires onData synchronously.
      userInput = true;
      term.paste(text);
    } else {
      const bytes = enc.encode(text);
      writeIPC(sessionId, toB64(bytes)).catch(console.warn);
    }
  }

  function onHostPaste(e: ClipboardEvent) {
    const text = e.clipboardData?.getData("text") ?? "";
    if (!text) return;
    if (sessionPasteOptOut || !isMultilinePaste(text)) {
      // Let xterm handle the normal paste flow. We don't preventDefault,
      // so the focused textarea inside xterm receives the paste - which
      // fires onData (one event for the whole block). Mark it
      // user-originated so it still broadcasts.
      userInput = true;
      return;
    }
    // Multi-line paste needing confirmation.
    e.preventDefault();
    e.stopPropagation();
    pendingPasteText = text;
  }

  function confirmPaste(remember: boolean) {
    const text = pendingPasteText;
    pendingPasteText = null;
    if (remember) sessionPasteOptOut = true;
    if (text != null) sendPaste(text);
    // Refocus xterm so the user can keep typing.
    setTimeout(() => term?.focus(), 0);
  }
  function cancelPaste() {
    pendingPasteText = null;
    setTimeout(() => term?.focus(), 0);
  }

  // ---------- IO bridge ----------

  const enc = new TextEncoder();
  function toB64(bytes: Uint8Array): string {
    let s = "";
    for (let i = 0; i < bytes.length; i++) s += String.fromCharCode(bytes[i]);
    return btoa(s);
  }
  function fromB64(b64: string): Uint8Array {
    const bin = atob(b64);
    const out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out;
  }

  // sendKeys writes a raw string to the PTY exactly as if typed (used by the
  // on-screen key bar on touch devices). Mirrors the onData path: write to
  // this session, fan out to broadcast peers, and keep focus on the
  // terminal so the soft keyboard stays up.
  function sendKeys(data: string) {
    if (!data) return;
    const bytes = enc.encode(data);
    writeIPC(sessionId, toB64(bytes)).catch(console.warn);
    if (broadcast.hasInAnyGroup(sessionId) && broadcast.totalMembers() > 1) {
      broadcast.fanOut(data, sessionId).catch(console.warn);
    }
    term?.focus();
  }


  // ---------- copy / paste handlers ----------

  // announce=true fires a "Copied" toast - used for explicit copy
  // (Ctrl+Shift+C / Cmd+C / right-click). The Linux auto-copy-on-select
  // path passes false: it fires on every drag-select, so a toast there
  // would be constant noise.
  async function copySelection(announce = false): Promise<boolean> {
    if (!term) return false;
    const sel = term.getSelection();
    if (!sel) return false;
    try {
      await writeClipboard(sel);
      if (announce) toast.ok("Copied");
      return true;
    } catch (e) {
      console.warn("clipboard write failed", e);
      return false;
    }
  }

  // Fires when the WebView performs a NATIVE copy (macOS Cmd+C, or the
  // browser Edit menu) - as opposed to our programmatic writeClipboard paths,
  // which don't dispatch a DOM "copy" event. Used to confirm the copy with a
  // toast on macOS, where xterm's built-in Cmd+C can bypass our key handler so
  // copySelection's own toast never ran. Guarded to only announce a real
  // selection copy (not an empty one).
  function onNativeCopy() {
    if (term?.hasSelection()) toast.ok("Copied");
  }

  async function pasteFromClipboard() {
    try {
      const text = await readClipboard();
      if (!text) return;
      if (!sessionPasteOptOut && isMultilinePaste(text)) {
        pendingPasteText = text;
      } else {
        sendPaste(text);
      }
    } catch (e) {
      console.warn("clipboard read failed", e);
    }
  }

  // Broadcast the search bar's open/closed state so the pane header's
  // search button (PaneNode) can reflect it as an active toggle, staying in
  // sync however the bar is closed (button, Esc, or the ✕).
  function emitSearchState() {
    window.dispatchEvent(new CustomEvent("terminal:searchstate", {
      detail: { sessionId, open: searchOpen },
    }));
  }
  function openSearch() {
    searchOpen = true;
    emitSearchState();
    setTimeout(() => searchEl?.focus(), 0);
  }
  function closeSearch() {
    searchOpen = false;
    search?.clearDecorations();
    emitSearchState();
    setTimeout(() => term?.focus(), 0);
  }
  let searching = false;
  function markHit(find: () => void) {
    searching = true;
    try { find(); } finally { searching = false; }
  }
  function findNext() {
    if (!search || !searchQuery) return;
    markHit(() => search!.findNext(searchQuery, { decorations: searchDecorations() }));
  }
  function findPrev() {
    if (!search || !searchQuery) return;
    markHit(() => search!.findPrevious(searchQuery, { decorations: searchDecorations() }));
  }
  function searchDecorations() {
    // Reuse the active theme's accent for the match highlight so it
    // reads against any background.
    const t = terminalPrefs.theme;
    return {
      matchBackground: t.yellow,
      matchBorder: t.yellow,
      matchOverviewRuler: t.yellow,
      activeMatchBackground: t.red,
      activeMatchBorder: t.red,
      activeMatchColorOverviewRuler: t.red,
    };
  }

  // attachCustomKeyEventHandler runs BEFORE xterm processes a key.
  // Return false to swallow (xterm won't see it). True passes through.
  // We swallow shortcuts that we handle ourselves so xterm doesn't
  // also send them as input bytes.
  function customKeyHandler(e: KeyboardEvent): boolean {
    if (e.type !== "keydown") return true;

    // Paste guard modal is open: route Enter/Esc/y to its actions
    // here. xterm has its own textarea that swallows keys before any
    // window-level listener sees them; this handler runs first and
    // returning false stops xterm from also writing the key into the
    // PTY (newline, etc).
    if (pendingPasteText !== null) {
      if (e.key === "Enter" || e.key === "y") {
        confirmPaste(false);
        return false;
      }
      if (e.key === "Escape") {
        cancelPaste();
        return false;
      }
      // Swallow everything else while the modal is up - keystrokes
      // should not slip through to the shell behind it.
      return false;
    }

    const mode = copyPastePrefs.mode;

    // Ctrl+Shift+Up / Down (Cmd+Shift on mac): select the previous / next
    // command with its output; Escape drops that selection. See selectBlock.
    const blockMod = mode === "mac" ? (e.metaKey && e.shiftKey && !e.ctrlKey) : (e.ctrlKey && e.shiftKey && !e.metaKey);
    if (blockMod && !e.altKey && (e.key === "ArrowUp" || e.key === "ArrowDown")) {
      if (selectBlock(e.key === "ArrowUp" ? -1 : 1)) {
        e.preventDefault();
        return false;
      }
      return true;
    }
    if (e.key === "Escape" && blockIdx !== null && term?.hasSelection()) {
      blockIdx = null;
      term.clearSelection();
      return false;
    }

    // Ctrl+Shift+F (or Cmd+Shift+F on mac) opens the in-app search
    // bar over the scrollback. Plain Ctrl+F belongs to the remote
    // shell (bash readline forward-char, vim page-forward, less
    // forward) - intercepting it locked users out of vim. F3 still
    // jumps next/prev match while the bar is open via its own
    // keydown handler.
    const findKey = (e.key === "f" || e.key === "F");
    const modFind = mode === "mac"
      ? (e.metaKey && e.shiftKey && !e.ctrlKey)
      : (e.ctrlKey && e.shiftKey);
    if (findKey && modFind) {
      openSearch();
      return false;
    }
    if (e.key === "F3") {
      if (e.shiftKey) findPrev(); else findNext();
      return false;
    }

    // Ctrl+Shift+L (Cmd+Shift+L on mac) - force a clean redraw.
    // Escape hatch for the rare WebGL atlas ghosting a full-screen TUI
    // can leave behind; clears the glyph cache and repaints. Plain
    // Ctrl+L stays the shell's clear-screen.
    const redrawKey = (e.key === "l" || e.key === "L");
    const modRedraw = mode === "mac"
      ? (e.metaKey && e.shiftKey && !e.ctrlKey)
      : (e.ctrlKey && e.shiftKey);
    if (redrawKey && modRedraw) {
      clearWebglAtlas();
      term?.refresh(0, (term?.rows ?? 1) - 1);
      return false;
    }

    // Global app shortcuts that the window-level keydown listener
    // handles. xterm's textarea would otherwise swallow these
    // before they bubble up. We don't run the action here; we
    // just refuse the keypress so the global listener can fire.
    const ctrlOrMeta = e.ctrlKey || e.metaKey;
    if (ctrlOrMeta && !e.altKey) {
      // Ctrl+K - quick palette
      if (!e.shiftKey && e.key.toLowerCase() === "k") return false;
      // Ctrl+Shift+P - snippet palette
      if (e.shiftKey && e.key.toLowerCase() === "p") return false;
      // Ctrl+Tab / Ctrl+Shift+Tab - tab cycle
      if (e.key === "Tab") return false;
      // Ctrl+1..9 - tab jump (unshifted only; shifted forms are
      // shell signals on some terminals)
      if (!e.shiftKey && /^[1-9]$/.test(e.key)) return false;
      // Ctrl+Shift+W - close tab, Ctrl+Shift+T - reopen tab
      if (e.shiftKey && (e.key.toLowerCase() === "w" || e.key.toLowerCase() === "t")) return false;
    }

    // Ctrl+Shift+C - copy (Windows + Linux)
    if ((mode === "windows" || mode === "linux") &&
        e.ctrlKey && e.shiftKey && (e.key === "C" || e.key === "c")) {
      copySelection(true);
      return false;
    }
    // Ctrl+C with a selection - copy and clear it (Windows mode only). This
    // is what Windows Terminal, PuTTY and the VS Code terminal do, and the
    // clear is what makes it safe: the NEXT Ctrl+C has no selection to catch
    // on, so it interrupts. Without clearing, a stale selection would keep
    // swallowing the interrupt.
    //
    // Windows mode only, deliberately. In Linux mode selecting already copies,
    // so Ctrl+C-as-copy would add nothing while taking the interrupt hostage
    // to every leftover selection - and leftover selections are the norm there
    // precisely because selecting is how you copy.
    if (mode === "windows" && e.ctrlKey && !e.shiftKey && !e.altKey &&
        (e.key === "c" || e.key === "C") && term?.hasSelection()) {
      copySelection(true);
      term.clearSelection();
      return false;
    }
    // Ctrl+Shift+V - paste (Windows + Linux). preventDefault: WebKitGTK
    // binds Ctrl+Shift+V to its own paste into the focused textarea, and
    // returning false does not stop it, so the clipboard went in twice.
    if ((mode === "windows" || mode === "linux") &&
        e.ctrlKey && e.shiftKey && (e.key === "V" || e.key === "v")) {
      e.preventDefault();
      pasteFromClipboard();
      return false;
    }
    // Cmd+C / Cmd+V - copy/paste (Mac)
    if (mode === "mac" && e.metaKey && !e.ctrlKey && !e.shiftKey) {
      if (e.key === "c" || e.key === "C") {
        // Let the WebView's native Cmd+C run (it copies the selection
        // reliably in the mac WKWebView); the "copy" DOM event listener on
        // host fires the toast. We do NOT return false or call
        // copySelection here: on macOS xterm's built-in Cmd+C path can run
        // instead of this handler, so a toast fired only from here was
        // getting skipped even though the copy succeeded. Toasting from the
        // native "copy" event covers both routes with no double-fire.
        return true;
      }
      if (e.key === "v" || e.key === "V") {
        pasteFromClipboard();
        return false;
      }
    }
    // Shift+Enter - emit ESC + CR (0x1b 0x0d), the exact bytes Alt+Enter
    // produces natively (confirmed: Alt+Enter's onData is [27, 13], which
    // Claude Code reads as "newline, do not submit"). A plain Enter and a
    // Shift+Enter both reach xterm as an "Enter" keydown, so without this
    // xterm sends the same bare CR for both and the remote app can't tell
    // them apart - Shift+Enter submitted.
    //
    // Returning false alone is NOT enough here: xterm still let the bare CR
    // through onData (seen as [13] after our ESC+CR), so the PTY got
    // "\x1b\r" + "\r" and CC saw the trailing CR as a submit. preventDefault
    // + stopPropagation on the DOM event stops xterm's textarea from ever
    // producing that second CR, leaving only the ESC+CR we send.
    if (e.key === "Enter" && e.shiftKey &&
        !e.ctrlKey && !e.altKey && !e.metaKey) {
      e.preventDefault();
      e.stopPropagation();
      sendKeys("\x1b\r");
      return false;
    }

    // Everything else - let xterm handle it. Plain Ctrl+C falls through here
    // and xterm sends it as SIGINT (0x03). That is every Ctrl+C in Linux and
    // Mac mode, and in Windows mode every one that isn't sitting on a
    // selection (handled above).
    return true;
  }

  // onSelectionChange fires continuously while the mouse is being dragged, so
  // the copy is silent per event and the toast is deferred until the selection
  // has settled - otherwise a single drag across ten lines would fire ten
  // toasts. A short idle window is enough: dragging produces events far faster
  // than this, releasing the mouse produces none.
  let selectToastTimer: ReturnType<typeof setTimeout> | undefined;

  // Set between a Ctrl/Cmd mousedown and the link activation that follows,
  // so the incidental selection xterm starts underneath a link click does
  // not trip select-to-copy. Cleared on the next plain mousedown.
  let modifierClickPending = false;

  function onSelectionChange() {
    // Linux convention: selecting text auto-copies. Closest we get to
    // the X primary selection without a real primary clipboard.
    if (copyPastePrefs.mode !== "linux") return;
    if (searching) return; // the search marks its hit as a selection
    // A Ctrl+click on a link drags a one-character selection into being
    // before the link fires. Copying that would replace the clipboard the
    // user is about to need - including one a TUI just wrote via OSC 52.
    if (modifierClickPending) return;
    if (!term?.hasSelection()) return;
    copySelection();
    clearTimeout(selectToastTimer);
    selectToastTimer = setTimeout(() => {
      if (term?.hasSelection()) toast.ok("Copied");
    }, 250);
  }

  async function onContextMenu(e: MouseEvent) {
    e.preventDefault();
    const mode = copyPastePrefs.mode;
    if (mode === "windows") {
      // Smart toggle: selection -> copy + clear; no selection -> paste.
      if (term?.hasSelection()) {
        await copySelection(true);
        term?.clearSelection();
      } else {
        await pasteFromClipboard();
      }
      return;
    }
    // linux + mac: right-click pastes (no smart toggle).
    await pasteFromClipboard();
  }

  // Runs in the bubble phase, after xterm's Linkifier has activated any
  // link under the cursor.
  function onMouseUpReleaseModifier() {
    if (!modifierClickPending) return;
    // A modifier click that landed on a link clears its own selection; one
    // that missed leaves whatever xterm selected, which the user did not
    // ask for either.
    term?.clearSelection();
    modifierClickPending = false;
  }

  function onMouseDown(e: MouseEvent) {
    // Track Ctrl/Cmd + left so the selection it starts is not treated as a
    // deliberate one. The event still has to reach xterm: its Linkifier
    // records the link under the cursor on mousedown and will not activate
    // on mouseup without that record.
    modifierClickPending = e.button === 0 && (e.ctrlKey || e.metaKey);

    // Middle-click paste, Linux mode only.
    if (e.button !== 1) return;
    if (copyPastePrefs.mode !== "linux") return;
    e.preventDefault();
    pasteFromClipboard();
  }

  // The terminal owns middle-click. WebKitGTK pastes the PRIMARY selection
  // on every middle release into the focused element, and only a
  // preventDefault on mouseup stops it: left alone it pasted a second time
  // after our paste (or instead of it, while the clipboard read hung), and
  // pasted another app's selection rather than what the terminal copied.
  // In Linux mode onMouseDown pastes the clipboard (which selecting in the
  // terminal fills); in the other modes a middle click pastes nothing.
  function onMiddleMouseUp(e: MouseEvent) {
    if (e.button === 1) e.preventDefault();
  }

  // Focus the terminal as soon as its host element is actually visible
  // AND has been laid out (non-zero size). Up to ~600ms of polling -
  // beyond that we give up; the user can click to focus manually.
  //
  // The currently-focused element (typically the Connect button in
  // DetailPane) is blurred first because some webviews refuse to move
  // focus across hidden→visible boundaries while another control owns it.
  // That blur is why this has to check first whether the user is typing:
  // it does not merely fail to take focus, it actively removes it from
  // whatever had it.
  function focusWhenVisible() {
    let tries = 0;
    const tick = () => {
      if (!term) return;
      const ready = host
        && host.offsetParent !== null
        && host.clientWidth > 0
        && host.clientHeight > 0;
      if (ready) {
        // A palette or dialog holding the keyboard is a reason to WAIT,
        // not to stop. The palette that started this connection closes
        // just before the terminal mounts, so a poll landing in that
        // window would otherwise abandon the focus move and nothing
        // would ask again - leaving the session the user just opened
        // without a cursor.
        if (keyboardIsClaimed()) {
          cancelWait?.();
          cancelWait = onKeyboardReleased(() => {
            cancelWait = null;
            // Back through the whole check: the pane may have been
            // closed or hidden while the dialog was up.
            if (active) focusWhenVisible();
          });
          return;
        }
        const activeEl = document.activeElement as HTMLElement | null;
        // Checked at the moment focus would actually move, not when the
        // poll started: the user may have clicked into a text field
        // during those few hundred milliseconds.
        if (userIsTypingElsewhere(activeEl)) return;
        // In a split every pane runs this when its tab comes forward. Only
        // the tab's active pane may take the keyboard: otherwise each pane
        // grabbed it in turn and focus bounced between them (cursors
        // flipping between block and outline, read as a blink), ending on
        // whichever pane polled last instead of the one the user was in.
        const pane = host.closest(".pane");
        if (pane && !pane.classList.contains("active")) return;
        if (activeEl && activeEl !== document.body && !host.contains(activeEl)) {
          activeEl.blur();
        }
        term.focus();
        return;
      }
      if (tries++ < 30) setTimeout(tick, 20);
    };
    tick();
  }

  // Pending "focus once the keyboard is free" registration, so a second
  // attempt replaces the first rather than stacking. Dropped on destroy:
  // a pane closed while a dialog was up must not come back and claim the
  // keyboard once that dialog closes.
  let cancelWait: (() => void) | null = null;
  onDestroy(() => { cancelWait?.(); cancelWait = null; });

  // WebKitGTK composites a canvas that sits at a fractional position by
  // spreading its edge pixels into the neighbouring device pixel, and does
  // not repaint that pixel when the cell it came from changes. A block
  // cursor that moved on left a 1px line ("_") under its old position, with
  // either renderer, and fractional scaling makes the offsets worse. The
  // layout above the terminal (rem paddings, line heights) routinely puts
  // the screen at .5 / .34 px, so nudge it onto whole device pixels.
  // Chromium snaps canvases by itself, which is why a plain xterm page never
  // shows this. Skipped on Chromium (WebView2, Android).
  //
  // The nudge is a relative left/top offset (`.xterm-screen` is already
  // position: relative), never a transform: a transform puts the screen on
  // its own compositing layer, where Chromium drops ClearType and WebKitGTK
  // clips the DOM renderer's glyphs at its tile edges ("root" drawn as
  // "roct", the same columns cut on every row).
  const snapNeeded = !/Chrome\//.test(navigator.userAgent);
  function snapScreen() {
    if (!snapNeeded) return;
    const el = host?.querySelector<HTMLElement>(".xterm-screen");
    if (!el) return;
    el.style.left = "";
    el.style.top = "";
    const r = el.getBoundingClientRect();
    if (!r.width) return;
    const dpr = window.devicePixelRatio || 1;
    const dx = (Math.round(r.left * dpr) - r.left * dpr) / dpr;
    const dy = (Math.round(r.top * dpr) - r.top * dpr) / dpr;
    if (Math.abs(dx) > 0.001) el.style.left = `${dx}px`;
    if (Math.abs(dy) > 0.001) el.style.top = `${dy}px`;
  }

  async function notifyResize() {
    if (!term || !fit) return;
    // Two-pass fit. First call sizes the canvas; xterm then commits
    // the row/col change on the next frame, which is when the WebGL
    // renderer recomputes its cellHeight. A second fit after that
    // commit lets fit() re-measure against the now-correct cell
    // geometry and trim the last row if it would clip.
    fit.fit();
    await new Promise<void>((r) => requestAnimationFrame(() => r()));
    if (!term || !fit) return;
    fit.fit();
    // After fit, sometimes the proposed rows leave the bottom row
    // visually clipped because host height isn't an exact multiple
    // of cellHeight (descender pokes past). Probe the fit addon's
    // own dimensions: if host has less than half a cell of
    // remainder, drop one row. The cost is a single row of unused
    // screen space; the win is no descender clip even at awkward
    // window heights.
    const proposed = fit.proposeDimensions();
    if (proposed && host) {
      const style = getComputedStyle(host);
      const padTop = parseFloat(style.paddingTop) || 0;
      const padBot = parseFloat(style.paddingBottom) || 0;
      const usable = host.clientHeight - padTop - padBot;
      // Prefer the renderer's REAL cell height (CSS px). The old
      // fontSize*lineHeight estimate diverges from the WebGL cell -
      // which rounds to device pixels - so at certain font sizes /
      // DPI the remainder math was wrong and the bottom row stayed
      // clipped, looking like the status bar overlapped the last
      // terminal line. _core is private API; fall back to the
      // estimate if the shape changes in an xterm upgrade.
      const coreCellH = (term as any)._core?._renderService?.dimensions?.css?.cell?.height;
      const estimate = (term.options.lineHeight ?? 1.2) * (term.options.fontSize ?? 13);
      const exact = typeof coreCellH === "number" && coreCellH > 0;
      const lineH = exact ? coreCellH : estimate;
      const remainder = usable - (proposed.rows * lineH);
      // With the exact cell height a tiny remainder is fine (the
      // glyph box ends inside the host); only shed when the canvas
      // would actually poke past. With the estimate keep the old
      // conservative 60%-of-a-row margin.
      const threshold = exact ? 1 : lineH * 0.6;
      if (remainder < threshold) {
        try {
          term.resize(proposed.cols, Math.max(1, proposed.rows - 1));
        } catch { /* xterm guards; ignore */ }
      }
    }
    const { cols, rows } = term;
    // The WebGL glyph atlas caches rasterised cells at the current
    // dimensions. After a resize / font-size change the cell box
    // differs but stale atlas entries can survive, and a full-screen
    // TUI that repaints the whole grid each tick (htop, btop) then
    // ghosts the header over the body until a clean redraw. Clearing
    // the atlas here forces re-rasterisation at the new size. Only on
    // resize, so no per-frame cost.
    clearWebglAtlas();
    try {
      await resizeIPC(sessionId, cols, rows);
    } catch (e) {
      console.warn("resize failed", e);
    }
  }

  // clearWebglAtlas drops the WebGL renderer's cached glyph atlas so
  // the next paint re-rasterises every cell. No-op when WebGL is off
  // or the addon lacks the method (older xterm). Also exposed via the
  // Ctrl+L redraw shortcut for the rare in-place corruption case.
  // Drop the GPU renderer while this pane's tab is in the background, and put
  // it back when the tab comes forward.
  //
  // Every tab stays mounted (TerminalArea hides inactive ones with
  // visibility:hidden so output keeps flowing and no state is lost), which
  // meant every session also kept a live WebGL context and its own font
  // texture atlas. Those live in the browser's GPU process, and at ~27 open
  // sessions it was the single largest consumer in the whole app - far more
  // than the terminal buffers themselves. A backgrounded terminal renders
  // nothing, so the context is pure cost.
  //
  // The xterm buffer is untouched by this: disposing a renderer addon only
  // drops the drawing layer, and xterm falls back to its DOM renderer, which
  // repaints correctly for a pane nobody is looking at. Scrollback, cursor
  // position and incoming writes all continue as normal, so switching back is
  // seamless apart from reloading the atlas.
  let rendererSuspended = false;
  const RENDERER_SUSPEND_DELAY_S = 15;

  // Attach the renderer addon. Extracted so resumeRenderer() reuses exactly
  // the mount-time selection logic instead of duplicating it.
  function loadRenderer() {
    if (!term) return;
    // Never stack two renderer addons: mount loads one, and a resume must not
    // add a second if one is somehow still attached.
    if (webgl || canvas) return;
    if (!terminalPrefs.disableWebgl && !isMobile) {
      try {
        webgl = new WebglAddon();
        webgl.onContextLoss(() => {
          // On context loss, drop WebGL and fall back to Canvas (not DOM).
          webgl?.dispose(); webgl = null;
          try { canvas = new CanvasAddon(); term?.loadAddon(canvas); } catch { /* ignore */ }
        });
        term.loadAddon(webgl);
      } catch (e) {
        console.warn("WebGL renderer unavailable, falling back to canvas", e);
        try { canvas = new CanvasAddon(); term.loadAddon(canvas); } catch { /* ignore */ }
      }
    } else {
      // WebGL off (disabled, or mobile): use Canvas rather than letting xterm
      // fall back to its DOM renderer.
      try {
        canvas = new CanvasAddon();
        term.loadAddon(canvas);
      } catch (e) {
        console.warn("Canvas renderer unavailable, using DOM", e);
      }
    }
  }

  function suspendRenderer() {
    if (rendererSuspended || !term) return;
    rendererSuspended = true;
    try { webgl?.dispose(); } catch { /* best effort */ }
    webgl = null;
    try { canvas?.dispose(); } catch { /* best effort */ }
    canvas = null;
  }

  function resumeRenderer() {
    if (!rendererSuspended || !term) return;
    rendererSuspended = false;
    loadRenderer();
    // Repaint AFTER the new renderer has had a frame to initialise.
    //
    // Calling refresh() synchronously here raced the addon's own setup: the
    // WebGL addon builds its glyph atlas and canvas asynchronously, so a
    // refresh issued in the same tick was serviced by a renderer that was not
    // ready, and the rows written while the tab was backgrounded never made
    // it into the new atlas. The screen then showed a mix of freshly painted
    // and never-painted cells - text landing mid-row, box-drawing broken -
    // even though the terminal BUFFER was perfectly correct. That is the
    // reported corruption: the same content re-rendered later came out
    // whole.
    //
    // Two frames, not one: the first lets the addon attach and size itself,
    // the second is when a repaint can actually reach it.
    requestAnimationFrame(() => {
      requestAnimationFrame(() => {
        if (!term || rendererSuspended) return;
        try {
          clearWebglAtlas();
          term.refresh(0, term.rows - 1);
        } catch { /* best effort */ }
      });
    });
  }

  // Dropping a hidden tab's scrollback is where the memory actually is.
  // Measured on Windows with 20 SSH tabs holding a filled 5000-line buffer
  // each: 530 MB idle -> 1280 MB, with the JS heap going 32 -> 480 MB and
  // the WebView2 renderer 195 -> 868 MB. Nineteen of those twenty terminals
  // were hidden, so ~700 MB was history nobody was looking at. A forced GC
  // does not touch it - it is live data, not garbage.
  //
  // We can afford to throw it away because the backend already keeps its own
  // ring per session (scrollbackCap in internal/ssh/session.go) and a tab
  // restores from it on mount. Setting scrollback to 0 makes xterm discard
  // the buffer through its own documented option rather than by poking at
  // internals; restoring the option re-arms it for the replay.
  //
  // Deliberately NOT a disk cache. Terminal scrollback is the most sensitive
  // content in the app - typed passwords, sudo prompts, tokens echoed by env,
  // config file contents. Writing it to disk in the clear would undo the
  // point of an encrypted vault, and encrypting it would mean a cache that
  // stops working whenever the vault is locked, plus wiping on exit and
  // handling a crash that leaves files behind. The backend ring is already
  // in RAM and already trusted; use it.
  // Declared here rather than next to the wiring $effect below because
  // restoreScrollback() calls unwire(): a `let` read before its declaration
  // is a TDZ error, and relying on the effect always running late enough to
  // hide that would be fragile.
  let wiredSid: string | null = null;
  let wiredUnsubs: (() => void)[] = [];
  // Bumped on every unwire and wire, so async work started for one wiring
  // (the scrollback snapshot fetch) can tell it has been superseded, also
  // when the same session is wired again (restoreScrollback).
  let wireGen = 0;
  // The session OSC progress / title marks are reported under. It follows
  // sessionId through a write barrier, not at once: output of the previous
  // session already queued in xterm is parsed after the switch, and its
  // OSC belongs to that session, not the new one.
  let oscSid: string | null = null;
  // The session of the latest wiring, set at once (oscSid lags behind it by
  // the barriers still queued).
  let oscTarget: string | null = null;
  function unwire() {
    for (const fn of wiredUnsubs) fn();
    wiredUnsubs = [];
    wiredSid = null;
    wireGen++;
  }
  onDestroy(unwire);

  // Whether the buffer is currently released. Owned by dropScheduler so
  // there is exactly one source of truth; a second flag here could drift.
  let scrollbackDropped = $state(false);
  // Bumped by restoreScrollback so the wiring $effect re-runs. It is read
  // purely as a dependency; the value itself is never used.
  let rewireTick = $state(0);

  function dropScrollback() {
    if (scrollbackDropped || !term) return;

    // Never drop while a full-screen TUI owns the terminal.
    //
    // Restoring works by resetting xterm and replaying the backend ring, and
    // that ring is a byte HISTORY, not a screen state. For line-based output
    // replaying the history reproduces the screen; for a TUI it does not.
    // The ring is capped and trims from the front, so the ?1049h that put the
    // terminal into the alternate screen scrolls out of it - the replay then
    // runs the TUI's cursor positioning against the NORMAL buffer and the
    // screen comes apart. That is the reported corruption, and no amount of
    // sequence-level repair fixes it: the state the replay needs is simply
    // not in the buffer any more.
    //
    // Skipping the drop costs nothing here: a TUI in the alternate screen has
    // no scrollback worth reclaiming (that is what the alternate screen IS),
    // so the memory saving this feature exists for is zero in exactly the
    // case that breaks. Once the TUI exits, the next schedule() drops as
    // usual.
    if (!mayDropScrollback(term.buffer?.active?.type)) return;

    // Don't trade the user's history for memory.
    //
    // The decision is whether this terminal holds anything ABOVE its
    // viewport. If it does, dropping risks losing scrollback a replay cannot
    // faithfully rebuild; if it does not - a TUI redrawing in place, which is
    // what the memory feature was measured against - there is nothing to
    // lose and the drop is free.
    //
    // An earlier version compared the terminal's line count against the
    // backend ring's. The app's own logging killed that: the ring counts
    // newlines in the byte stream, and a redrawing TUI grows it (303 -> 711
    // lines) while the terminal stays flat at 69. The two numbers are not
    // the same unit, so no margin makes the comparison sound.
    const used = term.buffer?.active?.length ?? 0;
    if (terminalHasScrollback(used, term.rows)) return;

    scrollbackDropped = true;
    try {
      term.options.scrollback = 0;
    } catch { /* best effort - worst case we keep the memory */ }
  }

  // Re-arm the buffer and replay from the backend ring by re-running the
  // mount path: subscribe, fetch the snapshot, dedupe against its cum
  // watermark. Reimplementing the replay here would mean duplicating the
  // watermark logic that the buffer-doubling-on-click bug came out of.
  //
  // Two things here are load-bearing, both learned the hard way when this
  // shipped a build that printed every line twice and leaked one session's
  // output into another pane:
  //
  //  - unwire() FIRST. Setting wiredSid = null on its own makes the effect
  //    wire a second set of listeners while the old ones are still live, so
  //    every pty_output chunk gets written twice - and a pane that later
  //    swapped session kept the stale subscription writing another host's
  //    output into it.
  //  - reset(), not clear(). xterm's clear() keeps the current viewport and
  //    only drops the scrollback above it, so the replayed snapshot lands
  //    on top of what is already on screen.
  function restoreScrollback() {
    if (!scrollbackDropped || !term) return;
    scrollbackDropped = false;

    // A TUI may have started while the tab was in the background - the drop
    // happened against a plain shell, so it was allowed, but by now the
    // terminal is in the alternate screen. Resetting and replaying here would
    // corrupt it for the same reason dropScrollback refuses to act in that
    // state, so re-arm the buffer WITHOUT the reset+replay. The scrollback
    // that scrolled past while backgrounded is lost, which for a full-screen
    // TUI means nothing: it keeps no scrollback of its own.
    if (!mayReplayOnRestore(term.buffer?.active?.type)) {
      try {
        term.options.scrollback = terminalPrefs.scrollback;
      } catch { /* best effort */ }
      return;
    }

    // The drop decision was made when the tab went away; by now the terminal
    // may hold much more. A busy TUI can add thousands of lines while
    // backgrounded, and reset+replay would hand back only what fits in the
    // ring - silently shortening the history. Re-check against what is
    // actually here now, and skip the replay if it would lose lines.
    // No line-count check here. Setting scrollback = 0 makes xterm evict
    // immediately, so by the time this runs the buffer is back to the
    // viewport height and any measurement is taken AFTER the loss - the
    // app's own logging showed every restore reporting exactly 70 lines.
    // The decision that matters is the one at drop time.

    unwire();
    clearStamps();
    try {
      term.options.scrollback = terminalPrefs.scrollback;
      term.reset();
    } catch { /* best effort */ }
    rewireTick++;
  }

  // `active` means "this pane belongs to the active tab", which is NOT the
  // same as "the user can see this terminal". Hiding a split leaves
  // paneTabs.activeTabId pointing at it, so every pane in that split still
  // reports active=true and would keep its scrollback - measured: hiding a
  // 4x5 grid of filled terminals freed nothing at all. Observe real
  // visibility instead, which also covers a pane scrolled out of view.
  // null = the observer has not reported yet. Starting at false instead made
  // a freshly opened tab print everything twice: the first effect pass ran
  // before the observer had a chance to speak, dropped the scrollback while
  // the mount was still fetching its snapshot, and the observer's first
  // callback then restored - rewiring a second snapshot fetch on top of the
  // one already in flight. Until visibility is actually known, do nothing.
  let onScreen = $state<boolean | null>(null);
  $effect(() => {
    if (!host) return;
    const io = new IntersectionObserver(
      (entries) => { onScreen = entries.some((e) => e.isIntersecting); },
      { threshold: 0 },
    );
    io.observe(host);
    return () => io.disconnect();
  });

  // Releasing the scrollback the instant a tab loses focus makes flipping
  // between two tabs pay a drop + full replay on every switch: wasted work,
  // and the replay blinks. The grace period (Settings, default 15s) means a
  // quick look at another tab costs nothing, while a tab genuinely left in
  // the background still gives its memory back.
  //
  // The timing lives in DropScheduler (bgScrollback.ts) rather than inline
  // here so it can be tested with fake timers - "must not release before the
  // delay elapses" is the guarantee users would feel if it broke, and it is
  // untestable against a live xterm.
  const dropScheduler = new DropScheduler(
    () => dropScrollback(),
    () => terminalPrefs.bgScrollbackDelay,
  );
  onDestroy(() => dropScheduler.cancel());

  // The renderer follows `active` ONLY, exactly as it did before the
  // scrollback work. Tying it to IntersectionObserver visibility made every
  // tab switch blink: the observer is asynchronous, so hiding and re-showing
  // a pane fires two callbacks a frame apart, and the effect tore the
  // renderer addon down and built it back up - including a full
  // term.refresh() - on each click. Cheap to get wrong, very visible.
  //
  // And not the moment the tab goes to the background: a resumed renderer
  // starts from blank canvases, so the first frame after switching back
  // showed an empty terminal - the blink on every tab switch. Flipping
  // between a few tabs is the common case, so the renderer is only dropped
  // after the tab has stayed in the background for a while.
  const rendererScheduler = new DropScheduler(
    () => { backgroundRenderers.remove(suspendNow); suspendRenderer(); },
    () => RENDERER_SUSPEND_DELAY_S,
  );
  // Called by backgroundRenderers when too many background terminals keep
  // a renderer: drop this one now instead of at the end of the grace period.
  function suspendNow() {
    rendererScheduler.cancel();
    suspendRenderer();
  }
  onDestroy(() => {
    rendererScheduler.cancel();
    backgroundRenderers.remove(suspendNow);
  });
  // Progress belongs to the session: drop it when this pane lets go of one
  // (unmount, or the pane swapped to another session).
  $effect(() => {
    const sid = sessionId;
    return () => termProgress.forget(sid);
  });
  $effect(() => {
    const isActive = active;
    if (!term) return;
    if (isActive) {
      rendererScheduler.restore();
      backgroundRenderers.remove(suspendNow);
      if (rendererSuspended) resumeRenderer();
      // WebKitGTK shows a canvas that was under visibility:hidden blank for
      // the first frame after it becomes visible again, unless something
      // draws into it. A single pane gets that from the fit on activation;
      // the panes of a split usually keep their size and showed one empty
      // frame on every switch to the tab. Repaint before that frame.
      else {
        clearWebglAtlas();
        term.refresh(0, term.rows - 1);
      }
    } else {
      rendererScheduler.schedule();
      if (!rendererSuspended) backgroundRenderers.add(suspendNow);
    }
  });

  // Scrollback, by contrast, DOES need real visibility: a hidden split keeps
  // active=true for every pane in it, so `active` alone would never release
  // anything there.
  $effect(() => {
    const seen = onScreen;
    const isActive = active;
    if (!term || seen === null) return;
    if (isActive && seen) {
      // Within the grace period this cancels the pending drop and returns
      // false: nothing was released, so the switch costs nothing.
      if (dropScheduler.restore()) restoreScrollback();
    } else {
      dropScheduler.schedule();
    }
  });

  function clearWebglAtlas() {
    try {
      (webgl as any)?.clearTextureAtlas?.();
      (canvas as any)?.clearTextureAtlas?.();
    } catch { /* best effort */ }
  }

  // Resolve when the host element is actually laid out (visible + has
  // non-zero size). We DO NOT call term.open() until then, because
  // attaching xterm to a display:none / 0×0 host bakes a zero-sized
  // canvas into its renderer that no later fit() or resize event can
  // un-bake - the symptom is "terminal stays blank until you click it".
  function waitForHostLayout(): Promise<void> {
    return new Promise((resolve) => {
      const tick = () => {
        const ready = host
          && host.offsetParent !== null
          && host.clientWidth > 0
          && host.clientHeight > 0;
        if (ready) { resolve(); return; }
        setTimeout(tick, 20);
      };
      tick();
    });
  }

  onMount(async () => {
    // Make sure we've loaded the persisted zoom before constructing the
    // first terminal; otherwise the initial render flickers at 13px.
    await terminalPrefs.load();
    await copyPastePrefs.load();

    // Wait until the pane is actually visible before attaching xterm.
    await waitForHostLayout();

    term = new Terminal({
      fontFamily: terminalPrefs.fontFamily,
      fontSize: terminalPrefs.fontSize,
      lineHeight: 1.2,
      cursorBlink: true,
      theme: themeToXterm(terminalPrefs.theme),
      scrollback: terminalPrefs.scrollback,
      allowProposedApi: true,
    });
    // xterm ships ONLY a Unicode 6 width table (2010). Under it most
    // emoji are width 1, while every modern producer - Claude Code, gh,
    // btop, any Go or Rust TUI - measures them as width 2 and pads its
    // table borders accordingly. The mismatch is one column per emoji:
    // borders drift right and the next character gets overwritten.
    //
    // VS16Addon layers two fixes: the Unicode 11 table, and the emoji
    // presentation rule for characters that are only wide when followed
    // by U+FE0F (the warning sign, gear, heart and a dozen more are
    // narrow in the tables but drawn wide everywhere). Windows Terminal
    // renders the same output correctly with both applied; with only the
    // v11 table, cells containing those characters were still a column
    // short. See unicodeVS16.ts.
    //
    // Must be activated explicitly: loadAddon only registers the
    // provider, it does not switch activeVersion. Needs
    // allowProposedApi (set above) - unicode handling is proposed API in
    // xterm 6.
    term.loadAddon(new VS16Addon());
    try {
      term.unicode.activeVersion = VS16Addon.VERSION;
    } catch (err) {
      // Never let a width table cost us the terminal - v6 renders, just
      // misaligned on emoji.
      console.warn("[term] wide-emoji width table unavailable", err);
    }

    fit = new FitAddon();
    term.loadAddon(fit);
    search = new SearchAddon();
    term.loadAddon(search);
    // WebLinks: click URLs in scrollback to open the system browser via
    // Wails' BrowserOpenURL. The handler runs on the original click,
    // not a synthetic event, so we just route URL -> backend.
    // WebLinksAddon: open URL only when the user holds Ctrl (or Cmd
    // on Mac). Plain click in the terminal is for selection /
    // shell - accidentally launching a browser when clicking near
    // a URL was annoying. Same convention as VS Code's terminal.
    // Shared by both kinds of link: the URLs WebLinksAddon finds by
    // scanning text, and OSC 8 hyperlinks, which the shell marks up
    // explicitly.
    function openLinkExternally(url: string): void {
      term?.clearSelection();
      modifierClickPending = false;
      api.openURL(url).catch((err) => {
        // Opening is the only route out: preventDefault and the link
        // handler deliberately stop the WebView from acting on the click,
        // so a failure here means nothing happened at all.
        console.warn("[term] open link failed", err);
        // Leave the user something to act on: the URL itself.
        writeClipboard(url)
          .then(() => toast.err("Could not open the link - copied it instead"))
          .catch(() => toast.err("Could not open the link"));
      });
    }

    webLinks = new WebLinksAddon((e, url) => {
      if (!(e.ctrlKey || e.metaKey)) return;
      // Stop the WebView from acting on the click itself. Without this it
      // races us: our openURL goes to Go over IPC while the embedder
      // starts its own top-level navigation to the same URL, and for a
      // long URL the navigation won round - the app window was offered to
      // claude.com instead of the link opening in the browser.
      e.preventDefault();
      e.stopPropagation();
      // xterm begins a selection on mousedown and only fires the link on
      // mouseup, so by the time we get here a selection is already under
      // way and survives the trip to the browser - on Linux, where
      // select-to-copy is on, it also overwrites the clipboard we may have
      // just written. Clearing on mousedown is not an option: the
      // Linkifier records the link there and refuses to activate without
      // that record, so the click has to reach it intact.
      openLinkExternally(url);
    });
    term.loadAddon(webLinks);

    // OSC 8 hyperlinks are links the program marks up explicitly, rather
    // than URLs found by scanning text. Claude Code emits them for its
    // login URL, and they are a SEPARATE path through xterm: the
    // WebLinksAddon handler above never sees them.
    //
    // Without a linkHandler, xterm falls back to its own defaultActivate,
    // which pops a browser confirm() - "Do you want to navigate to ...
    // WARNING: This link could potentially be dangerous" - and on OK calls
    // window.open, navigating the app window away from the app. That is
    // the dialog users were seeing, and it has nothing to do with URL
    // length or with how we open URLs; we simply never claimed the
    // callback.
    //
    // Same modifier rule as the scanned links so the two behave alike.
    term.options.linkHandler = {
      activate: (e, url) => {
        if (!(e.ctrlKey || e.metaKey)) return;
        e.preventDefault();
        e.stopPropagation();
        openLinkExternally(url);
      },
      // Left at the default (false): only http/https reach activate, so a
      // file: or custom-scheme link from a remote host cannot be turned
      // into a shell-level open by clicking it.
      allowNonHttpProtocols: false,
    };
    term.open(host);

    term.attachCustomKeyEventHandler(customKeyHandler);
    term.onSelectionChange(onSelectionChange);

    // OSC 7 is how a shell announces its working directory (the same
    // sequence terminal emulators use to open a new tab in the same place).
    // Bash/zsh emit it when PROMPT_COMMAND or precmd is configured to; if
    // the shell never sends it, nothing here fires and the SFTP pane's
    // follow toggle simply has nothing to follow. Returning true marks the
    // sequence handled so it is not echoed.
    term.parser.registerOscHandler(7, (payload) => {
      const dir = parseOsc7(payload);
      if (dir) sessionCwd.report(sessionId, dir);
      return true;
    });

    // OSC 52 is the only channel a program inside the PTY has to the
    // user's clipboard. TUIs use it for "press c to copy" - Claude Code's
    // login prompt among them, which is what surfaced this: it reported
    // "copied" (its send succeeded) while the sequence was dropped on the
    // floor, so there was nothing to paste. xterm.js has no built-in
    // handler, so without this it is silently discarded.
    //
    // Writes only. A "?" payload asks us to send the clipboard CONTENTS
    // back to the process, which would let any command on any connected
    // host read whatever the user copied last - often a password, given
    // this app has a copy-password button. We refuse those, but still
    // return true so the sequence is swallowed rather than echoed as
    // garbage.
    term.parser.registerOscHandler(52, (payload) => {
      const res = parseOsc52(payload);
      if (res?.kind === "write") {
        writeClipboard(res.text).catch((err) => {
          console.warn("[term] OSC 52 clipboard write failed", err);
        });
      }
      return true;
    });

    // OSC 9;4 is progress (ConEmu, Windows Terminal), which the tab bar
    // shows; a bare OSC 9 (iTerm2) and OSC 777;notify (urxvt, Ghostty) ask
    // for a notification. Claude Code sends the first while it works, so a
    // background tab running it shows a spinner and a "done" mark after.
    // The other ConEmu subcommands are swallowed: several of them (message
    // box, GUI macro) are things a remote host must not be able to do here.
    // A restored scrollback (reattach, a tab moved to another window) runs
    // through the parser again: its notifications were posted the first
    // time, and a run that finished in it is not new.
    const onOscNotice = (res: Osc9) => {
      const sid = oscSid ?? sessionId;
      if (res.kind === "progress") termProgress.report(sid, res.state, res.pct, replaying);
      else if (res.kind === "notify" && !replaying) {
        const name = sessions.tabs.find((t) => t.sessionId === sid)?.name ?? "";
        termProgress.notify(sid, name, res.title, res.body);
      }
      return true;
    };
    term.parser.registerOscHandler(9, (payload) => onOscNotice(parseOsc9(payload)));
    term.parser.registerOscHandler(777, (payload) => onOscNotice(parseOsc777(payload)));
    // Claude Code shows its state as a mark at the start of the title (OSC
    // 0 / 2) in terminals it does not send 9;4 to; see parseTitleMark.
    term.onTitleChange((title) => termProgress.reportTitle(oscSid ?? sessionId, parseTitleMark(title), replaying));

    // WebGL is off by default on mobile: the Android WebView's WebGL glyph
    // atlas is flaky (garbled / overlapping text - "hieroglyphs" - after
    // resizes or broadcast paints), and the DOM/canvas renderer is reliable
    // and plenty fast on a phone. Desktop still uses WebGL unless the user
    // disabled it.
    // Renderer selection. xterm 6's DEFAULT (no renderer addon) is the DOM
    // renderer, which on this beta drops repaints under fast bursts of large
    // output (e.g. `ls -l /var/log` several times) - the buffer is correct
    // (cursor/baseY track fine) but the canvas lags, so the screen shows
    // stale/overlapping rows. So we always load an explicit GPU/2D renderer:
    // WebGL by default; the Canvas addon when WebGL is disabled (the Android
    // WebView's WebGL atlas is flaky, and a user who hit that turns it off).
    // Canvas avoids both the DOM repaint bug and the WebGL atlas bug.
    // A pane can mount while its tab is in the background (restoring a saved
    // layout, or a session opened by the MCP bridge into a non-active tab).
    // Skip the renderer entirely in that case - the $effect attaches one when
    // the tab is first brought forward.
    if (active) loadRenderer();
    else rendererSuspended = true;

    fit.fit();

    // onKey fires only for genuine key presses (not pastes, not terminal
    // report responses). Mark the input as user-originated so the very next
    // onData is allowed to broadcast. See the userInput comment above.
    term.onKey(() => { userInput = true; });

    term.onData((raw) => {
      // Consume the user-input marker: true only if this onData was
      // triggered by a real key press / paste / key-bar, false if it's a
      // terminal report response the remote app requested.
      const fromUser = userInput;
      userInput = false;
      // Apply any latched Ctrl/Alt from the on-screen key bar (mobile): a
      // letter typed on the soft keyboard while "Ctrl" is latched becomes
      // its control byte here, since it bypasses the bar's own buttons.
      // No-op on desktop (the latch is only ever set by the mobile bar).
      // While replaying the scrollback snapshot into a fresh terminal, any
      // non-user onData is a report response to a query embedded in the
      // replayed history. It must NOT reach the PTY (the remote already
      // answered it live); otherwise it lands as garbage at the shell prompt.
      if (replaying && !fromUser) return;
      const data = keyBarMods.apply(raw);
      const bytes = enc.encode(data);
      // Always write to this session - xterm's onData is the source of
      // truth for what the user typed here AND for the report responses
      // the remote app asked for (both must reach this PTY).
      const isCommand = fromUser && !!term && isCommandInput(data, termState());
      if (isCommand) {
        // Stamped before the write: the cursor is still on the command line.
        addStamp(Date.now());
        writeCommandIPC(sessionId, toB64(bytes)).catch(console.warn);
      } else {
        writeIPC(sessionId, toB64(bytes)).catch(console.warn);
      }
      // Broadcast fans the keystroke to every other member, SSH or local
      // PTY alike (see BroadcastFanOut in app.go which handles both pools).
      // ONLY user-originated input is fanned out: a terminal report
      // response (DA1 / cursor pos / OSC colour) must not leak into peers'
      // shells as garbage. hasInAnyGroup: works for sessions that live only
      // in a named (non-default) broadcast group.
      if (fromUser && broadcast.hasInAnyGroup(sessionId) && broadcast.totalMembers() > 1) {
        broadcast.fanOut(data, sessionId, isCommand).catch(console.warn);
      }
    });

    // Debounce ResizeObserver storm: dragging a window edge fires
    // it pixel-by-pixel, which spammed sshResize and made the
    // double-fit race with itself. A 50 ms tail window collapses
    // the storm into one fit+IPC per drag-pause without making
    // the resize feel laggy.
    let resizePending: ReturnType<typeof setTimeout> | null = null;
    resizeObs = new ResizeObserver(() => {
      snapScreen();
      if (!active) return;
      if (resizePending) clearTimeout(resizePending);
      resizePending = setTimeout(() => {
        resizePending = null;
        notifyResize();
      }, 50);
    });
    resizeObs.observe(host);

    // Attach the paste interceptor in capture phase so we fire BEFORE
    // xterm's own textarea handles the paste.
    host.addEventListener("paste", onHostPaste, { capture: true });
    // Native copy (macOS Cmd+C / Edit menu) -> confirmation toast. Our
    // programmatic copies (writeClipboard) don't dispatch "copy", so this
    // never double-fires with copySelection's own toast.
    host.addEventListener("copy", onNativeCopy);
    // Ctrl+wheel zoom - capture phase + non-passive so preventDefault
    // works against the webview's page-zoom default.
    host.addEventListener("wheel", onWheel, { capture: true, passive: false });
    // Right-click + middle-click handlers. Capture phase so we beat
    // xterm's internal mouse handling. Middle-click paste is Linux-only;
    // contextmenu fires for right-click and we route by mode.
    host.addEventListener("contextmenu", onContextMenu, { capture: true });
    host.addEventListener("mousedown", onMouseDown, { capture: true });
    host.addEventListener("mouseup", onMiddleMouseUp, { capture: true });
    term.onScroll(() => updateBlockUi());
    // Releases modifierClickPending after the link handler (which runs on
    // mouseup) has had its turn, so a Ctrl+click that hits no link does not
    // leave select-to-copy switched off.
    host.addEventListener("mouseup", onMouseUpReleaseModifier);
    // Pinch-to-zoom (touch). Capture + non-passive on move so we can
    // preventDefault the WebView's own pinch page-zoom.
    host.addEventListener("pointerdown", onPointerDown, { capture: true });
    host.addEventListener("pointermove", onPointerMove, { capture: true, passive: false });
    host.addEventListener("pointerup", onPointerUp, { capture: true });
    host.addEventListener("pointercancel", onPointerUp, { capture: true });

    // Toggle the scrollback search from the pane header's search button. The
    // button lives in PaneNode (a different component), so it signals us via
    // a window CustomEvent keyed by sessionId - lighter than a shared store
    // for a one-shot trigger. Clicking the button again closes the bar.
    onSearchEvent = (e: Event) => {
      const ce = e as CustomEvent<{ sessionId: string }>;
      if (ce.detail?.sessionId !== sessionId) return;
      if (searchOpen) closeSearch(); else openSearch();
    };
    window.addEventListener("terminal:search", onSearchEvent);

    // Focus the terminal on mount. Tricky because connectOne mounts the
    // tab while the Terminal view is still display:none, then flips the
    // view - so a single focus() right here is a no-op (can't focus a
    // hidden element). We poll the host's offsetParent for visibility
    // and fire focus once it shows up.
    if (active) focusWhenVisible();

    // The "connected" event was emitted before this component subscribed,
    // and the initial shell prompt may have been missed. Force a resize
    // so the shell gets SIGWINCH and redraws the prompt. We stagger two
    // SIGWINCHes: a slow MOTD/banner may push the prompt past the first
    // resize, so the second one catches that case.
    if (active) {
      setTimeout(() => notifyResize(), 50);
      setTimeout(() => notifyResize(), 600);
    }
  });

  // Re-subscribe pty_output/state/debug when sessionId changes. This is
  // critical for the Reconnect flow: PaneNode's reconnectLeaf swaps the
  // pane's sessionId after sshConnect succeeds, but onMount fires only
  // once - without re-subscribing here, the Terminal stays bound to
  // the dead session and silently shows nothing.
  //
  // Subscribe-then-snapshot avoids the missing-prompt race: bytes written
  // by the shell BETWEEN our snapshot call and our subscribe call would
  // otherwise vanish - they aren't in the snapshot and arrived before
  // the listener was wired. Instead we subscribe first, buffer chunks,
  // fetch the snapshot, and use its cum watermark to dedupe.
  //
  // Svelte 5's $effect can re-run on unrelated state churn (e.g. parent
  // mutating paneTabs.tabs when the active pane changes). Guard with a
  // ref tracking the wired sessionId so we don't re-fetch the snapshot
  // and replay it - that's what caused the buffer-doubling-on-click
  // bug. Real sessionId changes (reconnect) DO get through because
  // wiredSid is closed over by the cleanup return.
  // Track the wired sessionId + its live unsubs OUTSIDE the $effect.
  // Svelte 5 $effect can fire on unrelated state churn (parent
  // mutating paneTabs.tabs on every click), and its cleanup *always*
  // runs before the next pass. If we held the unsubs inside the
  // effect body, an idle rerun would tear down the listeners. Keep
  // them in module-scope vars, only swap on a real sessionId change.
  $effect(() => {
    const sid = sessionId;
    // Read so restoreScrollback() can force this effect to run its mount
    // path again after a hidden tab dropped its buffer.
    rewireTick;
    if (!term) return;
    if (sid === wiredSid) {
      // Idle rerun - listeners are already wired. Skip without
      // touching cleanup so they stay alive.
      return;
    }
    if (wiredSid !== null) {
      // Real sessionId change (reconnect). Drop the old listeners
      // before wiring the new ones.
      unwire();
    }
    wiredSid = sid;
    const gen = ++wireGen;
    const t = term;
    const prevOsc = oscTarget;
    oscTarget = sid;
    if (prevOsc === null) oscSid = sid;
    else if (prevOsc !== sid) {
      // xterm parses writes in order and runs a write's callback once that
      // piece is parsed, an empty one included: everything queued before
      // this point is the previous wiring's. No generation check: barriers
      // of wirings that follow quickly run in the same order, so each
      // session's queued output stays its own (A, then B, then C).
      // An empty Uint8Array, not "": xterm's flushSync (run on resize)
      // walks the queue with `while (chunk = shift())`, which stops at a
      // falsy "" and then drops the rest of the queue.
      t.write(new Uint8Array(0), () => {
        oscSid = sid;
        termProgress.forget(prevOsc);
      });
    }

    let watermark: number | null = null;
    let snapshotWritten = false;
    const buffered: Array<{ data: Uint8Array; cum: number }> = [];
    // One stripper for the whole live stream: DECRQM queries straddle the
    // pump's 8 KiB chunk boundaries, and a stateless strip leaks the
    // sequence through whenever that happens (see decrqm.ts). writeChunk
    // and queueLive are alternative branches of the SAME stream (pre- and
    // post-watermark), so they must share one instance - two would each
    // hold half of a split sequence.
    const liveStripper = new DecrqmStripper();

    function writeChunk(data: Uint8Array, cum: number) {
      // Strip DECRQM (CSI ? ... $ p) before write. xterm 6.x has an
      // open bug in its requestMode handler that throws a stale `s`
      // reference for some param values; the throw lands in an
      // async callback so try/catch around term.write doesn't catch
      // it. The sequence is purely a *query* from the remote (vim,
      // less, tmux use it to detect feature support) - discarding
      // it just means the remote falls back to defaults. The PTY
      // response would normally be queued anyway, so dropping it
      // is safe.
      const clean = liveStripper.push(data);
      try {
        if (cum === 0 || watermark === null) {
          t.write(clean);
          return;
        }
        if (cum <= watermark) return;
        const start = clean.length - (cum - watermark);
        t.write(start > 0 ? clean.subarray(start) : clean);
      } catch (err) {
        console.warn("[term] write threw, dropping chunk", err);
      }
    }

    function flushIfReady() {
      if (watermark === null) return;
      // Subsequent flushes (live events arriving after snapshot) just
      // write the buffered chunks; the snapshot is only prepended once.
      if (!snapshotWritten) snapshotWritten = true;
      for (const c of buffered) writeChunk(c.data, c.cum);
      buffered.length = 0;
    }

    // Live-output reassembly. Two problems to solve at once:
    //
    // 1. ORDER. Historically Wails v3 could deliver pty_output events to the
    //    webview out of the order the backend emitted them - even though the
    //    backend emits from a single pump under a lock. On a big `ll` burst
    //    that landed content on the wrong rows (prompt rendered mid-listing).
    //    The only total order we have is `cum`, the backend's cumulative byte
    //    count through the end of each chunk, so we reassemble on that.
    //    Wails beta.8 added a per-window eval queue with a single drainer
    //    (webview_window.go: enqueueEventJS), which should make delivery
    //    ordered upstream. This stays anyway: coalescing below is worth it on
    //    its own, and it covers any hole left in that guarantee. See gotcha 49.
    // 2. COALESCING. Writing each chunk with its own term.write raced
    //    xterm's async parser against resize/refresh; one contiguous write
    //    per frame keeps the screen consistent.
    //
    // So: hold incoming chunks keyed by their byte range [start,end) (start
    // = cum - rawLen, end = cum), and per animation frame write the maximal
    // CONTIGUOUS run starting at writeCum. A chunk whose start is past
    // writeCum (a gap: a reordered predecessor hasn't arrived yet) stays
    // pending until the gap fills, then flushes in a later frame. This is
    // robust across frames, not just within one. writeCum starts at the
    // snapshot watermark.
    type Pending = { start: number; end: number; clean: Uint8Array };
    let pending: Pending[] = [];
    let writeCum = -1; // -1 until first live chunk seeds it from watermark
    let rafPending = 0;
    // How many consecutive frames we've been stalled behind the same gap.
    // A reorder is resolved within a frame or two; if a gap persists past
    // GAP_FRAME_BUDGET frames the "missing" chunk is genuinely not coming
    // (shouldn't happen with Wails delivery, but never hang): force-flush
    // the held chunks in order, accepting the gap, so output degrades to the
    // old behaviour instead of freezing the terminal.
    let gapFrames = 0;
    const GAP_FRAME_BUDGET = 4;
    function queueLive(data: Uint8Array, cum: number) {
      const clean = liveStripper.push(data);
      if (cum === 0) {
        // Banner sentinel (pre-session) - no ordering info; write as-is at
        // the front of the stream.
        pending.push({ start: -1, end: -1, clean });
      } else {
        // Offsets are RAW stream positions - that is the only coordinate
        // comparable between chunks, and ordering is what they are for.
        //
        // They are NOT byte counts of `clean`: the stripper holds a
        // partial escape sequence back for the next chunk, so a chunk can
        // emit fewer bytes than it spans (and the next one more). Only
        // ordering may be derived from these; see flushLive, which counts
        // written bytes separately.
        pending.push({ start: cum - data.length, end: cum, clean });
      }
      // Write at once unless a frame is already scheduled (a gap being
      // waited out, or a flush already queued). Deferring every chunk to the
      // next frame cost a keystroke echo up to a full frame on top of xterm's
      // own render frame - the typing lag that made the terminal feel
      // sluggish next to a native one. Bursts are already coalesced by the
      // backend (internal/outbatch), so this is not one write per read.
      if (!rafPending) flushLive();
    }
    function flushLive() {
      rafPending = 0;
      if (pending.length === 0) return;
      if (writeCum < 0) writeCum = watermark ?? 0;
      // cum order; sentinel (start<0) sorts first.
      pending.sort((a, b) => a.start - b.start);

      // Force-flush mode: we've waited long enough for a missing chunk that
      // we now write the held run in order regardless of gaps.
      const force = gapFrames >= GAP_FRAME_BUDGET;
      if (force) {
        // Writing past a gap means a partial ANSI sequence reaches xterm:
        // a half-written escape corrupts the screen (text landing mid-row,
        // box-drawing breaking up) rather than merely losing a character.
        // It is supposed to be unreachable with Wails delivery, so say so
        // loudly instead of degrading in silence - a corrupted TUI with no
        // trace is very hard to diagnose from a screenshot.
        const missing = pending.length > 0 ? pending[0].start - writeCum : 0;
        console.warn(
          `[terminal] force-flushing past a ${missing}-byte gap after ` +
          `${gapFrames} frames (session ${sessionId}). Screen corruption ` +
          `in a full-screen TUI is expected after this.`,
        );
      }

      const ready: Uint8Array[] = [];
      const leftover: Pending[] = [];
      for (const p of pending) {
        if (p.start < 0) {
          // Banner sentinel: always writable, doesn't move writeCum.
          ready.push(p.clean);
          continue;
        }
        if (p.end <= writeCum) {
          // Fully covered by what we've already written (snapshot overlap or
          // a duplicate redelivery) - drop.
          continue;
        }
        if (p.start <= writeCum || force) {
          // Contiguous/overlapping (or forced past a stuck gap).
          //
          // The overlap trim is a RAW byte count applied to a CLEANED
          // buffer, which is only valid when the two coincide. At the
          // snapshot boundary they do: the strip does not touch the
          // overlapped bytes. When the stripper has withheld part of a
          // sequence, p.clean can be shorter than the span, and trimming
          // by the raw count would eat real output - so clamp, and never
          // trim more than the buffer holds.
          const overlap = Math.min(Math.max(writeCum - p.start, 0), p.clean.length);
          ready.push(overlap > 0 ? p.clean.subarray(overlap) : p.clean);
          writeCum = Math.max(writeCum, p.end);
        } else {
          // Gap: a lower-offset chunk hasn't arrived yet. Hold this and
          // everything after it (sorted) for a later frame.
          leftover.push(p);
        }
      }
      pending = leftover;
      // Track how long we've been stalled behind a gap so a never-arriving
      // chunk can't freeze output (see GAP_FRAME_BUDGET). Reset once drained.
      gapFrames = pending.length > 0 ? gapFrames + 1 : 0;
      // If we're still holding chunks behind a gap, keep a frame scheduled so
      // the moment the missing chunk lands (or the budget expires) we drain.
      if (pending.length > 0 && !rafPending) {
        rafPending = requestAnimationFrame(flushLive);
      }
      if (ready.length === 0) return;

      let total = 0;
      for (const c of ready) total += c.length;
      const merged = new Uint8Array(total);
      let off = 0;
      for (const c of ready) { merged.set(c, off); off += c.length; }
      const big = total > 1000;
      try {
        t.write(merged, () => {
          // Force a full repaint of the visible rows after a big write. The
          // GPU/canvas renderer can otherwise sit on a stale backbuffer when
          // a burst scrolls many rows at once. Cheap - only on >1000B
          // flushes, not per-keystroke echo.
          if (big && term) {
            try { term.refresh(0, term.rows - 1); } catch { /* ignore */ }
          }
        });
      } catch (err) {
        console.warn("[term] write threw", err);
      }
    }

    // A command another pane broadcast to this session: stamp it like a
    // command typed here, unless this terminal is in a TUI (its own state
    // decides, not the origin's). Arrives before the command's echo.
    const unC = EventsOn(`command_stamp:${sid}`, (p: { at: number }) => {
      if (term && isCommandInput("\r", termState())) addStamp(p.at);
    });
    const unO = EventsOn(`pty_output:${sid}`, (payload: { b64: string; cum: number }) => {
      const data = fromB64(payload.b64);
      const cum = payload.cum ?? 0;
      if (watermark === null) {
        buffered.push({ data, cum });
      } else {
        queueLive(data, cum);
      }
    });

    (async () => {
      try {
        const snap = await scrollbackIPC(sid);
        // This wiring was superseded while the snapshot was on its way (the
        // pane moved to another session, or the same one was wired again):
        // its listeners are gone, and writing its history would duplicate
        // the screen or put the old session's output (and its OSC progress,
        // which the parser reports under the current session id) into the
        // new one. The catch below checks the same.
        if (gen !== wireGen) return;
        if (snap.b64) {
          // Guard onData while xterm parses the replayed snapshot so query
          // responses in the history don't get echoed to the PTY. The write
          // callback fires once parsing completes; clear the flag there. Also
          // clear it defensively on a short timer in case the callback is
          // missed (empty write, throw).
          replaying = true;
          const clearReplay = () => { replaying = false; };
          setTimeout(clearReplay, 250);
          // resyncAnsi first: the backend ring is capped and trims from the
          // front on a LINE boundary, which is right for shell output but
          // arbitrary inside a full-screen TUI's escape stream. Replaying a
          // snapshot that begins mid-sequence feeds xterm half an escape and
          // corrupts the screen - text landing mid-row, box-drawing coming
          // apart. Reported on a tab left in the background long enough for
          // its scrollback to be dropped and then replayed on return.
          //
          // Written in pieces cut at each command mark, so a stamp can be
          // placed while the cursor is on that command's line: xterm runs a
          // write's callback as soon as that piece is parsed, before the
          // next. resyncAnsi only trims the head, so the result still ends
          // at snap.cum and the marks' offsets hold.
          try {
            const segs = splitAtMarks(resyncAnsi(fromB64(snap.b64)), snap.cum ?? 0, snap.marks);
            segs.forEach((seg, i) => {
              const last = i === segs.length - 1;
              const mark = seg.mark;
              t.write(stripSnapshot(seg.bytes), () => {
                if (mark) addStamp(mark.at);
                if (last) clearReplay();
              });
            });
          }
          catch (err) { console.warn("[term] snapshot write threw", err); replaying = false; }
        }
        watermark = snap.cum ?? 0;
      } catch {
        if (gen !== wireGen) return;
        watermark = 0;
      }
      flushIfReady();
      // Force a repaint after the initial dump - WebGL renderer can
      // otherwise sit on a stale backbuffer until the user clicks.
      requestAnimationFrame(() => {
        fit?.fit();
        t.refresh(0, t.rows - 1);
      });
    })();

    const unD = EventsOn(`session_debug:${sid}`, (line: string) => {
      term?.writeln(`\x1b[33m[debug] ${line}\x1b[0m`);
    });
    const unS = EventsOn(`session_state:${sid}`, (p: any) => {
      if (p.state === "connecting") sessions.setStatus(sid, "connecting");
      else if (p.state === "auth_in_progress") sessions.setStatus(sid, "connecting", p.hint);
      else if (p.state === "connected") {
        sessions.setStatus(sid, "connected");
        setTimeout(() => notifyResize(), 50);
      }
      else if (p.state === "disconnected") {
        sessions.setStatus(sid, "disconnected", p.reason);
        term?.writeln(`\r\n\x1b[33m[session closed: ${p.reason}]\x1b[0m`);
      } else if (p.state === "error") {
        sessions.setStatus(sid, "error", p.message);
        term?.writeln(`\r\n\x1b[31m[error: ${p.message}]\x1b[0m`);
      }
    });

    // After a reconnect we want the new session's prompt drawn: refit so
    // the shell sees the right cols/rows and emits a prompt redraw.
    setTimeout(() => notifyResize(), 50);

    // Cancel any pending coalesce frame on teardown so we don't write into
    // a torn-down terminal after a sessionId swap / unmount.
    const cancelRaf = () => {
      if (rafPending) { cancelAnimationFrame(rafPending); rafPending = 0; }
      pending = [];
      gapFrames = 0;
    };
    wiredUnsubs = [unO, unC, unD, unS, cancelRaf];
    // Do NOT return a cleanup function from this $effect - that would
    // run on every rerun. Cleanup is in unwire() above, called from
    // onDestroy or on a real sessionId swap.
  });

  $effect(() => {
    if (active && term && fit) {
      requestAnimationFrame(() => { fit?.fit(); snapScreen(); focusWhenVisible(); });
    }
  });

  // React to global font-size changes (Ctrl+wheel on any other terminal,
  // or the settings page when that lands). Refit after each change so
  // the cols/rows recalculate against the new cell metrics.
  $effect(() => {
    const size = terminalPrefs.fontSize;
    if (!term || !fit) return;
    if (term.options.fontSize === size) return;
    term.options.fontSize = size;
    requestAnimationFrame(() => {
      fit?.fit();
      // The glyph atlas was rasterised at the old cell size; without
      // dropping it the new size paints over stale glyphs (the garbled /
      // overlapping "hieroglyph" text). Clear it so every cell re-renders.
      clearWebglAtlas();
      if (active) notifyResize();
    });
  });

  // Toggling broadcast adds an inset border + badge to .term-wrap, which
  // has been observed to leave the WebGL atlas in a corrupted state on some
  // GPUs (the "hieroglyph" text). Drop the atlas on any broadcast
  // membership change so the next paint is clean. Cheap - fires only on
  // toggle, not per frame.
  $effect(() => {
    // Touch the reactive broadcast state so this effect tracks it.
    void broadcast.hasInAnyGroup(sessionId);
    void broadcast.totalMembers();
    if (term) requestAnimationFrame(() => clearWebglAtlas());
  });

  // React to theme changes. xterm rerenders on options.theme assignment.
  // The WebGL glyph atlas was rasterised against the old palette; without
  // dropping it a theme switch can paint garbled glyphs (same corruption
  // as the font-size / broadcast cases above).
  $effect(() => {
    const t = terminalPrefs.theme;
    if (!term) return;
    term.options.theme = themeToXterm(t);
    requestAnimationFrame(() => clearWebglAtlas());
  });

  // React to font family changes - applies live to every open terminal.
  $effect(() => {
    const ff = terminalPrefs.fontFamily;
    if (!term || !fit) return;
    if (term.options.fontFamily === ff) return;
    term.options.fontFamily = ff;
    requestAnimationFrame(() => {
      fit?.fit();
      if (active) notifyResize();
    });
  });

  // React to scrollback limit changes. xterm needs the option set; we
  // also clear the buffer to avoid the old (potentially larger) ring
  // sticking around as a dangling allocation.
  $effect(() => {
    const sb = terminalPrefs.scrollback;
    if (!term) return;
    if (term.options.scrollback === sb) return;
    term.options.scrollback = sb;
  });

  // Ctrl+wheel zoom. Capture phase + preventDefault so the browser
  // doesn't try to page-zoom the whole webview behind our backs.
  function onWheel(e: WheelEvent) {
    if (!e.ctrlKey) return;
    e.preventDefault();
    e.stopPropagation();
    const dir = e.deltaY > 0 ? -1 : 1;
    terminalPrefs.bumpFontSize(dir);
  }

  // ---------- pinch-to-zoom (touch font size) ----------
  // Two-finger pinch adjusts the terminal font size, the touch analog of
  // Ctrl+wheel. We track the two active pointers, and each time their
  // distance crosses a per-step threshold we bump the font by one. The
  // step accumulator avoids jitter and keeps one pinch == a few sizes,
  // not dozens.
  const activePointers = new Map<number, { x: number; y: number }>();
  let pinchBaseDist = 0;
  // px of pinch-distance change per 1pt font step.
  const PINCH_STEP_PX = 28;

  function pinchDistance(): number {
    const pts = [...activePointers.values()];
    if (pts.length < 2) return 0;
    const dx = pts[0].x - pts[1].x;
    const dy = pts[0].y - pts[1].y;
    return Math.hypot(dx, dy);
  }

  // ---------- touch text selection ----------
  //
  // There is no way to drag out a selection with a finger: a single
  // touch focuses the terminal and raises the keyboard, and a drag
  // scrolls. Both are the right default, so selection needs an
  // explicit mode rather than a gesture that competes with them.
  //
  // Long-press enters it. While active, a drag moves the selection
  // anchor instead of scrolling, and a small toolbar offers Copy /
  // Select all / Cancel. Any of those, or a tap outside, leaves.
  let selecting = $state(false);
  let selAnchor: { col: number; row: number } | null = null;
  let longPressTimer: ReturnType<typeof setTimeout> | undefined;
  let longPressOrigin: { x: number; y: number } | null = null;

  // Movement beyond this cancels the pending long-press: the user is
  // scrolling, not holding still.
  const LONG_PRESS_SLOP_PX = 12;
  const LONG_PRESS_MS = 450;

  // Pixel -> cell. Uses the renderer's real cell box, the same private
  // path fit() already depends on, falling back to the font estimate
  // if an xterm upgrade changes the shape.
  function cellFromPoint(clientX: number, clientY: number): { col: number; row: number } | null {
    if (!term || !host) return null;
    const screen = host.querySelector<HTMLElement>(".xterm-screen") ?? host;
    const r = screen.getBoundingClientRect();
    const css = (term as any)._core?._renderService?.dimensions?.css?.cell;
    return cellFromPointAt(
      clientX,
      clientY,
      r,
      { width: css?.width ?? 0, height: css?.height ?? 0 },
      term.cols,
      term.rows,
    );
  }

  // xterm's select() takes a length along one row, so a multi-row
  // range is built by selecting from the anchor to the end of its row,
  // every whole row between, and the head's row up to the head. Rows
  // are viewport-relative here, which is what select() expects.
  function selectRange(a: { col: number; row: number }, b: { col: number; row: number }) {
    if (!term) return;
    // Normalise so the anchor is always the earlier point; dragging
    // backwards is as natural as forwards on a touch screen.
    const [start, end] = orderCells(a, b);
    const len = selectionLength(start, end, term.cols);
    if (start.row === end.row) {
      term.select(start.col, start.row, len);
      return;
    }
    // Multi-row: xterm has no direct API, so drive it through the
    // core's selection service, which is what the mouse path uses.
    const sm = (term as any)._core?._selectionService;
    if (sm?.setSelection) {
      sm.setSelection(start.col, start.row, len);
      term.refresh(start.row, end.row);
      return;
    }
    // Fallback if that private shape ever changes: whole lines. Less
    // precise, but still gives the user the text.
    term.selectLines(start.row, end.row);
  }

  function enterSelectMode(x: number, y: number) {
    if (!term) return;
    selecting = true;
    // Drop the keyboard: it covers half the screen and nothing is
    // being typed while selecting.
    const ta = host?.querySelector<HTMLTextAreaElement>("textarea.xterm-helper-textarea");
    ta?.blur();
    const cell = cellFromPoint(x, y);
    if (cell) {
      selAnchor = cell;
      // Select the word under the finger as a starting point - a
      // zero-width selection would look like nothing happened.
      term.select(cell.col, cell.row, 1);
    }
    if (navigator.vibrate) {
      try { navigator.vibrate(15); } catch { /* not fatal */ }
    }
  }

  function exitSelectMode(clear = true) {
    selecting = false;
    selAnchor = null;
    if (clear) term?.clearSelection();
  }

  async function copyTouchSelection() {
    const ok = await copySelection(true);
    if (!ok) toast.err("Nothing selected");
    exitSelectMode();
  }

  function selectAllTouch() {
    term?.selectAll();
  }

  function onPointerDown(e: PointerEvent) {
    if (e.pointerType !== "touch") return;
    activePointers.set(e.pointerId, { x: e.clientX, y: e.clientY });
    if (activePointers.size === 2) {
      pinchBaseDist = pinchDistance();
      // A second finger means pinch, not long-press.
      clearTimeout(longPressTimer);
      longPressOrigin = null;
      return;
    }
    if (activePointers.size !== 1) return;

    if (selecting) {
      // Already selecting: this touch re-anchors the range rather
      // than focusing the terminal.
      const cell = cellFromPoint(e.clientX, e.clientY);
      if (cell) {
        selAnchor = cell;
        term?.select(cell.col, cell.row, 1);
      }
      e.preventDefault();
      return;
    }

    // Arm the long-press that enters selection mode. Focus still
    // happens on release (see onPointerUp) so a plain tap behaves
    // exactly as before.
    longPressOrigin = { x: e.clientX, y: e.clientY };
    clearTimeout(longPressTimer);
    longPressTimer = setTimeout(() => {
      if (longPressOrigin) enterSelectMode(longPressOrigin.x, longPressOrigin.y);
      longPressOrigin = null;
    }, LONG_PRESS_MS);
  }

  function onPointerMove(e: PointerEvent) {
    if (e.pointerType !== "touch") return;
    if (!activePointers.has(e.pointerId)) return;
    activePointers.set(e.pointerId, { x: e.clientX, y: e.clientY });

    // Dragging in selection mode moves the head of the range. Must
    // preventDefault or the WebView scrolls the viewport out from
    // under the selection.
    if (selecting && activePointers.size === 1 && selAnchor) {
      const cell = cellFromPoint(e.clientX, e.clientY);
      if (cell) selectRange(selAnchor, cell);
      e.preventDefault();
      return;
    }

    // Moving before the long-press fires means this is a scroll.
    if (longPressOrigin) {
      if (exceedsSlop(longPressOrigin, { x: e.clientX, y: e.clientY }, LONG_PRESS_SLOP_PX)) {
        clearTimeout(longPressTimer);
        longPressOrigin = null;
      }
    }

    if (activePointers.size !== 2 || pinchBaseDist === 0) return;
    e.preventDefault();
    const dist = pinchDistance();
    const steps = Math.trunc((dist - pinchBaseDist) / PINCH_STEP_PX);
    if (steps !== 0) {
      terminalPrefs.bumpFontSize(steps);
      // Re-base by the consumed steps so a slow pinch keeps stepping.
      pinchBaseDist += steps * PINCH_STEP_PX;
    }
  }

  function onPointerUp(e: PointerEvent) {
    if (e.pointerType !== "touch") return;
    activePointers.delete(e.pointerId);
    if (activePointers.size < 2) pinchBaseDist = 0;

    const wasPendingPress = longPressOrigin !== null;
    clearTimeout(longPressTimer);
    longPressOrigin = null;

    // A tap that never became a long-press: focus the terminal and
    // raise the IME. Deferred to release (it used to run on press) so
    // holding still does not pop the keyboard up just before the
    // selection toolbar replaces it.
    if (wasPendingPress && !selecting) {
      const ta = host?.querySelector<HTMLTextAreaElement>("textarea.xterm-helper-textarea");
      if (ta) ta.focus();
      else term?.focus();
    }
  }

  onDestroy(() => {
    clearTimeout(selectToastTimer);
    clearTimeout(longPressTimer);
    resizeObs?.disconnect();
    host?.removeEventListener("paste", onHostPaste, { capture: true } as any);
    host?.removeEventListener("copy", onNativeCopy);
    host?.removeEventListener("wheel", onWheel, { capture: true } as any);
    host?.removeEventListener("contextmenu", onContextMenu, { capture: true } as any);
    host?.removeEventListener("mousedown", onMouseDown, { capture: true } as any);
    host?.removeEventListener("mouseup", onMiddleMouseUp, { capture: true } as any);
    host?.removeEventListener("mouseup", onMouseUpReleaseModifier);
    host?.removeEventListener("pointerdown", onPointerDown, { capture: true } as any);
    host?.removeEventListener("pointermove", onPointerMove, { capture: true } as any);
    host?.removeEventListener("pointerup", onPointerUp, { capture: true } as any);
    host?.removeEventListener("pointercancel", onPointerUp, { capture: true } as any);
    if (onSearchEvent) window.removeEventListener("terminal:search", onSearchEvent);
    webgl?.dispose();
    canvas?.dispose();
    search?.dispose();
    webLinks?.dispose();
    term?.dispose();
  });
</script>

<!-- svelte-ignore a11y_no_static_element_interactions -->
<div
  class="term-wrap"
  class:active
  class:broadcast={broadcast.hasInAnyGroup(sessionId) && broadcast.totalMembers() > 1}
  bind:this={wrapEl}
  onmousemove={onBlockHover}
  onmouseleave={onBlockLeave}
>
  {#if blockUi}
    {@const ui = blockUi}
    {#if copyHover}
      <div class="block-shade" style:top="{ui.top}px" style:height="{ui.height}px" style:left="{ui.left}px" style:width="{ui.width}px"></div>
    {/if}
    <button
      class="block-copy"
      onmouseenter={onCopyEnter}
      onmouseleave={() => (copyHover = false)}
      style:top="{ui.top + ui.height / 2}px"
      style:left="{ui.left + ui.width}px"
      title={`Copy this command and its output (run ${fmtStamp(ui.st.at)})`}
      onmousedown={(e) => e.preventDefault()}
      onclick={() => copyBlock(ui.st)}
    >⧉ Copy</button>
  {/if}
  {#if broadcast.hasInAnyGroup(sessionId) && broadcast.totalMembers() > 1}
    {@const bcGroups = broadcast.groupsOf(sessionId).map((g) => g === "" ? "default" : g)}
    <span class="bc-label" title={`Broadcasting to: ${bcGroups.join(", ")}`}>
      ⊕ BROADCAST
      {#if bcGroups.length > 0}
        <span class="bc-label-groups">{bcGroups.join(", ")}</span>
      {/if}
    </span>
  {/if}
  {#if searchOpen}
    <div class="search-bar">
      <input
        bind:this={searchEl}
        bind:value={searchQuery}
        placeholder="Find in scrollback…"
        onkeydown={(e) => {
          if (e.key === "Escape") { e.preventDefault(); closeSearch(); }
          else if (e.key === "Enter") {
            e.preventDefault();
            if (e.shiftKey) findPrev(); else findNext();
          }
        }}
      />
      <button onclick={findPrev} title="Previous (Shift+Enter / Shift+F3)">↑</button>
      <button onclick={findNext} title="Next (Enter / F3)">↓</button>
      <button onclick={closeSearch} title="Close (Esc)">✕</button>
    </div>
  {/if}
  <!-- Host background tracks the terminal theme so the padding and
       the sub-row remainder under the last line render as terminal
       colour instead of the app theme's grey strip (obvious on the
       light UI theme above the status bar). -->
  <div class="term-host" class:selecting bind:this={host} style:background={terminalPrefs.theme.background ?? "transparent"}></div>
  {#if isMobile && selecting}
    <div class="sel-bar" role="toolbar" aria-label="Text selection">
      <span class="sel-hint">Drag to select</span>
      <button onclick={selectAllTouch}>Select all</button>
      <button onclick={() => exitSelectMode()}>Cancel</button>
      <button class="primary" onclick={copyTouchSelection}>Copy</button>
    </div>
  {/if}
  {#if isMobile}
    <TermKeyBar send={sendKeys} />
  {/if}
</div>

{#if pendingPasteText !== null}
  <PasteGuard
    text={pendingPasteText}
    onConfirm={confirmPaste}
    onCancel={cancelPaste}
  />
{/if}

<style>
  .term-wrap {
    position: relative;
    width: 100%; height: 100%;
    display: none;
    flex-direction: column;
    min-height: 0;
  }
  .term-wrap.active { display: flex; }
  /* Copy overlay (see updateBlockUi): the hovered command's block. */
  .block-shade {
    position: absolute;
    pointer-events: none;
    background: color-mix(in srgb, var(--blue) 8%, transparent);
    border-left: 2px solid color-mix(in srgb, var(--blue) 60%, transparent);
    z-index: 5;
  }
  .block-copy {
    position: absolute;
    transform: translate(calc(-100% - 6px), -50%);
    z-index: 6;
    padding: 0.15rem 0.5rem;
    font-size: var(--fs-sm);
    border-radius: var(--r-sm);
    border: 1px solid var(--surface1);
    background: var(--mantle);
    color: var(--text);
    cursor: pointer;
    opacity: 0.45;
    transition: opacity 0.12s;
  }
  .block-copy:hover { opacity: 1; border-color: var(--blue); }
  /* Broadcast indicator - orange 2px inset shadow + small banner at
     the top. Loud enough that you can't accidentally type into a
     fan-out session without seeing it; not so loud that it occludes
     the terminal output. */
  .term-wrap.broadcast {
    box-shadow: inset 0 0 0 2px var(--peach);
    position: relative;
  }
  .bc-label {
    position: absolute;
    top: 0;
    right: 0;
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
    background: var(--peach);
    color: var(--on-accent);
    font-size: var(--fs-xs);
    font-weight: 600;
    letter-spacing: 0.08em;
    padding: 0.1rem 0.4rem;
    border-bottom-left-radius: 3px;
    z-index: 10;
    pointer-events: none;
  }
  .bc-label-groups {
    font-weight: 500;
    letter-spacing: 0;
    background: rgba(0, 0, 0, 0.18);
    padding: 0 0.3rem;
    border-radius: var(--r-md);
    max-width: 14ch;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  /* Selection toolbar: sits above the key bar while a touch
     selection is active, and is the only way out of the mode - a
     stray tap must not silently drop a selection the user is still
     building. */
  .sel-bar {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    padding: 0.4rem 0.5rem;
    background: var(--mantle);
    border-top: 1px solid var(--surface0);
    /* Never wrap. Wrapping pushed the buttons onto a second row that
       fell below the visible area in portrait - the bar looked empty
       on exactly the orientation people hold a phone in. The bar
       keeps its height and the row scrolls instead, same as the key
       bar above it. */
    flex: 0 0 auto;
    overflow-x: auto;
    scrollbar-width: none;
  }
  .sel-bar::-webkit-scrollbar { display: none; }
  .sel-hint {
    color: var(--subtext0);
    font-size: var(--fs-sm);
    margin-right: auto;
    white-space: nowrap;
    /* First thing to go when width is tight: the buttons are the
       point of the bar, the hint is a nicety. */
    overflow: hidden;
    text-overflow: ellipsis;
    min-width: 0;
  }
  @media (max-width: 30rem) {
    .sel-hint { display: none; }
  }
  .sel-bar button {
    background: var(--surface0);
    color: var(--text);
    border: 0;
    border-radius: var(--r-sm);
    /* Comfortably past the 44px touch-target floor: this bar sits
       right above the key bar, and a mis-tap here loses the
       selection. */
    padding: 0.55rem 0.9rem;
    font: inherit;
    font-size: var(--fs-sm);
    cursor: pointer;
    flex: 0 0 auto;
    white-space: nowrap;
  }
  .sel-bar button.primary {
    background: var(--primary);
    color: var(--on-accent);
    font-weight: 600;
  }
  /* While a touch selection is being dragged the WebView must not
     also pan the viewport. preventDefault() alone is not enough on
     Android - the compositor can start scrolling before the handler
     runs - so the gesture is disabled in CSS for the duration. */
  .term-host.selecting {
    touch-action: none;
  }
  .term-host {
    flex: 1;
    min-height: 0;
    /* Overflow hidden so the renderer's canvas - which xterm sizes
       in whole-row increments after fit() - can't bleed past the
       host edge when the parent container shrinks to a height
       that isn't an exact multiple of cellHeight. Without this
       the last row painted partial pixels into whatever was
       under the host. */
    overflow: hidden;
    /* Bottom padding was 0.85rem as descender-clip insurance while
       the fit math estimated cell height; now that fit reads the
       renderer's real cell height the canvas never pokes past, so a
       uniform inset is enough. The host background tracks the
       terminal theme, so whatever sliver remains is invisible. */
    padding: 0.5rem;
  }
  /* Force the xterm wrapper inside our host to never extend past
     its container. xterm sets explicit width/height in pixels on
     .xterm based on the host's clientRect at fit() time; if the
     parent then shrinks, those inline dimensions stay set and the
     overflow can clip mid-glyph. max-height: 100% lets the inline
     style act as a hint, not a hard constraint. */
  /* Command timestamp (see addStamp): xterm positions the element over the
     last 8 cells of the command's row. Dimmed and click-through, so it
     never gets in the way of selecting what is under it. */
  :global(.term-host .xterm .cmd-stamp) {
    pointer-events: none;
    text-align: right;
    font-size: 0.8em;
    opacity: 0.45;
    white-space: nowrap;
  }
  :global(.term-host .xterm) {
    max-height: 100%;
    max-width: 100%;
  }
  /* xterm's scroll viewport is overflow-y:scroll, so WebView2 paints
     its default (white, theme-ignorant) scrollbar - which shows up as
     a stray arrow in the corner when the host height isn't an exact
     multiple of the row height. Style it: a thin, theme-coloured,
     unobtrusive thumb with no arrow buttons. */
  :global(.term-host .xterm-viewport) {
    scrollbar-width: thin;
    scrollbar-color: var(--surface2) transparent;
  }
  :global(.term-host .xterm-viewport::-webkit-scrollbar) {
    width: 8px;
    height: 8px;
  }
  :global(.term-host .xterm-viewport::-webkit-scrollbar-thumb) {
    background: var(--surface2);
    border-radius: var(--r-sm);
  }
  :global(.term-host .xterm-viewport::-webkit-scrollbar-track) {
    background: transparent;
  }
  :global(.term-host .xterm-viewport::-webkit-scrollbar-button) {
    display: none;
    width: 0;
    height: 0;
  }
  .search-bar {
    display: flex;
    align-items: center;
    gap: 0.25rem;
    padding: 0.25rem 0.4rem;
    background: var(--crust);
    border-bottom: 1px solid var(--surface0);
    flex-shrink: 0;
  }
  .search-bar input {
    flex: 1;
    background: var(--mantle);
    color: var(--text);
    border: 1px solid var(--surface0);
    border-radius: var(--r-sm);
    padding: 0.2rem 0.4rem;
    font: inherit;
    font-size: var(--fs-sm);
  }
  .search-bar input:focus { outline: 1px solid var(--blue); border-color: var(--blue); }
  .search-bar button {
    background: var(--surface0); color: var(--text); border: 0;
    border-radius: var(--r-sm); padding: 0.15rem 0.45rem;
    cursor: pointer; font: inherit; font-size: var(--fs-sm);
  }
  .search-bar button:hover { background: var(--surface1); }
  :global(.xterm) { height: 100%; width: 100%; }
  :global(.xterm-viewport) { background-color: transparent !important; }
</style>

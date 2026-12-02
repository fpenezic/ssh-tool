// Parsers for the OSC sequences programs use to report progress and ask for
// a notification. Pure functions so they can be tested without a terminal.
//
// OSC 9 is overloaded. ConEmu defined it as a family of numbered
// subcommands (`9;4;state;pct` is progress, which Windows Terminal also
// shows on the tab and the taskbar icon; `9;9;path` is the working
// directory), while iTerm2 uses a bare `9;text` as "post a notification".
// The two are told apart the way Windows Terminal does it: a payload that
// starts with a number and a separator is a ConEmu subcommand, anything else
// is notification text.
//
// OSC 777 is the urxvt / Ghostty form: `777;notify;title;body`.

export type ProgressState = "none" | "normal" | "error" | "busy" | "paused";

export type Osc9 =
  // pct is null when the sequence leaves it out: a pause or an error
  // without a value keeps the last one (ConEmu allows omitting it there).
  | { kind: "progress"; state: ProgressState; pct: number | null }
  | { kind: "notify"; title: string; body: string }
  | { kind: "ignore" };

// ConEmu 9;4 state numbers: 0 remove, 1 value, 2 error, 3 indeterminate,
// 4 paused.
const STATES: ProgressState[] = ["none", "normal", "error", "busy", "paused"];

// What a notification may carry. The text comes from whatever runs on the
// remote host, so control characters go (a toast is no place for escape
// sequences) and the length is capped.
const MAX_TEXT = 200;

export function cleanText(s: string): string {
  // eslint-disable-next-line no-control-regex
  const t = s.replace(/[\x00-\x1f\x7f-\x9f]+/g, " ").trim();
  return t.length > MAX_TEXT ? t.slice(0, MAX_TEXT - 3) + "..." : t;
}

function clampPct(raw: string | undefined): number | null {
  if (raw === undefined || raw === "") return null;
  const n = Number.parseInt(raw, 10);
  if (!Number.isFinite(n)) return 0;
  return Math.min(100, Math.max(0, n));
}

export function parseOsc9(payload: string): Osc9 {
  // The separator is required: a bare number ("42") is notification text.
  const m = /^(\d+);(.*)$/s.exec(payload);
  if (m) {
    if (m[1] !== "4") return { kind: "ignore" };
    const parts = m[2].split(";");
    const st = Number.parseInt(parts[0] ?? "", 10);
    const state = STATES[st];
    if (state === undefined) return { kind: "ignore" };
    return { kind: "progress", state, pct: clampPct(parts[1]) };
  }
  const body = cleanText(payload);
  return body ? { kind: "notify", title: "", body } : { kind: "ignore" };
}

export function parseOsc777(payload: string): Osc9 {
  const [cmd, title = "", ...rest] = payload.split(";");
  if (cmd !== "notify") return { kind: "ignore" };
  const t = cleanText(title);
  const b = cleanText(rest.join(";"));
  if (!t && !b) return { kind: "ignore" };
  return { kind: "notify", title: t, body: b };
}

// Claude Code marks the terminal title instead of sending 9;4 in most
// terminals (it sends 9;4 only to ConEmu, Ghostty and iTerm2, and never
// under Windows Terminal): "\u25D0" / "\u25D1" in turn while it works,
// "\u2733" while it rests or waits for input. Windows Terminal's taskbar
// button shows that title, which is the "icon" that changes there. Only
// these glyphs count: the ASCII fallbacks (">" and "*") start too many
// ordinary titles. A title without a mark is null: the program changed it
// or exited.
export type TitleMark = "busy" | "idle" | null;

export function parseTitleMark(title: string): TitleMark {
  const m = /^([\u25D0\u25D1\u2733])\uFE0F?(?:\s|$)/u.exec(title);
  if (!m) return null;
  return m[1] === "\u2733" ? "idle" : "busy";
}

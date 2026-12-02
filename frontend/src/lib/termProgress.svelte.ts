// Progress reported by programs inside a terminal (OSC 9;4), keyed by
// session id, plus a "finished while you were elsewhere" marker.
//
// Claude Code, winget, some build tools and anything else written for
// Windows Terminal or ConEmu send `ESC ] 9 ; 4 ; state ; pct BEL` while they
// work and `9;4;0` when they are done. The tab bar shows it, so a long job in
// a background tab is visible without switching to it.

import { api } from "./api";
import type { ProgressState, TitleMark } from "./termOsc";

export interface Progress {
  state: ProgressState;
  pct: number;
}

// One notification per session per this many ms. The text comes from the
// remote side; a loop printing OSC 9 must not turn into a wall of toasts.
const NOTIFY_GAP_MS = 5000;

class TermProgress {
  private progress = $state<Record<string, Progress>>({});
  // Sessions whose title carries Claude Code's "working" mark. Kept apart
  // from 9;4 progress, which wins when a program sends both.
  private titleBusy = $state<Record<string, boolean>>({});
  // sessionId -> how the last run ended ("done" or "error"), set when the
  // progress clears and kept until the user looks at the tab.
  private finished = $state<Record<string, "done" | "error">>({});
  private lastNotify: Record<string, number> = {};

  /** report records a 9;4 update. A null pct (left out of the sequence)
   *  keeps the last value, so `4;4` pauses where the bar was. replay is
   *  set while a restored scrollback is written back into a new terminal:
   *  the state it ends on is current, but a run that ended inside the old
   *  output is not news, so it leaves no "finished" mark. */
  report(sessionId: string, state: ProgressState, rawPct: number | null, replay = false) {
    if (!sessionId) return;
    const prev = this.progress[sessionId];
    const pct = rawPct ?? prev?.pct ?? 0;
    if (state === "none") {
      if (!prev) return;
      delete this.progress[sessionId];
      if (!replay) this.finished[sessionId] = prev.state === "error" ? "error" : "done";
      return;
    }
    if (prev && prev.state === state && prev.pct === pct) return;
    this.progress[sessionId] = { state, pct };
    delete this.finished[sessionId];
  }

  get(sessionId: string): Progress | undefined {
    return this.progress[sessionId] ?? (this.titleBusy[sessionId] ? { state: "busy", pct: 0 } : undefined);
  }

  /** reportTitle records the mark in a title the program set. Busy shows
   *  the spinner; going from busy to the resting mark is a finished run.
   *  A title without a mark (the program exited or renamed the tab) just
   *  drops the spinner: nothing says the work finished. */
  reportTitle(sessionId: string, mark: TitleMark, replay = false) {
    if (!sessionId) return;
    const was = !!this.titleBusy[sessionId];
    if (mark === "busy") {
      if (!was) {
        this.titleBusy[sessionId] = true;
        delete this.finished[sessionId];
      }
      return;
    }
    if (!was) return;
    delete this.titleBusy[sessionId];
    // A run that 9;4 already reported as finished (an error included)
    // keeps that outcome.
    if (mark === "idle" && !replay && !this.progress[sessionId] && !this.finished[sessionId]) {
      this.finished[sessionId] = "done";
    }
  }

  finishedOf(sessionId: string): "done" | "error" | undefined {
    return this.finished[sessionId];
  }

  /** ack clears the finished marker of sessions the user is looking at. */
  ack(sessionIds: string[]) {
    for (const sid of sessionIds) {
      if (this.finished[sid]) delete this.finished[sid];
    }
  }

  /** notify posts an OS notification for an OSC 9 / 777 request. The
   *  backend drops it while the window has focus or when notifications are
   *  off in Settings, which is the behaviour wanted here too: the user is
   *  already looking at the app. */
  notify(sessionId: string, fallbackTitle: string, title: string, body: string) {
    const now = Date.now();
    if (now - (this.lastNotify[sessionId] ?? 0) < NOTIFY_GAP_MS) return;
    this.lastNotify[sessionId] = now;
    const t = title || fallbackTitle || "Terminal";
    api.sendPromptNotification("terminal", t, body || t).catch(() => {});
  }

  forget(sessionId: string) {
    delete this.progress[sessionId];
    delete this.titleBusy[sessionId];
    delete this.finished[sessionId];
    delete this.lastNotify[sessionId];
  }
}

export const termProgress = new TermProgress();

/** tabProgress folds the panes of one tab into what the tab shows: an error
 *  outranks a pause, a pause outranks work in progress, and with several
 *  panes reporting a percentage the lowest one wins (the tab is done when
 *  the slowest pane is). */
export function foldProgress(list: (Progress | undefined)[]): Progress | undefined {
  let out: Progress | undefined;
  const rank: Record<ProgressState, number> = { none: 0, normal: 1, busy: 2, paused: 3, error: 4 };
  for (const p of list) {
    if (!p) continue;
    if (!out || rank[p.state] > rank[out.state]) out = { ...p };
    else if (p.state === out.state && p.state === "normal") out.pct = Math.min(out.pct, p.pct);
  }
  return out;
}

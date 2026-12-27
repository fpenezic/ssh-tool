// What a file browser pane keeps when its component is built anew: a split, a
// tab dropped on another one and a grid merge all move the pane to another
// place in the tree. By pane and session, so a reconnect starts fresh.
import type { RateSample } from "./transferRate";
import { sessions } from "./stores.svelte";

export type ActiveTransfer = {
  id: string;
  direction: "up" | "down" | "copy";
  name: string;
  bytes: number;
  total: number;
  err?: string;
  cancelled?: boolean;
  filesDone?: number;
  filesTotal?: number;
  currentPath?: string;
  samples: RateSample[];
  startedAt: number;
  // Bytes already there when the first progress arrived: non-zero for a
  // transfer resumed from a .part. Speed and the final average count
  // from here, or the resumed bytes would read as an instant burst.
  startBytes?: number;
  finishedAt?: number;
};

export class SftpPaneState {
  transfers = $state<ActiveTransfer[]>([]);
  cwd = $state("");
  // The docked file, and how much of the pane it takes.
  viewing = $state<{ path: string; name: string; at: number } | null>(null);
  viewFrac = $state(0.5);
  // Its unsaved text, kept by the view (SftpFileView), for the opening `at`.
  draft: { at: number; state: unknown } | null = null;
  // The listing on screen now, for a transfer that an earlier one started.
  refresh: (() => void) | null = null;
}

const states = new Map<string, { sessionId: string; state: SftpPaneState }>();

export function sftpPaneState(paneId: string, sessionId: string): SftpPaneState {
  for (const [k, v] of states) if (!sessions.tabs.some((s) => s.sessionId === v.sessionId)) states.delete(k);
  const key = paneId + "\0" + sessionId;
  let v = states.get(key);
  if (!v) states.set(key, (v = { sessionId, state: new SftpPaneState() }));
  return v.state;
}

/** Files with unsaved text in the browsers of these panes. */
export function sftpDrafts(paneIds: string[]): string[] {
  return [...states].filter(([k, v]) => paneIds.includes(k.split("\0")[0]) && v.state.draft && v.state.viewing?.at === v.state.draft.at).map(([, v]) => v.state.viewing!.name);
}

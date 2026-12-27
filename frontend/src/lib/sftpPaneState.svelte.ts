// What a file browser pane keeps when its component is built anew: a split, a
// tab dropped on another one and a grid merge all move the pane to another
// place in the tree.
import type { RateSample } from "./transferRate";
import { paneTabs, sessions, type PaneNode } from "./stores.svelte";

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

const leafIds = (n: PaneNode): string[] => (n.kind === "pane" ? [n.id] : [...leafIds(n.a), ...leafIds(n.b)]);

export class SftpPaneState {
  transfers = $state<ActiveTransfer[]>([]);
  // Wall clock for the speed of the transfers.
  now = $state(Date.now());
  cwd = $state("");
  // The docked file, and how much of the pane it takes.
  viewing = $state<{ path: string; name: string; at: number } | null>(null);
  viewFrac = $state(0.5);
  // Its unsaved text, kept by the view (SftpFileView), for the opening `at`.
  draft: { at: number; state: unknown } | null = null;
  // The listing on screen now, for a transfer that an earlier one started.
  refresh: (() => void) | null = null;
  sweepTimer: ReturnType<typeof setTimeout> | null = null;
}

const states = new Map<string, { sessionId: string; server: string; state: SftpPaneState }>();

/** Forgets panes that are in no tab any more. */
export function dropClosedPanes() {
  const live = new Set(paneTabs.tabs.flatMap((t) => leafIds(t.root)));
  for (const k of states.keys()) if (!live.has(k)) states.delete(k);
}

/** By pane, as a reconnect gives the pane a new session in place. A pane that
 *  got another server since starts fresh. */
export function sftpPaneState(paneId: string, sessionId: string): SftpPaneState {
  const s = sessions.tabs.find((x) => x.sessionId === sessionId);
  const server = s ? s.connectionId || `${s.name}\0${s.hostname}` : sessionId;
  let v = states.get(paneId);
  if (!v || (v.sessionId !== sessionId && v.server !== server)) states.set(paneId, (v = { sessionId, server, state: new SftpPaneState() }));
  // A quick connect saved as a connection has another name for the same session.
  Object.assign(v, { sessionId, server });
  return v.state;
}

/** Files with unsaved text in the browsers of these panes. */
export function sftpDrafts(paneIds: string[]): string[] {
  return paneIds.flatMap((id) => {
    const s = states.get(id)?.state;
    return s?.draft && s.viewing?.at === s.draft.at ? [s.viewing.name] : [];
  });
}

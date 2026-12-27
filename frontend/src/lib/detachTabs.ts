// Moving tabs of this window into one new window, the way a tab is torn
// off: the pane trees go along (splits, titles, group), the sessions stay
// connected and change window. Shared by the tab context menu and drag-out
// (a multi-selection goes as one window), a workspace opened in a new
// window and the last-session restore of detached windows.

import { api } from "./api";
import { sftpDrafts } from "./sftpPaneState.svelte";
import { showConfirm } from "./confirmModal.svelte.ts";
import { paneTabs, encodePaneLayout, encodePaneLayouts, type PaneNode, type PaneTab } from "./stores.svelte";

export function paneSessionIds(node: PaneNode, out: string[] = []): string[] {
  if (node.kind === "pane") out.push(node.sessionId);
  else {
    paneSessionIds(node.a, out);
    paneSessionIds(node.b, out);
  }
  return out;
}

const paneIds = (n: PaneNode): string[] => (n.kind === "pane" ? [n.id] : [...paneIds(n.a), ...paneIds(n.b)]);

/** Files with unsaved text in these tabs: they do not go to another window. */
export const draftsIn = (tabs: PaneTab[]): string[] => sftpDrafts(tabs.flatMap((t) => paneIds(t.root)));

export async function askDropDrafts(tabs: PaneTab[]): Promise<boolean> {
  const drafts = draftsIn(tabs);
  return !drafts.length || showConfirm({
    title: "Unsaved changes",
    message: `${drafts.join(", ")} ${drafts.length === 1 ? "has" : "have"} unsaved changes. Moving the tab to another window drops them.`,
    okLabel: "Move and drop",
    danger: true,
  });
}

// False when they stay, as the user keeps their unsaved text.
// screenX / screenY place the window where a drag ended; 0, 0 centres it.
export async function detachTabsToWindow(tabs: PaneTab[], screenX = 0, screenY = 0): Promise<boolean> {
  if (tabs.length === 0) return true;
  if (!(await askDropDrafts(tabs))) return false;
  const sids = [...new Set(tabs.flatMap((t) => paneSessionIds(t.root)))].join(",");
  // A single tab keeps the single-tab blob older windows understand.
  const layout = tabs.length === 1 ? encodePaneLayout(tabs[0]) : encodePaneLayouts(tabs);
  // The tabs leave this window only once the new one is open: a failed
  // open must not lose them while their sessions run on.
  if (screenX !== 0 || screenY !== 0) await api.windowDetachTabAt(tabs[0].tabId, screenX, screenY, sids, layout);
  else await api.windowDetachTab(tabs[0].tabId, sids, layout);
  for (const t of tabs) paneTabs.removeTab(t.tabId);
  return true;
}

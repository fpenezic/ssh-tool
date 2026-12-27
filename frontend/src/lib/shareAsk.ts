// Tabs moved into a tab that is shared with browser guests: what they bring
// is on the guests' screens a moment later, so ask first and name it.
import { paneTabs, sessions, shareShared } from "./stores.svelte";
import { realSessionIds } from "./shareProject";
import { showConfirm } from "./confirmModal.svelte.ts";

/** A server that is about to open in a pane of this tab. */
export async function askShareOpen(targetTabId: string, name: string): Promise<boolean> {
  if (!shareShared.shareIndexFor(targetTabId).length) return true;
  return showConfirm({
    title: "Open this in the shared tab?",
    message: `This tab is shared. Its guests will also see: ${name}.`,
    okLabel: "Open and share",
  });
}

// True when nothing new is shared, or it was agreed to and is still the same,
// with the tab it was agreed for still there.
export async function askShareMove(targetTabId: string, movedTabIds: string[]): Promise<boolean> {
  // Only what guests get to see: files, databases and the like stay hidden.
  const ids = () => realSessionIds(paneTabs.tabs.filter((t) => t.tabId !== targetTabId && movedTabIds.includes(t.tabId)));
  const before = ids();
  if (!before.length || !shareShared.shareIndexFor(targetTabId).length) return true;
  const names = before.map((id) => {
    const s = sessions.tabs.find((x) => x.sessionId === id);
    return s?.name || s?.hostname || "a session";
  });
  return (await showConfirm({
    title: "Add this to the shared tab?",
    message: `This tab is shared. Its guests will also see: ${names.join(", ")}.`,
    okLabel: "Add and share",
  })) && paneTabs.tabs.some((t) => t.tabId === targetTabId) && ids().join() === before.join();
}

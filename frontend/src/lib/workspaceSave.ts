import { workspaces } from "./workspaces.svelte";
import { paneTabs } from "./stores.svelte";
import { askNameAndPick, showPrompt } from "./promptModal.svelte.ts";
import { showConfirm } from "./confirmModal.svelte.ts";

/** "Save current as": asks for a name and which of the open tabs, and saves
 *  those. False when it was cancelled. */
export async function saveTabsAsWorkspace(): Promise<boolean> {
  const tabs = paneTabs.tabs.map((t) => ({ value: t.tabId, label: t.title }));
  const got = tabs.length > 1
    ? await askNameAndPick("Workspace name?", "Tabs in it", tabs)
    : await showPrompt("Workspace name?").then((name) => (name ? { name, chosen: tabs.map((t) => t.value) } : null));
  const name = got?.name.trim();
  if (!got || !name) return false;
  // Closed while the question stood.
  const ids = got.chosen.filter((id) => paneTabs.tabs.some((t) => t.tabId === id));
  if (!ids.length) return false;
  // A name that is there means "save into that one": the unique constraint
  // would answer it with a raw SQL error.
  const existing = workspaces.findByName(name);
  if (existing && !(await showConfirm({
    title: "Overwrite workspace",
    message: `"${existing.name}" already exists. Replace it with ${ids.length === 1 ? "this tab" : `these ${ids.length} tabs`}?`,
    okLabel: "Overwrite",
  }))) return false;
  const still = ids.filter((id) => paneTabs.tabs.some((t) => t.tabId === id));
  if (!still.length) return false;
  await workspaces.saveTabsAs(existing?.name ?? name, still, existing?.id);
  return true;
}

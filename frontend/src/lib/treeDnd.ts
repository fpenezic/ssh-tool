// Pure helpers for tree drag & drop. Stateless; the actual drag state
// lives in `drag` in stores.svelte.ts (shared with split-view DnD).

import { afterMove, beforeMove, readHosts } from "./folderSettings";
import { api, type Folder, type Connection } from "./api";
import { tree } from "./stores.svelte";
import { toast } from "./toast.svelte.ts";

export type DragKind = "folder" | "connection";
export type DropIntent = "before" | "after" | "inside";

/**
 * Classify drop intent from the pointer Y position within the row.
 * For folders: top quarter = before, bottom quarter = after, middle =
 * inside (child). For connections: just top-half = before, bottom-half =
 * after; they're leaves so 'inside' makes no sense.
 */
export function computeIntent(
  e: DragEvent,
  rowEl: HTMLElement,
  isFolder: boolean
): DropIntent {
  const rect = rowEl.getBoundingClientRect();
  const y = e.clientY - rect.top;
  const h = rect.height;
  if (!isFolder) {
    return y < h / 2 ? "before" : "after";
  }
  if (y < h * 0.25) return "before";
  if (y > h * 0.75) return "after";
  return "inside";
}

/**
 * Reject obviously-bogus drops so we don't draw a false indicator that
 * the backend will then refuse (cycle detection). Backend still
 * validates as the source of truth.
 */
export function isInvalidDrop(
  sourceKind: DragKind,
  sourceId: string,
  targetKind: DragKind,
  targetId: string,
  intent: DropIntent
): boolean {
  if (sourceKind === targetKind && sourceId === targetId) return true;

  // A catalog's root is placed like a folder of your own: at the top or in
  // a local folder.
  if (sourceKind === "folder" && isCatalogRoot(sourceId)) {
    return !canPlaceCatalogRoot(sourceId, targetKind, targetId, intent);
  }

  // Shared catalogs: other catalog rows do not move, and nothing local goes in
  // or beside them inside a catalog (the backend refuses it too). A drop
  // "before" / "after" a catalog root lands at the top level, which is
  // fine for a local row.
  const src = sourceKind === "folder" ? tree.folderById(sourceId) : tree.connectionById(sourceId);
  const tgt = targetKind === "folder" ? tree.folderById(targetId) : tree.connectionById(targetId);
  const catDrop = catalogDropKind(sourceKind, sourceId, targetKind, targetId, intent);
  if (catDrop) return false;
  if (src?.catalog_id) return true;
  if (tgt?.catalog_id) {
    const isRoot = targetKind === "folder" && !tgt.remote_uuid;
    if (intent === "inside" || !isRoot) return true;
  }

  if (sourceKind === "folder") {
    if (intent === "inside" && targetKind === "folder") {
      if (isDescendantOf(targetId, sourceId)) return true;
    }
    if ((intent === "before" || intent === "after") && targetKind === "folder") {
      const t = tree.folderById(targetId);
      const tParent = t?.parent_id ?? null;
      if (tParent !== null && isDescendantOf(tParent, sourceId)) return true;
    }
  }
  return false;
}

export function isCatalogRoot(folderId: string): boolean {
  const f = tree.folderById(folderId);
  return !!f?.catalog_id && !f.remote_uuid;
}

/** Where the folder a drop would put the row in is, and whether a catalog
 *  root may sit there: never in a catalog or a dynamic inventory folder. */
function canPlaceCatalogRoot(sourceId: string, targetKind: DragKind, targetId: string, intent: DropIntent): boolean {
  let parentId: string | null;
  if (intent === "inside") {
    if (targetKind !== "folder") return false;
    parentId = targetId;
  } else if (targetKind === "folder") {
    const t = tree.folderById(targetId);
    if (!t) return false;
    parentId = t.parent_id ?? null;
  } else {
    const t = tree.connectionById(targetId);
    if (!t) return false;
    parentId = t.folder_id ?? null;
  }
  if (parentId === null) return true;
  const parent = tree.folderById(parentId);
  return !!parent && !parent.catalog_id && !tree.isDynamic(parentId) && !isDescendantOf(parentId, sourceId);
}

/**
 * A drop that is a catalog action rather than a local move: "move" (a
 * catalog record into another folder of the same catalog; the backend
 * checks the writer's access on both ends) or "publish" (a local folder
 * onto a catalog folder opens the publish dialog with it as the target).
 */
export function catalogDropKind(
  sourceKind: DragKind, sourceId: string, targetKind: DragKind, targetId: string, intent: DropIntent,
): "move" | "publish" | null {
  if (intent !== "inside" || targetKind !== "folder") return null;
  const tgt = tree.folderById(targetId);
  if (!tgt?.catalog_id || tgt.catalog_skeleton || tgt.catalog_state === "removed") return null;
  const src = sourceKind === "folder" ? tree.folderById(sourceId) : tree.connectionById(sourceId);
  if (!src) return null;
  if (src.catalog_id) {
    if (src.catalog_id !== tgt.catalog_id || !src.remote_uuid || src.catalog_state === "removed") return null;
    if (!tgt.remote_uuid && sourceKind !== "folder") return null; // only folders sit at a catalog's top
    if (sourceKind === "folder" && isDescendantOf(targetId, sourceId)) return null;
    if (sourceKind === "connection" && (src as { folder_id: string | null }).folder_id === targetId) return null;
    return "move";
  }
  if (sourceKind === "folder" && tgt.remote_uuid && !tree.isDynamic(sourceId)) return "publish";
  // A single connection of your own, into a folder of the catalog (not its
  // top: only folders sit there).
  if (sourceKind === "connection" && tgt.remote_uuid && !sourceId.startsWith("dyn:") && (src as { protocol?: string }).protocol !== "local") return "publish";
  return null;
}

function isDescendantOf(candidateID: string, ancestorID: string): boolean {
  if (candidateID === ancestorID) return true;
  let cur = tree.folderById(candidateID);
  while (cur && cur.parent_id) {
    if (cur.parent_id === ancestorID) return true;
    cur = tree.folderById(cur.parent_id);
  }
  return false;
}

/**
 * Resolve a drop intent to (parentId, sortOrder). Used by applyDrop to
 * persist the new placement.
 */
function resolveDropTarget(
  targetKind: DragKind,
  target: Folder | Connection,
  intent: DropIntent
): { parentId: string | null; sortOrder: number } {
  if (intent === "inside") {
    const f = target as Folder;
    const childrenLen = tree.childrenOf(f.id).length + tree.connectionsIn(f.id).length;
    return { parentId: f.id, sortOrder: childrenLen };
  }
  const parentId =
    targetKind === "folder"
      ? (target as Folder).parent_id ?? null
      : (target as Connection).folder_id ?? null;
  const siblings = mergedSiblings(parentId);
  const targetIdx = siblings.findIndex(
    (s) => s.kind === targetKind && s.id === target.id
  );
  if (targetIdx < 0) return { parentId, sortOrder: siblings.length };
  if (intent === "before") return { parentId, sortOrder: siblings[targetIdx].sort };
  return { parentId, sortOrder: siblings[targetIdx].sort + 1 };
}

interface Sibling { kind: DragKind; id: string; sort: number; }
function mergedSiblings(parentId: string | null): Sibling[] {
  return [
    ...tree.childrenOf(parentId).map((f): Sibling => ({ kind: "folder", id: f.id, sort: f.sort_order })),
    ...tree.connectionsIn(parentId).map((c): Sibling => ({ kind: "connection", id: c.id, sort: c.sort_order })),
  ].sort((a, b) => a.sort - b.sort);
}

/**
 * Renumber siblings around the drop. Simpler than fractional indexing -
 * with hundreds of items it's still cheap to rewrite a whole sibling
 * list when reordering.
 */
function renumber(
  parentId: string | null,
  draggedKind: DragKind,
  draggedId: string,
  draggedSort: number
): Sibling[] {
  const sibs = mergedSiblings(parentId).filter(
    (s) => !(s.kind === draggedKind && s.id === draggedId)
  );
  const insertAt = sibs.findIndex((s) => s.sort >= draggedSort);
  const dragged: Sibling = { kind: draggedKind, id: draggedId, sort: 0 };
  if (insertAt < 0) sibs.push(dragged);
  else sibs.splice(insertAt, 0, dragged);
  return sibs.map((s, i) => ({ ...s, sort: i }));
}

/**
 * Reparent the dragged node and renumber its new siblings. Reload tree
 * at the end so all consumers see the new layout.
 */
export async function applyDrop(
  sourceKind: DragKind,
  sourceId: string,
  targetKind: DragKind,
  targetId: string,
  intent: DropIntent
): Promise<void> {
  if (sourceKind === "folder") await readHosts([sourceId]);
  const target =
    targetKind === "folder"
      ? tree.folderById(targetId)
      : tree.connectionById(targetId);
  if (!target) return;

  const { parentId, sortOrder } = resolveDropTarget(targetKind, target, intent);
  const siblingUpdates = renumber(parentId, sourceKind, sourceId, sortOrder);
  const was = sourceKind === "connection" ? beforeMove([sourceId]) : beforeMove([], [sourceId]);

  if (sourceKind === "folder") {
    await api.foldersUpdate({
      id: sourceId,
      parentId: parentId ?? undefined,
      clearParent: parentId === null,
    });
  } else {
    await api.connectionsUpdate({
      id: sourceId,
      folderId: parentId ?? undefined,
      clearFolder: parentId === null,
    });
  }
  for (const s of siblingUpdates) {
    try {
      if (s.kind === "folder") {
        await api.foldersUpdate({ id: s.id, sortOrder: s.sort });
      } else {
        await api.connectionsUpdate({ id: s.id, sortOrder: s.sort });
      }
    } catch (e) { console.error("renumber failed", s, e); }
  }

  if (await tree.load()) afterMove(was);
}

/**
 * Multi-drop: reparent N items into a single target folder (or root).
 * Skips the per-item reorder/renumber dance - moved items get appended
 * to the destination, leaving the source-side ordering unchanged. The
 * intent argument is collapsed: dropping multi on a folder always means
 * "into this folder"; dropping on a non-folder row means "into that
 * row's parent folder". For reorder you single-drag.
 *
 * Folder items skip themselves and any descendants of moved folders
 * (would create a cycle).
 */
export async function applyMultiDrop(
  connIds: string[],
  folderIds: string[],
  targetKind: DragKind,
  targetId: string,
): Promise<void> {
  const target =
    targetKind === "folder"
      ? tree.folderById(targetId)
      : tree.connectionById(targetId);
  if (!target) return;

  const destParentId =
    targetKind === "folder"
      ? (target as Folder).id
      : (target as Connection).folder_id ?? null;

  await applyMultiToParent(connIds, folderIds, destParentId);
}

export async function applyMultiDropToRoot(
  connIds: string[],
  folderIds: string[],
): Promise<void> {
  await applyMultiToParent(connIds, folderIds, null);
}

async function applyMultiToParent(
  connIds: string[],
  folderIds: string[],
  destParentId: string | null,
): Promise<void> {
  // Catalog records move through the catalog (one at a time, as a single
  // drag does), and a catalog folder holds only catalog records: a multi
  // selection leaves those out and says so, instead of a local update the
  // store refuses.
  const destCatalog = destParentId !== null && !!tree.folderById(destParentId)?.catalog_id;
  const keep = (row: { catalog_id?: string | null } | null) => !!row && !row.catalog_id && !destCatalog;
  // A catalog's root moves with the others, except into a dynamic folder.
  const keepFolder = (id: string) =>
    isCatalogRoot(id)
      ? !destCatalog && !(destParentId !== null && tree.isDynamic(destParentId))
      : keep(tree.folderById(id));
  const before = connIds.length + folderIds.length;
  connIds = connIds.filter((id) => keep(tree.connectionById(id)));
  folderIds = folderIds.filter(keepFolder);
  const skipped = before - connIds.length - folderIds.length;
  if (skipped > 0) {
    toast.info(destCatalog
      ? `${skipped} item${skipped === 1 ? "" : "s"} not moved: drag one at a time onto a catalog folder to publish it`
      : `${skipped} catalog record${skipped === 1 ? "" : "s"} not moved: catalog records move one at a time`);
  }
  // Filter folder moves that would create a cycle: dropping a folder
  // into itself or any of its own descendants.
  const safeFolders = folderIds.filter((id) => {
    if (destParentId === null) return true;
    if (destParentId === id) return false;
    return !isDescendantOf(destParentId, id);
  });

  // SQLite (modernc, no WAL) serialises writes; firing N updates in
  // parallel produced "database is locked" failures and ~50% of rows
  // silently stayed put. Sequential is plenty fast at any realistic
  // multi-select size.
  await readHosts(safeFolders);
  const was = beforeMove(connIds, safeFolders);
  for (const id of connIds) {
    try {
      await api.connectionsUpdate({
        id,
        folderId: destParentId ?? undefined,
        clearFolder: destParentId === null,
      });
    } catch (e) { console.error("multi-drop conn failed", id, e); }
  }
  for (const id of safeFolders) {
    try {
      await api.foldersUpdate({
        id,
        parentId: destParentId ?? undefined,
        clearParent: destParentId === null,
      });
    } catch (e) { console.error("multi-drop folder failed", id, e); }
  }
  if (await tree.load()) afterMove(was);
}

/**
 * Drop directly into the root (no specific target row). Used by an
 * empty area below the tree to reorganise back to top level.
 */
export async function applyDropToRoot(
  sourceKind: DragKind,
  sourceId: string
): Promise<void> {
  if (sourceKind === "folder") await readHosts([sourceId]);
  const siblings = mergedSiblings(null);
  const targetSort = siblings.length; // append at end
  const siblingUpdates = renumber(null, sourceKind, sourceId, targetSort);
  const was = sourceKind === "connection" ? beforeMove([sourceId]) : beforeMove([], [sourceId]);

  if (sourceKind === "folder") {
    await api.foldersUpdate({
      id: sourceId,
      clearParent: true,
    });
  } else {
    await api.connectionsUpdate({
      id: sourceId,
      clearFolder: true,
    });
  }
  for (const s of siblingUpdates) {
    try {
      if (s.kind === "folder") {
        await api.foldersUpdate({ id: s.id, sortOrder: s.sort });
      } else {
        await api.connectionsUpdate({ id: s.id, sortOrder: s.sort });
      }
    } catch (e) { console.error("renumber failed", s, e); }
  }
  if (await tree.load()) afterMove(was);
}

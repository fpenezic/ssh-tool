// Tiny pub/sub for the dynamic-folder editor modal so any tree
// context-menu can open it without prop-drilling.
class DynEditorStore {
  open = $state(false);
  parentId = $state<string | null>(null);
  existingFolderId = $state<string | null>(null);
  // Preselected in a new folder, "" for the usual first one.
  provider = $state("");

  showNew(parentId: string | null, provider = "") {
    this.parentId = parentId;
    this.provider = provider;
    this.existingFolderId = null;
    this.open = true;
  }

  showEdit(folderId: string) {
    this.parentId = null;
    this.existingFolderId = folderId;
    this.open = true;
  }

  close() {
    this.open = false;
    this.parentId = null;
    this.existingFolderId = null;
  }
}

export const dynEditor = new DynEditorStore();

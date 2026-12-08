// Which session row the New / Edit session dialog is open for.

import type { TerminalSession } from "./api";

class LauncherModalStore {
  pending = $state<{ connId: string; row: TerminalSession | null } | null>(null);

  create(connId: string) { this.pending = { connId, row: null }; }
  edit(row: TerminalSession) { this.pending = { connId: row.connection_id, row }; }
  close() { this.pending = null; }
}

export const launcherModal = new LauncherModalStore();

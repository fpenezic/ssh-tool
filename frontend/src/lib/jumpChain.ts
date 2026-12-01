import type { JumpHostOverride, JumpHostSpec } from "./api";

// A hop with nothing to dial: no typed host and no saved connection picked
// (an "Add hop" left blank, or an import whose bastion was not linked).
// Connecting refuses one; saving from the editor does too. The backend
// keeps it on save on purpose: dropping it would turn a chain into a
// direct connection.
export function isEmptyHop(h: Pick<JumpHostSpec, "hostname" | "connection_id"> | null | undefined): boolean {
  if (!h) return true;
  if (h.connection_id !== undefined && h.connection_id !== null) return !String(h.connection_id).trim();
  return !(h.hostname ?? "").trim();
}

// The 1-based number of the first empty hop of a chain, 0 when none.
export function firstEmptyHop(v: JumpHostOverride | undefined | null): number {
  if (!v || v.kind !== "chain") return 0;
  let n = 0;
  for (let cur: JumpHostSpec | undefined = v.chain; cur && n < 100; cur = cur.via) {
    n++;
    if (isEmptyHop(cur)) return n;
  }
  return 0;
}

export function emptyHopMessage(n: number): string {
  return `Jump hop ${n} has no host: pick a saved connection, type a host or remove the hop.`;
}

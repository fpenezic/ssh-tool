// Opening many connections is one action for the user, though they connect one
// after the other: a Not now to "Connect VPN?" is about all of them. The backend
// takes these connections as begun when this did; what else is opened meanwhile
// is asked for itself.
import { api } from "./api";

let last = 0;

// ids: connection ids, "dyn:<entry id>" for inventory hosts. Returns what to call
// when they are all through.
export async function beginTogether(ids: string[]): Promise<() => void> {
  const token = `${Date.now()}-${++last}`;
  const told = await api.openTogether(token, ids).then(() => true, () => false);
  return () => {
    if (told) api.openTogetherDone(token).catch(() => {});
  };
}

export async function openTogether<T>(ids: string[], run: () => Promise<T>): Promise<T> {
  const done = await beginTogether(ids);
  try {
    return await run();
  } finally {
    done();
  }
}

// The connections of saved tabs, whatever their panes hold.
export function idsInTabs(tabs: unknown): string[] {
  const out = new Set<string>();
  const walk = (v: unknown) => {
    if (!v || typeof v !== "object") return;
    const o = v as Record<string, unknown>;
    if (typeof o.connectionId === "string" && o.connectionId) out.add(o.connectionId);
    if (typeof o.entryId === "string" && o.entryId) out.add("dyn:" + o.entryId);
    for (const x of Object.values(o)) walk(x);
  };
  walk(tabs);
  return [...out];
}

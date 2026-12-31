// What the Known hosts list shows for a key: its address, and the connections
// and inventory hosts at that address.

export interface HostKeyRow { hostname: string; port: number; key_type: string; fingerprint: string }
type Conn = { id: string; name: string; hostname: string; overrides?: { port?: number | null } };
type User = { id: string; name: string; port?: number | null };

export const addressOf = (h: { hostname: string; port: number }) =>
  h.port === 22 ? h.hostname : h.hostname.includes(":") ? `[${h.hostname}]:${h.port}` : `${h.hostname}:${h.port}`;

/** Host name -> what connects to it. The port is known only where the
 *  connection sets its own; an inherited one is not looked up. */
export function usersByHost(conns: Conn[], inventory: Record<string, { id: string; name: string; hostname: string }[]>): Map<string, User[]> {
  const out = new Map<string, User[]>();
  const add = (host: string, u: User) => {
    if (!host) return;
    const k = host.toLowerCase();
    const list = out.get(k);
    if (list) list.push(u);
    else out.set(k, [u]);
  };
  for (const c of conns) add(c.hostname, { id: c.id, name: c.name, port: c.overrides?.port });
  for (const list of Object.values(inventory)) for (const e of list ?? []) add(e.hostname, { id: "dyn:" + e.id, name: e.name });
  return out;
}

export const usersOf = (users: Map<string, User[]>, h: { hostname: string; port: number }): User[] =>
  (users.get(h.hostname.toLowerCase()) ?? []).filter((u) => u.port == null || u.port === h.port);

export function filterHosts<T extends HostKeyRow>(hosts: T[], users: Map<string, User[]>, filter: string): T[] {
  const q = filter.trim().toLowerCase();
  if (!q) return hosts;
  return hosts.filter((h) =>
    [addressOf(h), h.key_type, h.fingerprint, ...usersOf(users, h).map((u) => u.name)].some((s) => s.toLowerCase().includes(q)));
}

// What the Known hosts list shows for a key: its address, and the connections
// and inventory hosts at that address or going through it.

export interface HostKeyRow { hostname: string; port: number; key_type: string; fingerprint: string }
type Hop = { hostname?: string; port?: number | null; connection_id?: string; via?: Hop };
type Jump = { jump_host?: { chain?: Hop } };
type Conn = { id: string; name: string; hostname: string; overrides?: Jump & { port?: number | null } };
type Folder = { id: string; name: string; settings?: Jump };
type User = { id: string; name: string; port?: number | null };

export const addressOf = (h: { hostname: string; port: number }) =>
  h.port === 22 ? h.hostname : h.hostname.includes(":") ? `[${h.hostname}]:${h.port}` : `${h.hostname}:${h.port}`;

/** Host name -> what connects to it. The port is known only where the
 *  connection sets its own; an inherited one is not looked up. */
export function usersByHost(conns: readonly Conn[], inventory: Record<string, { id: string; name: string; hostname: string }[]>, folders: readonly Folder[] = []): Map<string, User[]> {
  const out = new Map<string, User[]>();
  const add = (host: string, u: User) => {
    if (!host) return;
    const k = host.replace(/^\[|\]$/g, "").toLowerCase(); // kept without the brackets of an IPv6 address
    const list = out.get(k);
    if (list) list.push(u);
    else out.set(k, [u]);
  };
  for (const c of conns) add(c.hostname, { id: c.id, name: c.name, port: c.overrides?.port });
  for (const list of Object.values(inventory)) for (const e of list ?? []) add(e.hostname, { id: "dyn:" + e.id, name: e.name });
  // A jump host typed as an address; a saved one is a connection of its own.
  const hops = (id: string, name: string, s?: Jump) => {
    let h = s?.jump_host?.chain;
    for (let i = 0; h && i < 100; i++, h = h.via) {
      if (!h.connection_id) add(h.hostname ?? "", { id, name: `${name} (jump host)`, port: h.port ?? 22 });
    }
  };
  for (const f of folders) hops(f.id, f.name, f.settings);
  for (const c of conns) hops(c.id, c.name, c.overrides);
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

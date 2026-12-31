import type { PortForward, ProxyBookmark } from "./api";

/** A forward's bookmarks to offer: the user's own, then the ones its
 *  catalog record shares (revision 6) that no own bookmark already has.
 *  A shared URL listed twice is offered once: lists key rows by URL. */
export function forwardBookmarks(f: PortForward): ProxyBookmark[] {
  const own = f.bookmarks ?? [];
  return [...own, ...sharedBookmarks(f)];
}

/** The shared bookmarks not already among the user's own, first one per URL. */
export function sharedBookmarks(f: PortForward): ProxyBookmark[] {
  const seen = new Set((f.bookmarks ?? []).map((b) => b.url));
  const out: ProxyBookmark[] = [];
  for (const b of f.catalog_bookmarks ?? []) {
    if (seen.has(b.url)) continue;
    seen.add(b.url);
    out.push(b);
  }
  return out;
}

/** Where a browser on this machine reaches a listener bound to addr. */
export function browseHost(addr: string | null | undefined): string {
  const a = (addr ?? "").replace(/^\[|\]$/g, "");
  if (!a || a === "0.0.0.0") return "127.0.0.1";
  if (a === "::") return "[::1]";
  return a.includes(":") ? `[${a}]` : a;
}

/** The URL to save for a page opened on an auto port, which is another one
 *  next time: the port of its host part becomes {port}. Only for the
 *  forward's own listener; another host's port is that host's. */
export function withPortPlaceholder(url: string, addr: string | null | undefined, port: number): string {
  // As the browser writes it: IPv6 has many spellings.
  const canon = (host: string) => { try { return new URL(`http://${host}/`).hostname; } catch { return host.toLowerCase(); } };
  // localhost is the listener only when that is where it listens.
  const own = new Set([canon(browseHost(addr))]);
  if (["127.0.0.1", "localhost", "[::1]"].some((h) => own.has(h))) own.add("localhost");
  return url.replace(/^([a-z]+:\/\/)(\[[^\]]*\]|[^/?#:]+):(\d+)(?=[/?#]|$)/i,
    (all, scheme, host, p) => (Number(p) === port && own.has(canon(host)) ? `${scheme}${host}:{port}` : all));
}

/** Where the bookmark `was`, opened for editing at `index`, is in `list` now;
 *  -1 when it is not. Another one may have been removed in the meantime, so it is
 *  looked for by what it was. */
export function bookmarkAt(list: ProxyBookmark[], index: number, was: ProxyBookmark): number {
  const same = (b?: ProxyBookmark) => !!b && b.name === was.name && b.url === was.url;
  return same(list[index]) ? index : list.findIndex(same);
}

/** `list` with the bookmark `was`, opened for editing at `index`, replaced by
 *  `now`; null when it is not there any more. */
export function replaceBookmark(list: ProxyBookmark[], index: number, was: ProxyBookmark, now: ProxyBookmark): ProxyBookmark[] | null {
  const at = bookmarkAt(list, index, was);
  return at < 0 ? null : list.map((b, i) => (i === at ? now : b));
}

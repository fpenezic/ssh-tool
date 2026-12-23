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
 *  next time: the port of its host part becomes {port}. */
export function withPortPlaceholder(url: string, port: number): string {
  return url.replace(/^([a-z]+:\/\/(?:\[[^\]]*\]|[^/?#:]+)):(\d+)(?=[/?#]|$)/i,
    (all, host, p) => (Number(p) === port ? `${host}:{port}` : all));
}

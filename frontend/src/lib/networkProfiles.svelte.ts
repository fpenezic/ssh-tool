// Shared store for network profiles (userspace WireGuard). Loaded
// lazily by the first consumer (Settings manager card, DetailPane
// network dropdown); refreshed on the backend's network_tunnel_changed
// event so tunnel status pills stay live.

import { api, type NetworkProfileInfo } from "./api";
import { EventsOn } from "./wailsRuntime";

// A WireGuard device runs whether or not the other side is there: until the
// first handshake nobody has answered, and later it can fall silent again
// (silent: a connection through it got no answer). The other kinds only run
// once logged in.
type VpnStatus = { running: boolean; last_handshake?: number; silent?: boolean };
export function vpnSilent(kind: string, st: VpnStatus): boolean {
  return kind === "wireguard" && st.running && (!st.last_handshake || !!st.silent);
}

/** What a VPN that is down waits for, by the profile's own choice. */
export function vpnDownText(np: Pick<NetworkProfileInfo, "on_demand">): string {
  if (np.on_demand === "ask") return "Asks before it connects, when something needs it";
  if (np.on_demand === "manual") return "Stays down until you press Connect";
  return "Comes up with the first connection through it";
}

export function vpnState(np: NetworkProfileInfo): { text: string; tone: "ok" | "warn" | "off"; title: string } {
  if (np.paused) return { text: "paused", tone: "warn", title: "Paused: connections dial directly" };
  if (!np.status.running) return { text: "down", tone: "off", title: vpnDownText(np) };
  if (np.status.silent && np.status.last_handshake) {
    const since = new Date(np.status.last_handshake * 1000).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
    return { text: "not answering", tone: "warn", title: `The VPN server stopped answering, last heard from about ${since}. What goes through it does not work until it is back.` };
  }
  if (vpnSilent(np.kind, np.status)) return { text: "no reply yet", tone: "warn", title: "Started, but the VPN server has not answered yet. Check its address and keys, and that UDP gets through." };
  return { text: "up", tone: "ok", title: "" };
}

class NetworkProfilesStore {
  list = $state<NetworkProfileInfo[]>([]);
  loading = $state(false);
  error = $state<string | null>(null);
  private loaded = false;
  private subscribed = false;

  // Loads overlap (a write's refresh, a tunnel event): only the newest
  // one's answer is applied, so an older list cannot land last.
  private gen = 0;

  async load(force = false) {
    // Before the first request: an event during it would be missed.
    if (!this.subscribed) {
      this.subscribed = true;
      EventsOn("network_tunnel_changed", () => {
        this.load(true).catch(() => {});
      });
    }
    if (this.loaded && !force) return;
    const gen = ++this.gen;
    this.loading = true;
    this.error = null;
    try {
      const list = (await api.networkProfilesList()) ?? [];
      if (gen === this.gen) {
        this.list = list;
        this.loaded = true;
      }
    } catch (e) {
      if (gen === this.gen) {
        this.error = String(e);
        // It may have overtaken a load that would have succeeded: with
        // nothing to show yet, ask again.
        if (!this.loaded) setTimeout(() => { if (gen === this.gen) void this.load(true); }, 2000);
      }
    } finally {
      if (gen === this.gen) this.loading = false;
    }
  }

  byId(id: string): NetworkProfileInfo | undefined {
    return this.list.find((p) => p.id === id);
  }

  nameOf(id: string): string {
    return this.byId(id)?.name ?? id;
  }
}

export const networkProfiles = new NetworkProfilesStore();

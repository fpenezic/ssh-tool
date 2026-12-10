// Everything the status bar's issues badge reports, in one list.
//
// The badge used to show a count and put the details in a tooltip, and a
// click went to a Settings section without saying which issue it was
// about. Each issue now carries its own description and its own way to
// the place that fixes it, rendered by IssuesPanel.
//
// Sources: desktop integration problems (desktopAlerts), credentials
// with a user-set expiry inside the warning window, credentials whose
// external store is not registered on this machine, opkssh certs
// running out of their lifetime, and catalogs that cannot sync (out of
// reach, signed out) - listed while it lasts or until dismissed, gone
// after a good pass. Conditions that persist until fixed -
// anything transient belongs in a toast.

import { api, type OpksshCertLifetime } from "./api";
import { credentials, view, selection } from "./stores.svelte";
import { desktopAlerts } from "./desktopAlerts.svelte";
import { expiringCredentials, opksshExpiry } from "./credExpiry";
import { toast } from "./toast.svelte.ts";
import { errMsg } from "./connectErrors";
import { catalogs } from "./catalog.svelte";

export type IssueSeverity = "warn" | "error";

export interface Issue {
  id: string;
  severity: IssueSeverity;
  title: string;
  detail: string;
  actionLabel: string;
  action: () => void;
  // Set on issues the user may hide without fixing them.
  dismiss?: () => void;
  dismissHint?: string;
  // Set on opkssh issues: the panel adds a Sign in now button for it.
  opkssh?: { credentialId: string; name: string };
}

const STORE_LABELS: Record<string, string> = {
  keepass: "KeePass database",
  bitwarden: "Bitwarden / Vaultwarden server",
  infisical: "Infisical server",
};

function openCredential(id: string) {
  view.setTab("credentials");
  selection.selectCredentialById(id);
}

class IssuesStore {
  // Minute clock: opkssh windows can be hours long, so the level has to
  // move while the app sits open. The cert list is refreshed on the same
  // beat - a connect that signed in again replaces the cert behind it.
  now = $state(Date.now());
  opkssh = $state<OpksshCertLifetime[]>([]);
  // Credentials with a sign-in in flight, so the panel can turn the button
  // into Cancel. Lives here, not in the panel: closing the panel must not
  // lose track of a browser flow that is still running.
  signingIn = $state<Set<string>>(new Set());
  private timer: ReturnType<typeof setInterval> | null = null;

  async signIn(credentialId: string, name: string) {
    if (this.signingIn.has(credentialId)) return;
    this.signingIn = new Set([...this.signingIn, credentialId]);
    try {
      await api.opksshSignIn(credentialId);
      toast.ok(`${name}: signed in`);
      await this.refreshOpkssh();
    } catch (e) {
      const msg = errMsg(e);
      // A cancel the user clicked is not news to them.
      if (!/cancel/i.test(msg)) toast.err(`${name}: ${msg}`);
    } finally {
      const next = new Set(this.signingIn);
      next.delete(credentialId);
      this.signingIn = next;
    }
  }

  cancelSignIn(credentialId: string) {
    void api.opksshSignInCancel(credentialId);
  }

  start() {
    if (this.timer) return;
    void this.refreshOpkssh();
    this.timer = setInterval(() => {
      this.now = Date.now();
      void this.refreshOpkssh();
      void credentials.refreshStoreIssues();
    }, 60_000);
  }

  stop() {
    if (this.timer) clearInterval(this.timer);
    this.timer = null;
  }

  async refreshOpkssh() {
    try {
      this.opkssh = (await api.opksshCertLifetimes()) ?? [];
    } catch {
      // A locked vault answers with an empty list, not an error; a real
      // failure here is not something the user can act on from a badge.
    }
  }

  get items(): Issue[] {
    const out: Issue[] = [];
    for (const a of desktopAlerts.alerts) {
      out.push({
        id: a.id, severity: "warn", title: a.message, detail: a.detail,
        actionLabel: "Open Settings", action: () => view.setTabSettingsSection(a.section),
      });
    }
    for (const c of expiringCredentials(credentials.list, this.now)) {
      const expired = c.info.level === "expired";
      out.push({
        id: `cred-exp:${c.id}`,
        severity: expired ? "error" : "warn",
        title: `${c.name}: ${c.info.label}`,
        detail: expired
          ? "The secret has passed the expiry date set on it. Rotate it, then update or clear the date."
          : "The secret expires soon. Rotate it before then, then update the date.",
        actionLabel: "Open credential", action: () => openCredential(c.id),
      });
    }
    for (const o of this.opkssh) {
      const x = opksshExpiry(o.start, o.end, this.now);
      if (x.level === "ok") continue;
      const left = Math.round(x.fraction * 100);
      out.push({
        id: `opkssh:${o.credential_id}`,
        severity: x.level === "soon" ? "warn" : "error",
        title: `${o.name}: ${x.label}`,
        detail: x.level === "expired"
          ? "The opkssh certificate has run out. The next connect with it opens the browser to sign in."
          : `The opkssh certificate has ${left}% of its lifetime left. Once it runs out, the next connect opens the browser to sign in.`,
        actionLabel: "Open credential", action: () => openCredential(o.credential_id),
        opkssh: { credentialId: o.credential_id, name: o.name },
      });
    }
    for (const c of catalogs.troubled) {
      const signedOut = c.state === "signed_out";
      out.push({
        id: `catalog:${c.id}`,
        severity: signedOut ? "error" : "warn",
        title: signedOut ? `${c.name}: signed out` : `${c.name}: cannot sync`,
        detail: signedOut
          ? "The catalog ended this machine's session. Its connections keep working as last synced; sign in again to get changes."
          : `${c.error || c.last_error || "The catalog server did not answer"}. Its connections keep working as last synced; the sync retries on its own.`,
        actionLabel: "Open catalog", action: () => catalogs.open(c.id, ""),
        // Out of reach is often on purpose (off the VPN, at home); a
        // signed-out session needs the user, so that one stays.
        ...(signedOut ? {} : {
          dismiss: () => catalogs.dismissSyncIssue(c.id),
          dismissHint: "Hide this until the catalog has synced again",
        }),
      });
    }
    // Credentials read from a store kind with no registration on this
    // machine (registrations do not sync): one entry per kind, since the
    // fix is one registration in Settings, not one per credential.
    const byStore = new Map<string, string[]>();
    for (const i of credentials.storeIssues.values()) {
      const names = byStore.get(i.store) ?? [];
      names.push(i.name);
      byStore.set(i.store, names);
    }
    for (const [store, names] of byStore) {
      const label = STORE_LABELS[store] ?? store;
      const n = names.length;
      const shown = names.slice(0, 3).join(", ") + (n > 3 ? ` and ${n - 3} more` : "");
      out.push({
        id: `cred-store:${store}`,
        severity: "warn",
        title: `${n} credential${n === 1 ? "" : "s"} read from a ${label} not registered here`,
        detail: store === "infisical"
          ? `${shown}: no ${label} is registered on this machine; only the last value read here is used, if there is one. Registrations do not travel with sync; add it in Settings - External secrets.`
          : `${shown}: no ${label} is registered on this machine, so ${n === 1 ? "its secret is" : "their secrets are"} not filled in: a VPN login asks for it, an SSH connect stops with the error. Registrations do not travel with sync; add it in Settings - External secrets.`,
        // keepass / bitwarden / infisical open External secrets on that tab.
        actionLabel: "Open Settings", action: () => view.setTabSettingsSection(store),
      });
    }
    // Errors first; the order inside each group is the sources' own.
    return out.sort((a, b) => (a.severity === b.severity ? 0 : a.severity === "error" ? -1 : 1));
  }

  get severity(): IssueSeverity | null {
    const items = this.items;
    if (items.length === 0) return null;
    return items.some((i) => i.severity === "error") ? "error" : "warn";
  }
}

export const issues = new IssuesStore();

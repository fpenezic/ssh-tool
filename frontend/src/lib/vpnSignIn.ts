// Browser sign-in of a NetBird / Tailscale profile on this computer: what the
// profile's page says about it.
import type { VPNSignIn } from "./api";

export const LOGIN_BROWSER = "browser";

export function signInText(s: VPNSignIn, when: (unix: number) => string = (u) => new Date(u * 1000).toLocaleString()): string {
  if (s.expired) return s.expires ? `Ended ${when(s.expires)}. Connect opens the sign-in page again.` : "Ended. Connect opens the sign-in page again.";
  if (!s.signed_in) return "Not signed in on this computer. Connect opens the sign-in page in your browser.";
  return s.expires ? `Signed in on this computer until ${when(s.expires)}` : "Signed in on this computer";
}

/** There is something to sign out of. */
export function canSignOut(s: VPNSignIn): boolean {
  return s.signed_in || s.expired;
}

// Maps raw Go/SSH error strings to plain-English explanations.
//
// The Connect button's failure path lands here. We look for known
// substrings in the raw error (case-insensitive), pick the friendliest
// rendering, and let the caller surface the raw text behind a toggle
// for the cases where the user (or the developer debugging) needs it.
//
// Order matters: more specific patterns first. The first match wins.

export interface FriendlyError {
  // Short one-liner, suitable for the red banner.
  summary: string;
  // Optional hint with possible causes / next steps. Rendered on a
  // second line in lighter text.
  hint?: string;
  // The summary names the place itself; no "at <hop>" is added.
  whole?: boolean;
}

interface Rule {
  // Substring to look for inside the raw error (lower-cased compare).
  match: string | RegExp;
  // Either a static summary/hint or a function that builds one from
  // the raw text (for cases where the message wants to quote a host
  // or auth method back to the user).
  to: FriendlyError | ((raw: string) => FriendlyError);
}

// Try to lift the "jump bastion1: …" or "target host: …" prefix from
// the raw error and prepend "Failed at <hop>: " to the human summary.
// The backend wraps every hop error with `fmt.Errorf("%s: %w", h.Label, …)`,
// where Label is "jump <hostname>" or "target <hostname>".
function hopPrefix(raw: string): { hop: string; rest: string } | null {
  const m = /^(?:shared bastion:\s*)?(jump|target)\s+(.+?):\s+(.+)$/is.exec(raw);
  if (!m) return null;
  const kind = m[1].toLowerCase();
  const hostname = m[2];
  const rest = m[3];
  const hop = kind === "target" ? `target host (${hostname})` : `jump host (${hostname})`;
  return { hop, rest };
}

// A dial that a running VPN carried: the VPN is not what stopped it.
const VIA_VPN = /(through VPN|via tunnel) "((?:[^"\\]|\\.)+)": /;
const viaVpn = (raw: string) => { const m = VIA_VPN.exec(raw); return m && `"${m[2]}"`; };

const SILENT_VPN = /VPN "(.+?)" did not answer \(([^)]*)\)/;

function withHop(raw: string, f: FriendlyError): FriendlyError {
  const p = hopPrefix(raw);
  if (!p || f.whole) return f;
  return {
    summary: `${f.summary} at ${p.hop}`,
    hint: f.hint,
  };
}

const RULES: Rule[] = [
  // The VPN on the way is silent: the hop named in the error was never
  // contacted. Before every timeout rule, and without the hop's name.
  {
    match: SILENT_VPN,
    to: (raw) => {
      const [, name, how] = SILENT_VPN.exec(raw)!;
      const hop = hopPrefix(raw)?.hop;
      return {
        summary: `VPN ${name} did not answer (${how})`,
        hint: `${hop ? hop[0].toUpperCase() + hop.slice(1) : "The host"} was not contacted. Check the VPN server's address and keys in its profile, and that this network lets its UDP port through.`,
        whole: true,
      };
    },
  },
  {
    match: "open connection to the jump host does not answer",
    to: {
      summary: "The jump host stopped answering",
      hint: "It answered earlier, and signing in to it again did not help. Check that it is up, and the network or VPN in front of it.",
    },
  },
  {
    match: "the ssh connection this goes through was lost",
    to: {
      summary: "The SSH connection this goes through was lost",
      hint: "Try again: that connects anew, and says where the way stops when it still does.",
    },
  },
  // A VPN that is not connected without a word (its profile says so).
  {
    match: /VPN "(.+?)" connects only by hand/,
    to: (raw) => ({
      summary: `VPN ${/VPN "(.+?)" connects only by hand/.exec(raw)![1]} is not connected`,
      hint: "Its profile leaves it down until you press Connect: in the VPN list on the home page, or in Settings > Network profiles. There you can also have it connect by itself or ask.",
      whole: true,
    }),
  },
  {
    match: /VPN "(.+?)" was not connected: /,
    to: (raw) => {
      const [, name, why] = /VPN "(.+?)" was not connected: (.+)/.exec(raw)!;
      return { summary: `Cancelled: VPN ${name} was not connected`, hint: why.startsWith("you chose") ? "Open the connection again to be asked once more." : "The question was not answered. Open the connection again to be asked once more.", whole: true };
    },
  },
  // The user's own answer, wrapped in handshake errors: before those.
  {
    match: "host key rejected by user",
    to: {
      summary: "Cancelled: the host key was not accepted",
      hint: "The connection stopped before your login was sent to this host. Connect again to see the key once more.",
    },
  },
  {
    match: "cancelled by user",
    to: { summary: "Cancelled", hint: "The login prompt was closed. Connect again to be asked once more." },
  },
  {
    match: /no route to host|host is unreachable|network is unreachable/i,
    to: (raw) => {
      const vpn = viaVpn(raw);
      return {
        summary: "No answer",
        hint: vpn
          ? `The VPN ${vpn} works, but this host is not reachable behind it. It is down, or its address is wrong.`
          : "There is no way to this host from here. It is down, its address is wrong, or it needs a VPN that is not set for it.",
      };
    },
  },
  {
    // A VPN plugin's proxy has this one answer for every dial that failed.
    match: "unknown error connection refused",
    to: (raw) => ({
      summary: "No answer",
      hint: `The VPN ${viaVpn(raw) ?? ""} is up, but could not get through to this host. It is down, its address is wrong, or nothing listens on that port.`.replace("  ", " "),
    }),
  },
  {
    match: /connection (?:was )?refused/i, // the VPN's own network stack says "was"
    to: (raw) => {
      const vpn = viaVpn(raw);
      return {
        summary: "Connection refused",
        hint: `${vpn ? `The VPN ${vpn} works and the host answers` : "The host answers"}, but nothing listens on that port. Wrong port, or sshd is not running?`,
      };
    },
  },
  {
    // Before "i/o timeout": the server answered, then the key exchange
    // stalled - the backend flags this as a likely MTU problem and appends
    // what to change (the network profile's MTU, or where else to look).
    match: "key exchange stalled",
    to: (raw) => {
      const m = /likely an MTU problem on the path\.\s*(.+)$/is.exec(raw);
      return {
        summary: "Key exchange stalled - likely an MTU problem",
        hint: "The server answered, but the larger packets of the key exchange never arrived." +
          (m ? " " + m[1] : ""),
      };
    },
  },
  {
    match: "authentication took longer than", // before "i/o timeout", which it ends with
    to: {
      summary: "Signing in did not finish",
      hint: "The host answered, but the login got no reply in time. Look at how the server checks logins (a directory, a key command, a push to a phone).",
    },
  },
  {
    match: "i/o timeout",
    to: (raw) => {
      const vpn = viaVpn(raw);
      return {
        summary: "Connection timed out",
        hint: vpn
          ? `The VPN ${vpn} is up, but this host did not answer through it. It might be down, or behind a firewall.`
          : "The host didn't respond. It might be down, behind a firewall, or the network is slow.",
      };
    },
  },
  {
    match: "no such host",
    to: (raw) => {
      const vpn = viaVpn(raw);
      // Only its own dial: starting the VPN or reading its login looks names
      // up as well.
      const jump = /^(?:shared bastion:\s*)?jump\s+(.+?):\s+dial:\s+(?:(?:through VPN|via tunnel) "(?:[^"\\]|\\.)+":\s+)?(?:dial \w+:\s+)?lookup\s/is.exec(raw)?.[1];
      return {
        // "at jump host X" would read as if X did not know the name behind it.
        summary: jump ? `The name of the jump host ${jump} could not be resolved` : "Hostname could not be resolved",
        whole: !!jump,
        hint: vpn
          ? `The VPN ${vpn} is up, but its DNS does not know this name. A typo, or a DNS server missing in the profile?`
          : "DNS lookup failed. Typo in the hostname, missing /etc/hosts entry, or a VPN that is not set for this host?",
      };
    },
  },
  {
    match: "unable to authenticate",
    to: (raw) => {
      // Go's SSH library tacks on the attempted methods list.
      const m = /attempted methods \[([^\]]+)\]/i.exec(raw);
      const methods = (m ? m[1] : "").replace(/^none\s*/, ""); // the question which there are
      return {
        summary: "Authentication failed",
        hint: methods
          ? `The server rejected every method we tried (${methods}). Wrong password / key / username?`
          : "Wrong password, wrong key, or the server doesn't accept the credential type configured.",
      };
    },
  },
  {
    match: "ssh: handshake failed",
    to: {
      summary: "SSH handshake failed",
      hint: "Reached the host on the SSH port but the protocol negotiation failed. Server may not be sshd, or there's a version mismatch.",
    },
  },
  {
    match: "host key mismatch",
    to: {
      summary: "Host key mismatch",
      hint: "The server's host key doesn't match the one we trusted before. Could be a server reinstall, a port reuse - or a MITM. Review under Settings → Known hosts.",
    },
  },
  {
    match: "ssh: rejected: connect failed",
    to: {
      summary: "The jump host could not reach the server",
      hint: "The way up to the jump host works. The server behind it is down, or its name or address is not known there.",
    },
  },
  {
    match: "ssh: rejected: administratively prohibited",
    to: {
      summary: "Channel rejected by server",
      hint: "The server refused to open the requested channel (shell / port-forward). Check sshd config - AllowTcpForwarding, PermitOpen, ForceCommand.",
    },
  },
  {
    match: "permission denied",
    to: {
      summary: "Permission denied",
      hint: "Authentication succeeded but the server denied something - usually a forbidden command or restricted shell.",
    },
  },
  {
    match: "context canceled",
    to: {
      summary: "Connection cancelled",
      hint: "The connect attempt was aborted. Usually means the app closed the session before authentication finished.",
    },
  },
  {
    match: "context deadline exceeded",
    to: (raw) => {
      const vpn = viaVpn(raw);
      return {
        summary: "Connection timed out",
        hint: vpn
          ? `The VPN ${vpn} is up, but this host did not answer through it. It might be down, or behind a firewall.`
          : "Took too long to connect. Raise the timeout in Settings, or check whether the host is reachable.",
      };
    },
  },
];

// Wails v3 wraps backend errors as JSON: {"message":"…","cause":…,"kind":"RuntimeError"}.
// Peel the .message back out so substring rules + the hop prefix
// regex see the plain Go error string they expect.
export function unwrapRaw(raw: string): string {
  return unwrap(raw);
}

// errMsg turns whatever a Wails IPC rejection throws into a plain,
// human-readable string. The reject value may be:
//   - an Error/object whose .message is itself the JSON envelope
//     {"message":"...","cause":{},"kind":"RuntimeError"}
//   - a bare JSON-envelope string
//   - a plain string
// In every case we peel back to the Go error's own message. Use this at
// catch sites instead of `e?.message ?? String(e)`, which leaks the raw
// JSON to the UI.
export function errMsg(e: unknown): string {
  if (e == null) return "Unknown error";
  if (typeof e === "string") return unwrap(e);
  if (typeof e === "object") {
    const m = (e as { message?: unknown }).message;
    if (typeof m === "string") return unwrap(m);
  }
  return unwrap(String(e));
}
function unwrap(raw: string): string {
  const s = (raw ?? "").trim();
  if (!s.startsWith("{")) return s;
  try {
    const o = JSON.parse(s);
    if (o && typeof o.message === "string") return o.message;
  } catch { /* not JSON - fall through */ }
  return s;
}

// tabErr is errMsg for a database or Kafka tab: when the way there is what
// failed, in the words of the connection page. Other errors are the server's
// own and stay as they are.
export function tabErr(e: unknown): string {
  const raw = errMsg(e);
  if (!SILENT_VPN.test(raw) && !VIA_VPN.test(raw)) return raw;
  const f = explain(raw);
  return f.hint ? `${f.summary}. ${f.hint}` : f.summary;
}

export function explain(raw: string): FriendlyError {
  // What the VPN met counts, not the direct try after it.
  const r = unwrap((raw ?? "").toString()).replace(/ \(direct dial failed too: .*\)/s, "");
  // Its name is the user's own text and says nothing about the error.
  const text = r.replace(VIA_VPN, '$1 "": ');
  const lower = text.toLowerCase();
  for (const rule of RULES) {
    let hit = false;
    if (typeof rule.match === "string") {
      hit = lower.includes(rule.match);
    } else {
      hit = rule.match.test(text);
    }
    if (hit) {
      const f = typeof rule.to === "function" ? rule.to(r) : rule.to;
      return withHop(r, f);
    }
  }
  // Unknown error - surface the raw line as the summary so the user at
  // least sees what's wrong.
  return { summary: r || "Connect failed" };
}

// What the user answered or left unanswered, as the app words it: the same
// question again is not a retry.
const DECIDED = ["you chose not now", "connects only by hand", "question was not answered", "cancelled by user", "sign-in was cancelled", "login was cancelled"];

/** Failures worth a single automatic retry. Nothing about credentials or
 *  keys, so a wrong password is not sent twice, and nothing the user decided. */
export function isTransientConnectError(e: unknown): boolean {
  const raw = typeof e === "object" && e && "message" in e ? String((e as { message: unknown }).message) : String(e);
  let lower = unwrapRaw(raw).toLowerCase();
  if (DECIDED.some((d) => lower.includes(d))) return false;
  // A VPN in Auto mode: the direct try before it always times out away from
  // the office. How the VPN failed is what counts.
  const vpn = lower.indexOf("and tunnel failed:");
  if (vpn >= 0) lower = lower.slice(vpn);
  return (
    lower.includes("no such host") ||
    lower.includes("connection refused") ||
    lower.includes("i/o timeout") ||
    lower.includes("connection reset by peer") ||
    lower.includes("network is unreachable") ||
    lower.includes("temporary failure in name resolution") ||
    lower.includes("context deadline exceeded")
  );
}

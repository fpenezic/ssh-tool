import { describe, it, expect } from "vitest";
import { errMsg, explain, isTransientConnectError, unwrapRaw } from "./connectErrors";

// Wails v3 rejects an IPC call with an Error whose .message is itself a
// JSON envelope: {"message":"...","cause":{},"kind":"RuntimeError"}. Any
// catch site that reads e.message directly puts that raw JSON on screen -
// which is exactly what the copy-password hint did on a key-auth host.
describe("errMsg", () => {
  const envelope = JSON.stringify({
    message: '"opkssh" authenticates with an opkssh certificate, so there is no password to copy',
    cause: {},
    kind: "RuntimeError",
  });

  it("peels the Go message out of an Error carrying the envelope", () => {
    expect(errMsg(new Error(envelope))).toBe(
      '"opkssh" authenticates with an opkssh certificate, so there is no password to copy',
    );
  });

  it("peels a bare envelope string", () => {
    expect(errMsg(envelope)).toBe(
      '"opkssh" authenticates with an opkssh certificate, so there is no password to copy',
    );
  });

  it("never leaks the envelope's own keys to the UI", () => {
    const out = errMsg(new Error(envelope));
    expect(out).not.toContain("RuntimeError");
    expect(out).not.toContain('"kind"');
    expect(out).not.toContain('"cause"');
  });

  it("passes a plain error through unchanged", () => {
    expect(errMsg(new Error("connection refused"))).toBe("connection refused");
    expect(errMsg("connection refused")).toBe("connection refused");
  });

  it("leaves a message that merely starts with a quote alone", () => {
    // Our own messages open with a quoted credential name. That must not
    // be mistaken for JSON and mangled.
    const msg = '"prod key" authenticates with an SSH key, so there is no password to copy';
    expect(errMsg(new Error(msg))).toBe(msg);
  });

  it("survives malformed JSON rather than throwing", () => {
    expect(errMsg('{"message":"truncated')).toBe('{"message":"truncated');
  });

  it("handles null / undefined", () => {
    expect(errMsg(null)).toBe("Unknown error");
    expect(errMsg(undefined)).toBe("Unknown error");
  });
});

describe("unwrapRaw", () => {
  it("peels the envelope for the substring rules downstream", () => {
    const raw = JSON.stringify({ message: "dial tcp: i/o timeout", cause: {}, kind: "RuntimeError" });
    expect(unwrapRaw(raw)).toBe("dial tcp: i/o timeout");
  });
});

describe("explain: stalled key exchange", () => {
  const raw = 'target app.example.com: ssh handshake: key exchange stalled after the server answered (1043 bytes received, nothing more in 20s) - likely an MTU problem on the path. Lower the MTU of network profile "corp" (MTU = 1280 in its WireGuard config), then restart the tunnel.';

  it("names MTU and carries the backend's advice, not the generic timeout", () => {
    const f = explain(raw);
    expect(f.summary).toContain("MTU");
    expect(f.summary).toContain("target host");
    expect(f.hint).toContain('network profile "corp"');
  });
});

describe("explain: the user's own cancel", () => {
  it("is not a handshake failure", () => {
    expect(explain("target app.example.com: ssh handshake: ssh: handshake failed: host key rejected by user").summary).toContain("Cancelled");
    expect(explain("shared bastion: jump edge 1: cancelled by user").summary).toContain("Cancelled");
  });
  it("names a jump host behind the shared-bastion prefix, spaces included", () => {
    expect(explain("shared bastion: jump edge 1: dial: connection refused").summary).toBe("Connection refused at jump host (edge 1)");
  });
});

describe("explain: a silent VPN", () => {
  it("names the VPN, not the jump host behind it", () => {
    const f = explain('jump edge.example.com: dial: VPN "office VPN" did not answer (0 B received): lookup edge.example.com: i/o timeout');
    expect(f.summary).toBe("VPN office VPN did not answer (0 B received)");
    expect(f.hint).toContain("Jump host (edge.example.com) was not contacted");
  });
});

it("does not call a login that hangs an unreachable host", () => {
  expect(explain("target a: ssh handshake: authentication took longer than 1m30s: i/o timeout").summary).toContain("Signing in did not finish");
});

it("says that a jump host did not get to the server behind it", () => {
  const e = explain("target app1.example.com: dial through jump: ssh: rejected: connect failed (Name or service not known)");
  expect(e.summary).toContain("The jump host could not reach the server");
  expect(explain("target a: dial through jump: ssh: rejected: connect failed (Connection refused)").summary).toContain("Connection refused");
});

it("names a jump host that went silent, and the session under a database", () => {
  expect(explain("jump edge.example.com: the open connection to the jump host does not answer (waited 11s)").summary).toBe("The jump host stopped answering at jump host (edge.example.com)");
  const gone = explain("the SSH connection this goes through was lost, try again to connect anew (unexpected EOF)");
  expect(gone.summary).toBe("The SSH connection this goes through was lost");
  expect(gone.hint).toContain("Try again");
});

describe("a dead bastion behind a VPN that works", () => {
  const raw = (what: string) => `shared bastion: jump prod-bastion: dial: through VPN "office VPN": connect tcp 192.0.2.10:22: ${what}`;
  it("names the bastion and leaves the VPN alone", () => {
    const f = explain(raw("no route to host"));
    expect(f.summary).toBe("No answer at jump host (prod-bastion)");
    expect(f.hint).toContain('The VPN "office VPN" works');
    expect(explain(raw("connection was refused")).summary).toBe("Connection refused at jump host (prod-bastion)");
    expect(explain(raw("i/o timeout")).hint).toContain('"office VPN" is up');
  });
  it("does not read the VPN's name as the error", () => {
    const f = explain('jump gw: dial: through VPN "no route to host": connect tcp 192.0.2.1:22: connection was refused');
    expect(f.summary).toBe("Connection refused at jump host (gw)");
    expect(f.hint).toContain('"no route to host" works');
  });
  it("asks about a VPN only when none carried it", () => {
    expect(explain("target web: dial: dial tcp 192.0.2.1:22: connect: no route to host").hint).toContain("needs a VPN");
    expect(explain('jump gw: dial: via tunnel "office": connect tcp 192.0.2.1:22: no route to host (direct dial failed too: i/o timeout)').hint).toContain('The VPN "office" works');
  });
  it("goes by what the VPN met, and does not make up an answer", () => {
    const both = 'jump gw: dial: via tunnel "office": connect tcp 192.0.2.1:22: connection was refused (direct dial failed too: dial tcp 192.0.2.1:22: connect: no route to host)';
    expect(explain(both).summary).toBe("Connection refused at jump host (gw)");
    const f = explain('jump gw: dial: through VPN "office": socks connect tcp 127.0.0.1:4->192.0.2.1:22: unknown error connection refused');
    expect(f.summary).toBe("No answer at jump host (gw)");
    expect(f.hint).not.toContain("answers");
    expect(explain('target web: dial: via tunnel "office": context deadline exceeded (direct dial failed too: i/o timeout)').hint).toContain("did not answer through it");
  });

  it("names a VPN that is not connected without a word", () => {
    const hand = explain('target host db.example.com: dial: VPN "office" connects only by hand');
    expect(hand.summary).toBe("VPN office is not connected");
    const no = explain('target host db.example.com: dial: VPN "office" was not connected: you chose Not now');
    expect(no.summary).toBe("Cancelled: VPN office was not connected");
  });
});

describe("isTransientConnectError", () => {
  const auto = (vpn: string) => `target db1: dial: direct dial failed (dial tcp 10.0.0.1:0->10.0.0.2:22: i/o timeout) and tunnel failed: ${vpn}`;
  it("retries a network failure once", () => {
    expect(isTransientConnectError("dial tcp 10.0.0.2:22: i/o timeout")).toBe(true);
    expect(isTransientConnectError(new Error(auto("dial tcp 192.0.2.1:443: connection refused")))).toBe(true);
  });
  it("does not ask again after an answer", () => {
    expect(isTransientConnectError(auto('VPN "office" was not connected: you chose Not now'))).toBe(false);
    expect(isTransientConnectError(auto('VPN "office" connects only by hand'))).toBe(false);
    expect(isTransientConnectError(auto('VPN "office" was not connected: the question was not answered'))).toBe(false);
  });
  it("looks at how the VPN failed, not at the direct try before it", () => {
    expect(isTransientConnectError(auto("login refused: wrong password"))).toBe(false);
  });
});

it("a jump host whose name nobody knows is named itself", () => {
  const f = explain("jump prod-bastion: dial: lookup prod-bastion.example.com: no such host");
  expect(f.summary).toBe("The name of the jump host prod-bastion could not be resolved");
  expect(explain('jump gw: dial: through VPN "office": lookup gw.example.com: no such host').summary).toBe("The name of the jump host gw could not be resolved");
  expect(explain("shared bastion: jump gw: dial: dial tcp: lookup gw.example.com on 127.0.0.53:53: no such host").summary).toBe("The name of the jump host gw could not be resolved");
  // The VPN server's name, not the jump host's.
  expect(explain('jump gw: dial: network profile: peer 1 endpoint "vpn.example.com:51820": lookup vpn.example.com: no such host').summary).toBe("Hostname could not be resolved at jump host (gw)");
  expect(explain("target app1.example.com: dial: lookup app1.example.com: no such host").summary).toBe("Hostname could not be resolved at target host (app1.example.com)");
});

import { describe, it, expect } from "vitest";
import { vpnDownText, vpnSilent } from "./networkProfiles.svelte";

describe("vpnSilent", () => {
  it("is a running WireGuard nobody answered, or one that stopped answering", () => {
    expect(vpnSilent("wireguard", { running: true })).toBe(true);
    expect(vpnSilent("wireguard", { running: true, last_handshake: 5 })).toBe(false);
    expect(vpnSilent("wireguard", { running: true, last_handshake: 5, silent: true })).toBe(true);
    expect(vpnSilent("wireguard", { running: false, last_handshake: 5, silent: true })).toBe(false);
    expect(vpnSilent("openconnect", { running: true })).toBe(false);
  });
});

it("says what a VPN that is down waits for", () => {
  expect(vpnDownText({})).toContain("first connection");
  expect(vpnDownText({ on_demand: "ask" })).toContain("Asks");
  expect(vpnDownText({ on_demand: "manual" })).toContain("Connect");
});

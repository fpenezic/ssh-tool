import { describe, it, expect } from "vitest";
import { BECOME_OWN, becomeInheritedFrom, encodeBecomeAuth, encodeBecomeMethod, saveBecome } from "./becomeForm";

describe("becomeForm", () => {
  it("round-trips inherit, off and an own password", () => {
    for (const stored of [{}, { become_user: "" }, { become_user: "app", become_method: "su", become_auth_ref: "" }]) {
      const out: Record<string, string | undefined> = {};
      saveBecome(out, {
        becomeUser: stored.become_user ?? "",
        becomeMethod: encodeBecomeMethod(stored),
        becomeAuthRef: encodeBecomeAuth(stored),
      });
      expect(JSON.parse(JSON.stringify(out))).toEqual(stored);
    }
    expect(encodeBecomeAuth({ become_auth_ref: "" })).toBe(BECOME_OWN);
  });

  it("takes the nearest value of each field", () => {
    expect(becomeInheritedFrom([
      { name: "conn", settings: { become_user: null, become_method: "su" } },
      { name: "folder", settings: { become_user: "", become_method: "sudo" } },
      { name: "top", settings: { become_user: "app" } },
    ])).toEqual({ user: "", method: "su", from: "folder" });
  });
});

import { describe, expect, it } from "vitest";
import { canSignOut, signInText } from "./vpnSignIn";

const at = (u: number) => `T${u}`;

describe("browser sign-in of a VPN profile", () => {
  it("says what this computer's state is", () => {
    expect(signInText({ signed_in: false, expired: false, expires: 0 }, at)).toMatch(/^Not signed in on this computer/);
    expect(signInText({ signed_in: true, expired: false, expires: 5 }, at)).toBe("Signed in on this computer until T5");
    expect(signInText({ signed_in: true, expired: false, expires: 0 }, at)).toBe("Signed in on this computer");
    expect(signInText({ signed_in: false, expired: true, expires: 5 }, at)).toMatch(/^Ended T5\. Connect/);
    expect(signInText({ signed_in: false, expired: true, expires: 0 }, at)).toMatch(/^Ended\. Connect/);
  });
  it("offers a sign-out only where there is a sign-in", () => {
    expect(canSignOut({ signed_in: false, expired: false, expires: 0 })).toBe(false);
    expect(canSignOut({ signed_in: true, expired: false, expires: 0 })).toBe(true);
    expect(canSignOut({ signed_in: false, expired: true, expires: 1 })).toBe(true);
  });
});

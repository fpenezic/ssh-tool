import { describe, expect, it } from "vitest";
import { browseHost, withPortPlaceholder } from "./forwardBookmarks";

describe("withPortPlaceholder", () => {
  it("replaces the port of the host part only", () => {
    expect(withPortPlaceholder("http://127.0.0.1:49152/x/:49152?p=:49152", "127.0.0.1", 49152)).toBe("http://127.0.0.1:{port}/x/:49152?p=:49152");
    expect(withPortPlaceholder("http://[::1]:49152/admin", "::1", 49152)).toBe("http://[::1]:{port}/admin");
    expect(withPortPlaceholder("http://127.0.0.1:8080/49152", "", 49152)).toBe("http://127.0.0.1:8080/49152");
    expect(withPortPlaceholder("http://[0:0:0:0:0:0:0:1]:49152/", "::1", 49152)).toBe("http://[0:0:0:0:0:0:0:1]:{port}/");
    expect(withPortPlaceholder("http://localhost:49152/", "", 49152)).toBe("http://localhost:{port}/");
    expect(withPortPlaceholder("http://example.com:49152/", "127.0.0.1", 49152)).toBe("http://example.com:49152/");
  });
});

describe("browseHost", () => {
  it("gives an address a browser can open", () => {
    expect(["", "0.0.0.0", "::", "::1", "[::1]", "example.com"].map(browseHost)).toEqual(["127.0.0.1", "127.0.0.1", "[::1]", "[::1]", "[::1]", "example.com"]);
  });
});

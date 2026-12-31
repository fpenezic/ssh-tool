import { describe, it, expect } from "vitest";
import { fillSnippet, snippetVars } from "./snippetVars";

describe("fillSnippet", () => {
  it("puts values in and leaves the shell's own alone", () => {
    expect(fillSnippet("journalctl -u ${svc} --since ${since:-1h} $HOME ${x:-y}", { svc: "nginx", since: "-2h" }))
      .toBe("journalctl -u nginx --since -2h $HOME ${x:-y}");
    expect(fillSnippet("echo ${a} ${a}", { a: "$&" })).toBe("echo $& $&");
    expect(fillSnippet("echo ${toString}", {})).toBe("echo ${toString}");
  });
  it("takes the default the snippet names", () => {
    expect(snippetVars("tail -f ${path:/var/log/syslog}")).toEqual([{ name: "path", def: "/var/log/syslog" }]);
  });
});

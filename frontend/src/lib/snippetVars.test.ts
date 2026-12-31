import { describe, it, expect } from "vitest";
import { fillSnippet, snippetVars, valuesToAsk } from "./snippetVars";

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

describe("valuesToAsk", () => {
  const names = (b: string) => valuesToAsk(b).map((v) => v.name);
  it("asks for the snippet's own", () => {
    expect(names("journalctl -u ${svc} --since ${since:-1h}")).toEqual(["svc", "since"]);
    expect(names("cat ${log-file}")).toEqual(["log-file"]);
  });
  it("leaves the shell's alone", () => {
    expect(names("for i in 1 2 3; do echo ${i}; done")).toEqual([]);
    expect(names("n=5; tail -${n} x")).toEqual([]);
    expect(names("while read -r a b; do echo ${b}; done")).toEqual([]);
    expect(names("echo ${f%.log} ${#a[@]} ${a[0]} ${!x}")).toEqual([]);
  });
});

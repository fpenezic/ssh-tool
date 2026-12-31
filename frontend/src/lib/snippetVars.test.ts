import { describe, it, expect } from "vitest";
import { fillSnippet, LeftToShell, snippetVars, valuesToAsk } from "./snippetVars";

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
  it("gives a field to every plain placeholder", () => {
    expect(names("journalctl -u ${svc} --since \"${since:1 hour ago}\"")).toEqual(["svc", "since"]);
    expect(names("kubectl delete pod -l app=${app}; for i in 1 2; do echo ${i}; done")).toEqual(["app", "i"]);
    expect(names("systemctl restart ${service name} ${1st}")).toEqual(["service name", "1st"]);
  });
  it("leaves the shell's forms alone", () => {
    expect(names("N=${N:-5}; : ${M:=3} ${P:?no} ${Q:+x} ${f%.log} ${#a[@]} ${a[0]} ${!x} ${1} ${V+x} ${W=1}")).toEqual([]);
  });
});

describe("LeftToShell", () => {
  it("remembers an answer for its command, and forgets the oldest", () => {
    let kept = "";
    const store = { getItem: () => kept || null, setItem: (_: string, v: string) => { kept = v; } };
    new LeftToShell(store).add("echo ${i}", ["i"]);
    const l = new LeftToShell(store);
    expect(kept).not.toContain("echo");
    expect(l.has("echo ${i}", "i")).toBe(true);
    expect(l.has("echo ${i} x", "i")).toBe(false);
    expect(l.has("echo ${i}", "svc")).toBe(false);
    for (let n = 0; n < 200; n++) l.add(`c${n}`, ["x"]);
    expect(l.has("echo ${i}", "i")).toBe(false);
    expect(l.has("c199", "x")).toBe(true);
  });
  it("asks again when nothing can be read", () => {
    expect(new LeftToShell({ getItem: () => "{oops", setItem: () => { throw new Error("full"); } }).has("a", "b")).toBe(false);
  });
});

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
  it("asks when a word only looks like the shell's", () => {
    expect(names("kubectl delete pod -l app=${app}")).toEqual(["app"]);
    expect(names("docker run -e env=${env} x")).toEqual(["env"]);
    expect(names("dd if=${if} of=/dev/null")).toEqual(["if"]);
    expect(names("vault kv read ${path}")).toEqual(["path"]);
    expect(names("read ${path}")).toEqual(["path"]);
    expect(names("echo waiting for svc; systemctl status ${svc}")).toEqual(["svc"]);
    expect(names("app=${app}; deploy $app")).toEqual(["app"]);
    expect(names("systemctl restart ${service name}")).toEqual(["service name"]);
    expect(names("echo ${1st} ${ime\u010d}")).toEqual(["1st", "ime\u010d"]);
  });
  it("leaves the shell's alone", () => {
    expect(names("for i in 1 2 3; do echo ${i}; done")).toEqual([]);
    expect(names("n=5; tail -${n} x")).toEqual([]);
    expect(names("while read -r a b; do echo ${b}; done")).toEqual([]);
    expect(names("export n=5\necho ${n}")).toEqual([]);
    expect(names("cat x | while IFS= read -r line; do echo ${line}; done")).toEqual([]);
    expect(names("if true; then v=1; fi; echo ${v} ${1}")).toEqual([]);
    expect(names("echo ${f%.log} ${#a[@]} ${a[0]} ${!x}")).toEqual([]);
  });
});

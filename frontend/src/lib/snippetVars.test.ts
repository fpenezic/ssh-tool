import { describe, it, expect } from "vitest";
import { fillSnippet, snippetVars, valuesToAsk } from "./snippetVars";

describe("fillSnippet", () => {
  it("puts values in and leaves the shell's own alone", () => {
    expect(fillSnippet("journalctl -u ${svc} --since ${since:1h} $HOME ${x:-y}", { svc: "nginx", since: "-2h" }))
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
  it("asks for one that is a shell form elsewhere, and fills only the plain one", () => {
    const b = "echo ${svc:-none}; systemctl restart ${svc}";
    expect(names(b)).toEqual(["svc"]);
    expect(fillSnippet(b, { svc: "nginx" })).toBe("echo ${svc:-none}; systemctl restart nginx");
  });
  it("takes h:0:7 for a part of h where h has a placeholder of its own", () => {
    expect(fillSnippet("n=${n:abcdef}; echo ${n:0:3}", { n: "abcdef" })).toBe("n=abcdef; echo ${n:0:3}");
    expect(valuesToAsk("echo ${h:0:7}; git checkout ${h:main}")).toEqual([{ name: "h", def: "main" }]);
    expect(fillSnippet("echo ${h:0:7}; git checkout ${h:main}", { h: "dev" })).toBe("echo ${h:0:7}; git checkout dev");
    expect(fillSnippet("docker run -p ${ports:8080:80} x", { ports: "8080:80" })).toBe("docker run -p 8080:80 x");
  });
  it("leaves the shell's forms alone", () => {
    expect(names("echo ${s: -3} ${t:-3:1}")).toEqual([]);
    // Either a part of h or a default: a field, with nothing in it.
    expect(valuesToAsk("docker run -p ${ports:8080:80} x ${h:0:7}")).toEqual([{ name: "ports", def: "" }, { name: "h", def: "" }]);
    expect(names("tail -n ${n:20} x")).toEqual(["n"]);
    expect(names("N=${N:-5}; : ${M:=3} ${P:?no} ${Q:+x} ${f%.log} ${#a[@]} ${a[0]} ${!x} ${1} ${V+x} ${W=1}")).toEqual([]);
  });
});

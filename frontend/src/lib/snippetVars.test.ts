import { describe, it, expect } from "vitest";
import { fillSnippet, secretName, snippetVars, valuesToAsk } from "./snippetVars";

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
  it("has no default for a name with an N:N, which may be a part of a variable", () => {
    for (const b of ["echo ${h:0:7}; git checkout ${h:main}", "git checkout ${h:main}; echo ${h:0:7}", "h=$(git rev-parse HEAD); echo ${h:0:7} ${h:7}"]) {
      expect(valuesToAsk(b)).toEqual([{ name: "h", def: "" }]);
      expect(fillSnippet(b, {})).toBe(b);
    }
  });
  it("fills every placeholder of a name", () => {
    expect(fillSnippet("docker run -p ${ports:8080:80} x; echo ${ports}", { ports: "8080:80" })).toBe("docker run -p 8080:80 x; echo 8080:80");
  });
  it("leaves the shell's forms alone", () => {
    expect(names("echo ${s: -3} ${t:-3:1}")).toEqual([]);
    // Either a part of h or a default: a field, with nothing in it.
    expect(valuesToAsk("docker run -p ${ports:8080:80} x ${h:0:7}")).toEqual([{ name: "ports", def: "" }, { name: "h", def: "" }]);
    expect(names("tail -n ${n:20} x")).toEqual(["n"]);
    expect(names("N=${N:-5}; : ${M:=3} ${P:?no} ${Q:+x} ${f%.log} ${#a[@]} ${a[0]} ${!x} ${1} ${V+x} ${W=1}")).toEqual([]);
  });
});

it("a name that says secret is one", () => {
  for (const n of ["password", "db_pw", "dbPw", "dbpw", "dbpw2", "githubpat_prod", "azurepat", "pincode", "dbpw_prod", "jwt", "userpin", "PINCode", "OTPCode", "psk", "PIN", "otp", "api-key", "cred", "auth", "dbPin", "pinCode", "userOtp", "githubPat", "pwRoot"]) expect(secretName(n), n).toBe(true);
  for (const n of ["host", "path", "pinned", "service", "n"]) expect(secretName(n), n).toBe(false);
});

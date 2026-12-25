// "Check connection": goes the way to a connection with what is saved, step by
// step, and says where it stops (ConnectionCheckModal, App.ConnectionCheck).

import type { CheckStep } from "./api";
import { askOpen, openTarget } from "./askOpen";

class ConnectionCheckStore {
  connId = $state<string | null>(null);

  async open(id: string) {
    // It signs in there, like opening it does.
    if (await askOpen([id])) this.connId = id;
  }
}
export const connectionCheck = new ConnectionCheckStore();

/** The name behind a checked id, saved or "dyn:<entry>". */
export const checkedName = (id: string) => openTarget(id)?.name ?? "connection";

/** The one sentence over the steps. */
export function checkSummary(steps: CheckStep[]): { tone: "ok" | "warn" | "err"; text: string } | null {
  const at = steps.find((s) => s.state === "failed" || s.state === "reached" || s.state === "more");
  if (!at && steps.at(-1)?.state === "open") return { tone: "ok", text: "The screen's port answers. Its password is not tried here." };
  if (!at) return steps.length > 0 && steps.at(-1)!.state === "ok" ? { tone: "ok", text: "Everything on the way works, and the saved login is accepted." } : null;
  if (at.state === "reached") {
    return { tone: "warn", text: `${at.name} answers. No login is saved for it, so it is asked for when you connect.` };
  }
  if (at.state === "more") {
    return { tone: "warn", text: `${at.name} asks for more than is saved, such as a one-time code. You are asked for it when you connect.` };
  }
  return { tone: "err", text: `It stops at ${at.kind === "network" ? `the VPN ${at.name}` : at.name}.` };
}

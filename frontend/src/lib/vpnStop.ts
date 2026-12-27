import { api, type NetworkProfileInfo } from "./api";
import { showConfirm } from "./confirmModal.svelte.ts";

/** Before a VPN that is up is disconnected or paused: says what that cuts,
 *  and asks. Nothing goes through it: true at once. */
export async function askVpnStop(np: NetworkProfileInfo, pause = false): Promise<boolean> {
  if (!np.status.running) return true;
  // It cannot say what is cut: no reason to refuse the Disconnect.
  const users = await api.networkProfileUsers(np.id).catch(() => []) ?? [];
  if (!users.length) return true;
  const shown = users.slice(0, 12);
  if (users.length > shown.length) shown.push(`and ${users.length - shown.length} more`);
  const after = pause
    ? "Until you resume it, what goes through this VPN connects directly."
    : "None of it brings the VPN back on its own. It connects again when you open something through it, or press Connect.";
  return showConfirm({
    title: `${pause ? "Pause" : "Disconnect"} ${np.name}?`,
    message: `This goes through it and is cut:\n\n${shown.join("\n")}\n\n${after}`,
    okLabel: pause ? "Pause" : "Disconnect",
    danger: true,
  });
}

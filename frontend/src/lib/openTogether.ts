// Opening many connections is one action for the user, though they connect one
// after the other: a Not now to "Connect VPN?" is about all of them. The backend
// takes what connects meanwhile as begun when this did.
import { api } from "./api";

// Returns what to call when they are all through.
export async function beginTogether(): Promise<() => void> {
  const told = await api.openTogether(true).then(() => true, () => false);
  return () => {
    if (told) api.openTogether(false).catch(() => {});
  };
}

export async function openTogether<T>(run: () => Promise<T>): Promise<T> {
  const done = await beginTogether();
  try {
    return await run();
  } finally {
    done();
  }
}

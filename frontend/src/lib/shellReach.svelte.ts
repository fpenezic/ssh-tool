// Changes of Settings > Shells > Connections in the local shell, for what shows
// a name that depends on it: how many, and what it was set to.
export const shellSshSetting = $state({ changes: 0, on: null as boolean | null });

// The local shells that say this exists (LocalShellOffer), by session.
export const shellOffers = $state<Record<string, true>>({});

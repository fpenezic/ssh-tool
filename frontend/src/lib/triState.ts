// A setting that is on, off or inherited: the editor holds it as a string
// ("", "on", "off"), the store as an optional boolean.

export type TriValue = "" | "on" | "off";

export function encodeBool(v: boolean | undefined | null): TriValue {
  if (v === true) return "on";
  if (v === false) return "off";
  return "";
}

export function decodeBool(s: string): boolean | undefined {
  if (s === "on") return true;
  if (s === "off") return false;
  return undefined;
}

export const triOptions: { value: TriValue; label: string }[] = [
  { value: "", label: "Inherit" },
  { value: "on", label: "On" },
  { value: "off", label: "Off" },
];

/** What "Inherit" amounts to here, and where it comes from. */
export function triInheritedHint(inherited: boolean, from?: string): string {
  return `${from ? `inherited from ${from}` : "default"}: ${inherited ? "On" : "Off"}`;
}

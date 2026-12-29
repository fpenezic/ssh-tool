// A custom field called like one of the item's own (Password, TOTP, ...) comes
// from the backend as "custom:<name>"; that is what a credential saves.
export function bitwardenFieldLabel(field: string): string {
  return field.startsWith("custom:") ? `${field.slice("custom:".length)} (custom field)` : field;
}

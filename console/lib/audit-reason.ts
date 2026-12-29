/**
 * What an audit entry says beside its action, or null when there is nothing.
 *
 * In a file with no imports for the reason lib/wire.ts gives. `detail` is
 * whatever was stored with the entry, so nothing about its shape is assumed.
 */
export function auditReason(detail: unknown): string | null {
  if (typeof detail !== "object" || detail === null) return null;
  const why = (detail as Record<string, unknown>).earlierAccountLeft;
  return typeof why === "string" && why !== "" ? `New account: ${why}` : null;
}

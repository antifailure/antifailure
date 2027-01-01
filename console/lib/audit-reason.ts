/**
 * What an audit entry says beside its action, or null when there is nothing.
 *
 * In a file with no imports for the reason lib/wire.ts gives. `detail` is
 * whatever was stored with the entry, so nothing about its shape is assumed.
 */
export function auditReason(detail: unknown, origin?: string, action?: string): string | null {
  if (origin === "admin") {
    if (action === "impersonation.ended") return "Antifailure support ended the session.";
    if (action === "impersonation.started") {
      const reason = detail && typeof detail === "object" && "reason" in detail ? detail.reason : null;
      const notice = "Antifailure support signed in as this user.";
      return typeof reason === "string" && reason.trim() ? `${notice} Reason: ${reason}` : notice;
    }
  }
  if (typeof detail !== "object" || detail === null) return null;
  const why = (detail as Record<string, unknown>).earlierAccountLeft;
  return typeof why === "string" && why !== "" ? `New account: ${why}` : null;
}

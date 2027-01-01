/**
 * What an audit entry says beside its action, or null when there is nothing.
 *
 * In a file with no imports for the reason lib/wire.ts gives. `detail` is
 * whatever was stored with the entry, so nothing about its shape is assumed.
 */
export function auditReason(detail: unknown, origin?: string, action?: string, targetId?: string | null): string | null {
  if (origin === "admin" && (action === "impersonation.started" || action === "impersonation.ended")) {
    const fields = detail && typeof detail === "object" ? detail as Record<string, unknown> : {};
    const login = typeof fields.githubLogin === "string" ? fields.githubLogin.trim() : "";
    const account = login || targetId || "this user";
    if (action === "impersonation.ended") {
      return `Antifailure support signed out of ${account}’s account. Changes made during the session remain.`;
    }
    const notice = `Antifailure support signed in as ${account}.`;
    const reason = fields.reason;
    return typeof reason === "string" && reason.trim() ? `${notice} Reason: ${reason}` : notice;
  }
  if (typeof detail !== "object" || detail === null) return null;
  const why = (detail as Record<string, unknown>).earlierAccountLeft;
  return typeof why === "string" && why !== "" ? `New account: ${why}` : null;
}

export function scheduledSupportEnd(entry: { origin: string; action: string; detail: unknown }): string | null {
  if (entry.origin !== "admin" || entry.action !== "impersonation.started") return null;
  const detail = entry.detail;
  if (!detail || typeof detail !== "object" || !("endsAt" in detail)) return null;
  const end = detail.endsAt;
  return typeof end === "string" && Number.isFinite(Date.parse(end)) ? end : null;
}

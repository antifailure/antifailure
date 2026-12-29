import { randomBytes } from 'node:crypto'
import { sql } from 'drizzle-orm'
import { appendAudit, type Pool } from '@antifailure/db'
import type { Clock } from '../clock.ts'
import { decideSignIn } from '../extensions.ts'
import { ROLES, type Role } from '../permissions.ts'
import { csrfTokenFor, hashToken, IDLE_TIMEOUT_MS, type IssuedSession, type ResolvedSession } from './session.ts'

const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i

// Company sign-in, a recovery code and an operator vouch for one organization. They are not
// told where else the person belongs.
const bound = new Set(['sso', 'recovery', 'impersonation'])

export async function organizationsFor(pool: Pool, session: ResolvedSession) {
  const only = session.impersonation || bound.has(session.method ?? '')
  return pool.withoutTenant(async (db) => {
    const rows = await db.execute<{ id: string; name: string; slug: string; role: Role }>(sql`
      SELECT o.id, o.name, o.slug, m.role
      FROM members m JOIN organizations o ON o.id = m.org_id
      WHERE m.user_id = ${session.userId}
        ${only ? sql`AND m.org_id = ${session.orgId}` : sql``}
      ORDER BY o.name, o.slug`)
    return rows.flatMap((row) => {
      if (!row || typeof row !== 'object') return []
      const { id, name, slug, role } = row
      if (typeof id !== 'string' || !uuid.test(id) || typeof name !== 'string' || !name.trim() ||
          typeof slug !== 'string' || !slug.trim() || !ROLES.includes(role)) return []
      return [{ id, name, slug, role, current: id === session.orgId }]
    })
  }, { signinUserId: session.userId })
}

type Rotation =
  | { orgId: string; issued: IssuedSession }
  | { status: 400 | 401 | 403 | 404 | 503; error: string }

export async function openOrganization(
  pool: Pool,
  clock: Clock,
  session: ResolvedSession,
  requested: unknown,
): Promise<Rotation> {
  if (typeof requested !== 'string' || !uuid.test(requested)) {
    return { status: 400, error: 'Send an organization ID.' }
  }
  const orgId = requested.toLowerCase()
  const { userId, method } = session
  const missing = { status: 404, error: 'Organization not found.' } as const
  const stale = { status: 401, error: 'Sign in again to open this organization.' } as const

  // A policy may use the same pool. Release the connection before calling it.
  const member = await pool.withoutTenant(async (db) => {
    const rows = await db.execute(sql`
      SELECT 1 FROM members WHERE org_id = ${orgId} AND user_id = ${userId}`)
    return rows.length > 0
  }, { signinUserId: userId })
  if (!member) return missing
  if (session.impersonation) {
    return { status: 403, error: 'End impersonation before changing organizations.' }
  }
  if (method !== 'github' && method !== 'email_link') {
    return { status: 403, error: 'Sign in again to open another organization.' }
  }
  try {
    const decision = await decideSignIn({ orgId, userId, method }, 'switch')
    if (decision.orgId !== orgId) {
      return { status: 403, error: 'Use company sign-in to open this organization.' }
    }
  } catch {
    return { status: 503, error: 'Could not check the sign-in policy. Try again.' }
  }

  // Lock in removal order. A removal queued behind us revokes the new row.
  return pool.withTenant({ orgId, userId }, async (db): Promise<Rotation> => {
    const membership = await db.execute(sql`
      SELECT 1 FROM members WHERE org_id = ${orgId} AND user_id = ${userId} FOR UPDATE`)
    if (!membership.length) return missing
    // created_at survives every rotation, so it still says when the person signed in.
    const [locked] = await db.execute<{ ended: boolean }>(sql`
      SELECT s.created_at <= coalesce(m.sessions_revoked_at, '-infinity') AS ended
      FROM sessions s JOIN members m ON m.user_id = s.user_id AND m.org_id = ${orgId}
      WHERE s.id = ${session.sessionId} AND s.user_id = ${userId} FOR UPDATE OF s`)
    if (!locked) return stale
    if (locked.ended) {
      return { status: 403, error: 'An admin signed you out of this organization. Sign in again to open it.' }
    }

    const now = clock.now()
    const token = randomBytes(32).toString('base64url')
    // The actor owns both rows. Only the request that consumes the old one can issue a cookie.
    const rows = await db.execute<{ expires_at: Date | string }>(sql`
      WITH previous AS (
        DELETE FROM sessions
        WHERE id = ${session.sessionId} AND user_id = ${userId}
          AND sign_in_method = ${method} AND impersonation_audit_seq IS NULL
          AND revoked_at IS NULL AND expires_at > ${now.toISOString()}
          AND last_seen_at >= ${new Date(now.getTime() - IDLE_TIMEOUT_MS).toISOString()}
          AND EXISTS (SELECT 1 FROM users WHERE id = ${userId} AND suspended_at IS NULL)
        RETURNING user_id, sign_in_method, ip, user_agent, created_at, expires_at
      )
      INSERT INTO sessions (token_hash, user_id, org_id, sign_in_method, ip, user_agent,
                            created_at, last_seen_at, expires_at)
      SELECT ${hashToken(token)}, user_id, ${orgId}, sign_in_method, ip, user_agent,
             created_at, ${now.toISOString()}, expires_at FROM previous
      RETURNING expires_at`)
    if (!rows[0]) return stale
    await appendAudit(db, {
      orgId, actorUserId: userId, actorLabel: session.label || userId,
      action: 'organization.opened', targetType: 'organization', targetId: orgId,
      origin: 'web', detail: { method }, occurredAt: now,
    })
    const expiresAt = new Date(rows[0].expires_at)
    if (!Number.isFinite(expiresAt.getTime())) throw new Error('Invalid session expiry.')
    return { orgId, issued: { token, csrfToken: csrfTokenFor(token), expiresAt } }
  })
}

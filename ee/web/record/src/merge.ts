// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

import {
  recheckCommit, republishCurrent, resolveEntitlements, type Clock, type Context, type ExtensionRoute,
  type LifecycleDeps, type MergeRule, type Pushers, type RouteCaller,
} from '@antifailure/api'
import { appendAudit, sql, type Db, type Pool } from '@antifailure/db'
import { countsFor, uuid } from './changes.ts'

const roles = ['member', 'admin', 'owner'] as const
type Reviewer = typeof roles[number]

function reviewer(value: unknown): value is Reviewer {
  return roles.some(role => role === value)
}

async function ruleFor(db: Db, orgId: string) {
  const [row] = await db.execute(sql`
    SELECT enabled, required_role FROM merge_rules WHERE org_id = ${orgId}`)
  if (!row) return { enabled: false, requiredRole: 'admin' as const }
  if (typeof row.enabled !== 'boolean' || !reviewer(row.required_role)) throw new Error('Invalid approval rule')
  return { enabled: row.enabled, requiredRole: row.required_role }
}

async function entitled(db: Db, orgId: string, now: Date) {
  const [org] = await db.execute(sql`SELECT plan FROM organizations WHERE id = ${orgId}`)
  if (typeof org?.plan !== 'string') throw new Error('Missing organization plan')
  return (await resolveEntitlements(db, now, { orgId, plan: org.plan })).boolean('merge_rule')
}

async function approved(
  db: Db, orgId: string, id: string, headSha: string, attempt: number, baseRef: string, role: Reviewer,
) {
  const rows = await db.execute(sql`
    SELECT 1 FROM change_approvals a WHERE a.org_id = ${orgId} AND a.pull_request_id = ${id}
      AND a.head_sha = ${headSha} AND a.attempt = ${attempt} AND a.base_ref = ${baseRef}
      AND ${countsFor(sql`${role}`)}`)
  return rows.length > 0
}

export function mergeRuleFor(clock: Clock, licensed: () => boolean): MergeRule {
  return async (db, { orgId, pullRequestId, headSha, attempt }) => {
    if (!licensed()) return null
    const rule = await ruleFor(db, orgId)
    if (!rule.enabled || !await entitled(db, orgId, clock.now())) return null
    const [waiting] = await db.execute<{ id: string; number: number }>(sql`
      SELECT p.id, p.number FROM pull_requests current_pr
      JOIN pull_requests p ON p.repository_id = current_pr.repository_id AND p.org_id = current_pr.org_id
      LEFT JOIN pr_generations g ON g.pull_request_id = p.id AND g.head_sha = p.head_sha AND g.org_id = p.org_id
      WHERE current_pr.id = ${pullRequestId} AND current_pr.org_id = ${orgId}
        -- This one needs its own approval in every state: a draft or an older
        -- commit that turned green would still be green when it can be merged.
        AND (p.id = current_pr.id OR (p.head_sha = ${headSha} AND p.state = 'open' AND NOT p.draft))
        AND NOT EXISTS (
          SELECT 1 FROM change_approvals a WHERE a.org_id = p.org_id AND a.pull_request_id = p.id
            AND a.head_sha = ${headSha} AND a.base_ref = p.base_ref
            AND a.attempt = CASE WHEN p.id = current_pr.id THEN ${attempt} ELSE g.attempt END
            AND ${countsFor(sql`${rule.requiredRole}`)})
      ORDER BY (p.id = current_pr.id) DESC, p.number LIMIT 1`)
    return waiting ? { role: rule.requiredRole, pullRequest: waiting.id === pullRequestId ? null : waiting.number } : 'approved'
  }
}

const changedCommit = 'The commit changed. Open the latest record.'
const changedTarget = 'The target branch changed. Open the latest record.'
const unavailable = 'GitHub could not be asked who wrote this change. Try again.'

type Approval = { headSha: string; baseRef: string; attempt: number }
type RequestFacts = {
  headSha: string
  baseRef: string
  attempt: unknown
  authorId: number | null
  pushers: Pushers
}

// quiet: the record has nothing to tell a reader about approving.
type Refusal = { status: 403 | 404 | 409; reason: string; quiet?: true }
type Decision = Refusal | Approval

export async function decision(
  db: Db, orgId: string, userId: string, id: string, requested?: RequestFacts,
): Promise<Decision> {
  // A push replaces the head. A re-run replaces the attempt in a different row.
  const [pr] = await db.execute(sql`
    SELECT head_sha, base_ref, author_github_id::text, head_pusher_github_id::text,
           array_to_json(pusher_github_ids::text[]) AS pushers, state
    FROM pull_requests WHERE id = ${id} AND org_id = ${orgId}
    ${requested ? sql`FOR UPDATE` : sql``}`)
  if (!pr) return { status: 404, reason: 'This change could not be found.' }
  const headSha = pr.head_sha
  if (pr.state !== 'open') return { status: 409, reason: 'This pull request is closed.', quiet: true }
  if (typeof headSha !== 'string' || (requested && requested.headSha !== headSha)) {
    return { status: 409, reason: changedCommit }
  }
  const baseRef = pr.base_ref
  if (typeof baseRef !== 'string' || !baseRef || (requested && requested.baseRef !== baseRef)) {
    return { status: 409, reason: changedTarget }
  }
  const [run] = await db.execute(sql`
    SELECT state, attempt FROM pr_generations WHERE pull_request_id = ${id} AND head_sha = ${headSha}
      AND org_id = ${orgId} ${requested ? sql`FOR UPDATE` : sql``}`)
  const attempt = Number(run?.attempt)
  if (requested?.attempt !== undefined && requested.attempt !== attempt) {
    return { status: 409, reason: 'The check ran again. Review the latest attempt.' }
  }
  const rule = await ruleFor(db, orgId)
  if (!rule.enabled) return { status: 409, reason: 'Approval before merge is off.', quiet: true }
  if (run?.state !== 'passed' || !Number.isSafeInteger(attempt) || attempt < 1) {
    return { status: 409, reason: 'Approval is available once the checks pass.' }
  }
  if (await approved(db, orgId, id, headSha, attempt, baseRef, rule.requiredRole)) {
    return { status: 409, reason: 'This attempt already has approval.', quiet: true }
  }
  const authors = [pr.author_github_id, requested?.authorId?.toString()]
  const newest = [pr.head_pusher_github_id, requested?.pushers.head?.toString()]
  // A later push, by a person or a bot, never takes an earlier pusher off this list.
  const pushers = [...newest, ...Array.isArray(pr.pushers) ? pr.pushers : [], ...(requested?.pushers.all ?? []).map(String)]
  if (requested && !authors.some(Boolean)) {
    return { status: 409, reason: 'The author is unknown. Approval must wait until GitHub identifies the author.' }
  }
  if (requested && !newest.some(Boolean)) {
    return { status: 409, reason: 'GitHub does not say who pushed this commit. Push once more, then approve.' }
  }
  const [actor] = await db.execute(sql`
    SELECT m.role, u.github_id::text FROM members m JOIN users u ON u.id = m.user_id
    WHERE m.org_id = ${orgId} AND m.user_id = ${userId} AND u.suspended_at IS NULL
    ${requested ? sql`FOR SHARE OF m, u` : sql``}`)
  if (!actor?.github_id) return { status: 403, reason: 'A GitHub login is required to approve.' }
  if (authors.includes(actor.github_id)) {
    return { status: 403, reason: 'Another person must approve your pull request.' }
  }
  if (pushers.includes(actor.github_id)) {
    return { status: 403, reason: 'You pushed to this pull request, so another person must approve it.' }
  }
  if (!reviewer(actor.role) || roles.indexOf(actor.role) < roles.indexOf(rule.requiredRole)) {
    const who = rule.requiredRole === 'owner' ? 'an owner'
      : rule.requiredRole === 'admin' ? 'an admin or owner' : 'a member, admin or owner'
    return { status: 403, reason: `Approval requires ${who}.` }
  }
  return { headSha, attempt, baseRef }
}

type Options = { pool: Pool; clock: Clock; log?: (line: string) => void }

export function mergeRoutes(options: Options): ExtensionRoute[] {
  return (['GET', 'PUT', 'POST'] as const).map<ExtensionRoute>(method => ({
    method, path: method === 'POST' ? '/enterprise/changes/:id/approve' : '/enterprise/merge-rule',
    permission: method === 'POST' ? 'environments.view' : 'organization.settings',
    limit: { key: 'ip', rate: 2, burst: 10, reason: 'Allow a reviewer to read and confirm an approval.' },
    handler: async (c, caller, lifecycle) => {
      try {
        return await handle(c, options, caller, lifecycle)
      } catch {
        options.log?.('Could not process the merge approval request.')
        return refused(c, 500, 'Could not read or save the approval. Refresh and try again.')
      }
    },
  }))
}

function refused(c: Context, status: 400 | 402 | 403 | 404 | 409 | 500, detail: string) {
  return c.json({ error: detail, detail }, status)
}

async function reviewFacts(
  c: Context, pool: Pool, caller: RouteCaller, lifecycle: LifecycleDeps | null, input: Record<string, unknown>,
) {
  const id = c.req.param('id')
  const { headSha, baseRef, attempt, note } = input
  if (!id || !uuid.test(id) || typeof headSha !== 'string' || !headSha || headSha.includes('\0')
    || typeof baseRef !== 'string' || !baseRef.trim() || baseRef.includes('\0')
    || (attempt !== undefined && (!Number.isSafeInteger(attempt) || Number(attempt) < 1))) {
    return refused(c, 400, 'Choose a commit, attempt and target branch from the change record.')
  }
  if (note != null && (typeof note !== 'string' || note.includes('\0') || [...note].length > 500)) {
    return refused(c, 400, 'Use up to 500 characters for the note.')
  }
  if (!lifecycle) return refused(c, 409, unavailable)
  const { orgId, userId } = caller
  const [pr] = await pool.withTenant({ orgId, userId }, db => db.execute<{
    installation_id: string | null; account_login: string | null; repository_id: string; full_name: string
    number: number; head_ref: string; head_repository: string; head_sha: string
  }>(sql`
    SELECT i.installation_id, i.account_login, p.repository_id, r.full_name, p.number,
           p.head_ref, p.head_repository, p.head_sha
    FROM pull_requests p JOIN repositories r ON r.id = p.repository_id AND r.org_id = p.org_id
    LEFT JOIN github_installations i ON i.org_id = p.org_id AND i.suspended_at IS NULL
      AND lower(i.account_login) = lower(split_part(r.full_name, '/', 1))
    WHERE p.id = ${id} AND p.org_id = ${orgId} ORDER BY i.created_at LIMIT 1`))
  if (!pr) return refused(c, 404, 'This change could not be found.')
  if (!pr.installation_id || !pr.account_login) return refused(c, 409, unavailable)
  if (pr.head_sha !== headSha) return refused(c, 409, changedCommit)
  const installation = Number(pr.installation_id)
  try {
    const now = await lifecycle.api.pullRequestNow(installation, pr.full_name, pr.number)
    if (!now) return refused(c, 409, unavailable)
    if (now.head.sha !== headSha) return refused(c, 409, changedCommit)
    if (now.base.ref !== baseRef) return refused(c, 409, changedTarget)
    const pushers = await lifecycle.api.pushers(
      installation, pr.head_repository, pr.head_ref, headSha, now.createdAt ?? null)
    return { id, note, login: pr.account_login, repositoryId: pr.repository_id,
      facts: { headSha, baseRef, attempt, authorId: now.authorId ?? null, pushers } }
  } catch {
    return refused(c, 409, unavailable)
  }
}

async function handle(c: Context, { pool, clock }: Options, caller: RouteCaller, lifecycle: LifecycleDeps | null) {
  const { orgId, userId, label } = caller
  const write = c.req.method !== 'GET'
  if (write && caller.impersonating) {
    return refused(c, 403, 'Sign in with your own account to change approvals.')
  }
  const raw: unknown = write ? await c.req.json().catch(() => null) : {}
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return refused(c, 400, 'Send a JSON object.')
  const input = raw as Record<string, unknown>
  const review = c.req.method === 'POST' ? await reviewFacts(c, pool, caller, lifecycle, input) : null
  if (review instanceof Response) return review
  const now = clock.now()
  const actor = { orgId, actorUserId: userId, actorLabel: label, origin: 'web' as const, occurredAt: now }
  const result = await pool.withTenant({ orgId, userId }, async db => {
    // Serialize even the first save, when there is no settings row to lock.
    if (write) await db.execute(sql`SELECT id FROM organizations WHERE id = ${orgId}
      ${review ? sql`FOR SHARE` : sql`FOR UPDATE`}`)
    const access = await entitled(db, orgId, now)
    if (!write) return c.json({ entitled: access, ...await ruleFor(db, orgId) })
    if (!access) return refused(c, 402, 'Approval before merge needs Team or Enterprise.')
    if (review) {
      const { id, note, facts } = review
      const answer = await decision(db, orgId, userId, id, facts)
      if ('reason' in answer) return refused(c, answer.status, answer.reason)
      const { headSha, attempt, baseRef } = answer
      await db.execute(sql`
        INSERT INTO change_approvals (org_id, pull_request_id, head_sha, attempt, base_ref, approved_by, label, approved_at, note)
        VALUES (${orgId}, ${id}, ${headSha}, ${attempt}, ${baseRef}, ${userId}, ${label}, ${now.toISOString()}, ${note ?? null})`)
      await appendAudit(db, { ...actor, action: 'changes.approved', targetType: 'pull_request',
        targetId: id, detail: { headSha, attempt, baseRef } })
      return { ids: [id], target: answer, body: { approved: true, ...answer } }
    }

    const before = await ruleFor(db, orgId)
    const { enabled } = input
    const requiredRole = input.requiredRole === undefined && enabled === false ? before.requiredRole : input.requiredRole
    if (typeof enabled !== 'boolean' || !reviewer(requiredRole)) {
      return refused(c, 400, 'Choose off, member, admin or owner.')
    }
    // Whoever may change the settings may not approve for a higher role by
    // switching that role's rule off first.
    const [self] = await db.execute(sql`
      SELECT role::text AS role FROM members WHERE org_id = ${orgId} AND user_id = ${userId} FOR SHARE`)
    const rank = (role: unknown) => roles.findIndex(one => one === role)
    if (before.enabled && rank(self?.role) < rank(before.requiredRole)
      && (!enabled || rank(requiredRole) < rank(before.requiredRole))) {
      return refused(c, 403, `Only an ${before.requiredRole} can lower this rule or turn it off.`)
    }
    const after = { enabled, requiredRole }
    await db.execute(sql`
      INSERT INTO merge_rules (org_id, enabled, required_role, updated_by, updated_at)
      VALUES (${orgId}, ${enabled}, ${requiredRole}, ${userId}, ${now.toISOString()})
      ON CONFLICT (org_id) DO UPDATE SET enabled = excluded.enabled, required_role = excluded.required_role,
        updated_by = excluded.updated_by, updated_at = excluded.updated_at`)
    await appendAudit(db, { ...actor, action: 'merge_rule.updated', targetType: 'organization',
      targetId: orgId, detail: { before, after } })
    // A stricter rule can end an approval that turned a check green.
    const affected = await db.execute<{ id: string }>(sql`
      SELECT p.id FROM pull_requests p JOIN pr_generations g ON g.pull_request_id = p.id AND g.head_sha = p.head_sha
      WHERE p.state = 'open' AND g.state = 'passed' AND ${enabled
        ? sql`NOT p.draft AND EXISTS (SELECT 1 FROM change_approvals a WHERE a.pull_request_id = p.id
            AND a.head_sha = p.head_sha AND a.attempt = g.attempt AND a.base_ref = p.base_ref)`
        : sql`g.approval_hold IS NOT NULL`}`)
    return { ids: affected.map(row => row.id), target: enabled ? 'recheck' as const : 'held' as const, body: { entitled: true, ...after } }
  })
  if (result instanceof Response) return result
  let pending = 0
  for (const id of result.ids) {
    if (!lifecycle || !await republishCurrent(lifecycle, orgId, id, result.target).catch(() => false)) pending++
  }
  if (review && lifecycle) {
    pending += await recheckCommit(lifecycle, review.login, review.repositoryId, review.facts.headSha, review.id)
      .catch(() => 1)
  }
  return c.json({ ...result.body, pending })
}

// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

import {
  DEFAULT_PLAN, permits, resolveEntitlements,
  type Clock, type Context, type Extension, type ExtensionRoute, type RouteCaller, type LifecycleDeps,
} from '@antifailure/api'
import { appendAudit, type Pool } from '@antifailure/db'
import { decision, mergeRoutes, reviewFacts } from './merge.ts'
import { csv, filters, page, preview, record, uuid } from './changes.ts'

export { mergeRuleFor } from './merge.ts'

interface Options {
  pool: Pool
  clock: Clock
  log?: (line: string) => void
}

type View = 'list' | 'record' | 'json' | 'csv'

export function recordExtension(options: Options): Extension {
  function route(path: string, view: View): ExtensionRoute {
    return {
      method: 'GET', path: '/enterprise/changes' + path,
      permission: view === 'csv' || view === 'json' ? 'data.export' : 'environments.view',
      limit: {
        key: 'ip', rate: view === 'csv' ? 0.5 : 4, burst: view === 'csv' ? 5 : 25,
        reason: 'Allow a person to page through changes and limit repeated downloads of the history.',
      },
      handler: async (c, caller, lifecycle) => {
        try {
          return await handle(c, options, view, caller, lifecycle)
        } catch {
          options.log?.(`Could not read change records for the ${view} request.`)
          return refused(c, 500, 'Could not read the change records. Try again.')
        }
      },
    }
  }
  return { name: 'record', routes: [
    ...mergeRoutes(options),
    route('', 'list'), route('/export.csv', 'csv'), route('/:id/export', 'json'), route('/:id', 'record'),
  ] }
}

function refused(c: Context, status: 400 | 402 | 404 | 500, detail: string) {
  return c.json({ error: detail, detail }, status)
}

async function handle(c: Context, { pool, clock }: Options, view: View, caller: RouteCaller, lifecycle: LifecycleDeps | null) {
  const { orgId, role, userId, label, plan } = caller
  const canExport = await permits({ orgId, role, userId, permission: 'data.export' })
  const now = clock.now()
  const result = await pool.withTenant({ orgId, userId }, async (db) => {
    const access = await resolveEntitlements(db, now, { orgId, plan: plan ?? DEFAULT_PLAN })
    if (!access.boolean('change_record')) {
      // The default Free preview is independent of a grant to require approvals.
      if (view === 'list' && access.plan === 'free' && access.get('change_record')?.source === 'plan') {
        return c.json(await preview(db))
      }
      if (access.boolean('merge_rule')) {
        const id = c.req.param('id')
        if (view === 'record' && !caller.impersonating && id && uuid.test(id)) {
          const review = await decision(db, orgId, userId, id)
          if (!('reason' in review)) return review
        }
        return refused(c, 402, 'Change history and exports are unavailable.')
      }
      return refused(c, 402, 'Change history and exports need the Team or Enterprise plan.')
    }

    async function audit(id: string | null, rows: number, truncated: boolean) {
      await appendAudit(db, {
        orgId, actorUserId: userId, actorLabel: label, origin: 'web', occurredAt: now,
        action: 'changes.exported', targetType: id ? 'pull_request' : 'organization',
        targetId: id ?? orgId, detail: { format: view, rows, truncated },
      })
    }

    if (view === 'list' || view === 'csv') {
      const query = c.req.query()
      if (view === 'csv') {
        delete query.cursor
        delete query.limit
      }
      const filter = filters(query)
      if (typeof filter === 'string') return refused(c, 400, filter)
      if (view === 'list') return c.json({ entitled: true, canExport, ...await page(db, filter) })

      const { rows, next } = await page(db, filter, 10_000)
      const truncated = next !== null
      await audit(null, rows.length, truncated)
      c.header('X-Antifailure-Truncated', String(truncated))
      c.header('Content-Disposition', 'attachment; filename="changes.csv"')
      c.header('Content-Type', 'text/csv; charset=utf-8')
      return c.body(csv(rows))
    }

    const id = c.req.param('id')
    if (!id || !uuid.test(id)) return refused(c, 400, 'Use the change ID from the list.')
    const change = await record(db, id)
    if (!change) return refused(c, 404, 'This change could not be found.')
    if (view === 'record') {
      if (caller.impersonating) {
        return c.json({ ...change, canExport, review: { reason: 'Sign in with your own account to approve.' } })
      }
      const answer = access.boolean('merge_rule')
        ? await decision(db, orgId, userId, id)
        : { reason: '', quiet: true }
      return c.json({ ...change, canExport, review: 'reason' in answer
        ? { reason: answer.quiet ? '' : answer.reason } : answer })
    }

    await audit(id, 1, false)
    c.header('Content-Disposition', `attachment; filename="change-${id}.json"`)
    return c.json({ version: 1, exportedAt: now.toISOString(), exportedBy: { userId, label }, ...change })
  })
  if (result instanceof Response) return result

  // Check live pushers outside the transaction, then recheck eligibility for this exact attempt.
  const unavailable = () => refused(c, 402, 'This change is not available for approval.')
  const review = await reviewFacts(c, pool, caller, lifecycle, result)
  if (review instanceof Response) return unavailable()
  const { id, facts, repository, number } = review
  return pool.withTenant({ orgId, userId }, async db => {
    const access = await resolveEntitlements(db, clock.now(), { orgId, plan: plan ?? DEFAULT_PLAN })
    if (!access.boolean('merge_rule')) return unavailable()
    const answer = await decision(db, orgId, userId, id, facts)
    if ('reason' in answer) return unavailable()
    return c.json({ approvalOnly: { id, repository, number, ...answer } })
  })
}

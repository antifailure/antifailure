// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

import { sql, type Db } from '@antifailure/db'

export const uuid = /^[\da-f]{8}-(?:[\da-f]{4}-){3}[\da-f]{12}$/i
const results = ['queued', 'running', 'passed', 'failed', 'blocked', 'unverified', 'cancelled']

function date(value: string): boolean {
  if (!/^(?!0000)\d{4}-\d\d-\d\d(?:T(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d{1,6})?Z)?$/.test(value)) return false
  const day = value.slice(0, 10)
  return Number.isFinite(Date.parse(day)) && new Date(day).toISOString().startsWith(day)
}

export function filters(query: Record<string, string>) {
  const { q = '', repository, state, result, from, to, limit = '25', cursor } = query
  if (Object.values(query).some((v) => v.length > 300 || v.includes('\0'))) {
    return 'Use at most 300 characters per filter and leave out null characters.'
  }
  if (!/^(?:[1-9]\d?|100)$/.test(limit)) return 'Choose a page size from 1 to 100.'
  if (state && !['open', 'closed', 'merged'].includes(state)) return 'Choose open, closed or merged.'
  if (result && !results.includes(result)) return 'Choose a result from the list.'
  if ((from && !date(from)) || (to && !date(to))) return 'Use a date like 2026-03-15 or a UTC timestamp.'
  if (from && to && Date.parse(from) > Date.parse(to) + (to.length === 10 ? 86399999 : 0)) {
    return 'The start must come before the end.'
  }

  const clauses = [sql`true`]
  if (q.trim()) {
    const term = q.trim()
    const literal = term.replace(/[!%_]/g, '!$&')
    const like = '%' + literal + '%'
    clauses.push(/^#\d+$/.test(term)
      ? sql`p.number::text = ${term.slice(1)}`
      : sql`(p.title ILIKE ${like} ESCAPE '!' OR p.head_ref ILIKE ${like} ESCAPE '!'
          OR p.author_login ILIKE ${like} ESCAPE '!' OR p.head_sha ILIKE ${literal + '%'} ESCAPE '!'
          OR EXISTS (SELECT 1 FROM pr_generations prior WHERE prior.pull_request_id = p.id
            AND prior.head_sha ILIKE ${literal + '%'} ESCAPE '!'))`)
  }
  if (repository) clauses.push(sql`lower(r.full_name) = lower(${repository})`)
  if (state) clauses.push(sql`p.state = ${state}`)
  if (result) clauses.push(sql`g.state = ${result}::pr_generation_state`)
  if (from) clauses.push(sql`p.updated_at >= ${from.length === 10 ? from + 'T00:00:00Z' : from}::timestamptz`)
  if (to) clauses.push(to.length === 10
    ? sql`p.updated_at < ${to + 'T00:00:00Z'}::timestamptz + interval '24 hours'`
    : sql`p.updated_at <= ${to}::timestamptz`)
  if (cursor !== undefined) {
    const [stamp, id, extra] = cursor.split(',')
    if (!stamp || !date(stamp) || stamp.length !== 27 || !id || !uuid.test(id) || extra !== undefined) {
      return 'That page marker is invalid. Start again at the first page.'
    }
    clauses.push(sql`(p.updated_at, p.id) < (${stamp}::timestamptz, ${id}::uuid)`)
  }
  return { where: sql.join(clauses, sql` AND `), limit: Number(limit) }
}

const tables = sql`
  FROM pull_requests p JOIN repositories r ON r.id = p.repository_id AND r.org_id = p.org_id
  LEFT JOIN pr_generations g ON g.pull_request_id = p.id AND g.head_sha = p.head_sha AND g.org_id = p.org_id`

/**
 * Whether approval `a` counts for a rule that asks for this role: the person is
 * still independent, is not suspended, and has the role now.
 */
export const countsFor = (role: ReturnType<typeof sql>) => sql`EXISTS (
  SELECT 1 FROM members m JOIN users u ON u.id = m.user_id
  JOIN pull_requests reviewed ON reviewed.org_id = a.org_id AND reviewed.id = a.pull_request_id
  WHERE m.org_id = a.org_id AND m.user_id = a.approved_by AND u.suspended_at IS NULL
    AND u.github_id IS NOT NULL AND u.github_id IS DISTINCT FROM reviewed.author_github_id
    AND u.github_id IS DISTINCT FROM reviewed.head_pusher_github_id
    AND NOT coalesce(u.github_id = ANY(reviewed.pusher_github_ids), false)
    AND array_position(ARRAY['member','admin','owner'], m.role::text)
      >= array_position(ARRAY['member','admin','owner'], ${role}::text))`

// Keep PostgreSQL's microseconds until the next page. A JS Date would skip close neighbours.
const summary = sql`
  p.id, r.full_name AS repository, p.number, p.title, p.author_login AS author, p.state,
  g.attempt, CASE WHEN g.state = 'passed' THEN g.approval_hold END AS "approvalHold",
  coalesce((SELECT jsonb_agg(jsonb_build_object(
    'headSha', a.head_sha, 'baseRef', a.base_ref, 'attempt', a.attempt, 'approvedBy', a.approved_by,
    'counts', p.state <> 'open' OR ${countsFor(sql`coalesce(
      (SELECT required_role FROM merge_rules WHERE org_id = p.org_id AND enabled), 'member')`)},
    'label', a.label, 'approvedAt', a.approved_at, 'note', a.note)
    ORDER BY a.approved_at DESC, a.head_sha, a.attempt DESC, a.base_ref)
    FROM change_approvals a WHERE a.pull_request_id = p.id AND a.org_id = p.org_id), '[]'::jsonb) AS approvals,
  p.head_ref AS branch, p.base_ref AS "baseRef", p.head_sha AS "headSha", g.state::text AS result,
  g.verdict #>> '{facts,answer}' AS answer,
  CASE WHEN jsonb_typeof(g.verdict #> '{facts,broke}') = 'array'
    THEN jsonb_array_length(g.verdict #> '{facts,broke}') END AS broke,
  CASE WHEN jsonb_typeof(g.verdict #> '{facts,notChecked}') = 'array'
    THEN jsonb_array_length(g.verdict #> '{facts,notChecked}') END AS "notChecked",
  (g.verdict #>> '{facts,cut}') IS NOT DISTINCT FROM 'true' AS cut,
  (SELECT count(*)::int FROM pr_generations prior WHERE prior.pull_request_id = p.id AND prior.org_id = p.org_id
    AND prior.head_sha <> p.head_sha AND prior.state = 'failed') AS "failedEarlier",
  to_char(p.opened_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"') AS "openedAt",
  to_char(p.closed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"') AS "closedAt",
  to_char(p.merged_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"') AS "mergedAt", p.merged_by AS "mergedBy",
  to_char(p.updated_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"') AS "updatedAt"`

type Summary = Record<string, unknown> & { id: string; updatedAt: string }

export async function page(db: Db, filter: Exclude<ReturnType<typeof filters>, string>, limit = filter.limit) {
  const rows = await db.execute<Summary>(sql`
    SELECT ${summary} ${tables} WHERE ${filter.where}
    ORDER BY p.updated_at DESC, p.id DESC LIMIT ${limit + 1}`)
  const last = rows[limit - 1]
  return {
    rows: rows.slice(0, limit),
    next: rows.length > limit && last ? `${last.updatedAt},${last.id}` : null,
  }
}

function object(value: unknown): Record<string, unknown> | null {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : null
}

function readFacts(value: unknown) {
  const facts = object(value)
  if (!facts) return null
  let cut = facts.cut === true || !object(facts.data)
  function entries(list: unknown, key: string) {
    const rows = Array.isArray(list) ? list.filter((v) => typeof object(v)?.[key] === 'string') : []
    if (!Array.isArray(list) || rows.length !== list.length) cut = true
    return rows
  }
  return {
    answer: facts.answer ?? null, data: object(facts.data) ?? {},
    ran: entries(facts.ran, 'name'), broke: entries(facts.broke, 'title'),
    older: entries(facts.older, 'title'),
    notChecked: entries(facts.notChecked, 'what'), cut,
  }
}

// The free preview shows the newest change that has a result, before one still waiting.
const finished = sql`(g.finished_at IS NOT NULL)`

export async function record(db: Db, id: string | null) {
  const [pr] = await db.execute<Summary>(sql`
    SELECT ${summary}, p.base_ref AS "baseBranch", p.head_repository AS "headRepository",
      p.from_fork AS "fromFork", p.draft, p.created_at AS "createdAt",
      p.approved_by, p.approved_sha, p.approved_at
    ${tables} ${id ? sql`WHERE p.id = ${id}::uuid` : sql``}
    ORDER BY ${finished} DESC, p.updated_at DESC, p.id DESC LIMIT 1`)
  if (!pr) return null
  const { approved_by, approved_sha, approved_at, ...pullRequest } = pr
  const generations = await db.execute(sql`
    SELECT head_sha AS "headSha", state::text AS state, detail, attempt,
      queued_at AS "queuedAt", started_at AS "startedAt", finished_at AS "finishedAt",
      updated_at AS "updatedAt", reported_by AS "reportedBy", verdict
    FROM pr_generations WHERE pull_request_id = ${pr.id}::uuid
    ORDER BY queued_at DESC, id DESC`)
  const commits = generations.flatMap(({ verdict, ...row }) => {
    if (typeof row.headSha !== 'string') return []
    const report = object(verdict)
    const facts = readFacts(report?.facts)
    const markdown = !facts && typeof report?.markdown === 'string' ? report.markdown : null
    return [{ ...row, attempt: Number(row.attempt), facts, markdown }]
  })
  return { pullRequest, commits, approval: approved_sha ? { approved_by, approved_sha, approved_at } : null }
}

export async function preview(db: Db) {
  const [counts] = await db.execute(sql`
    SELECT count(*) FILTER (WHERE ${finished}) AS total, count(*) FILTER (WHERE g.state = 'failed') AS broke ${tables}`)
  return { entitled: false, total: Number(counts?.total ?? 0), broke: Number(counts?.broke ?? 0),
    latest: await record(db, null) }
}

const columns = [
  'id', 'repository', 'number', 'title', 'author', 'branch', 'state', 'headSha', 'result',
  'answer', 'broke', 'notChecked', 'cut', 'failedEarlier', 'openedAt', 'closedAt', 'mergedAt', 'mergedBy', 'updatedAt', 'approvedBy', 'approvedAt', 'waitingForApproval', 'baseRef',
]

function cell(value: unknown) {
  const raw = value instanceof Date ? value.toISOString() : String(value ?? '')
  const safe = /^[=+@\-\t\r\n]/.test(raw) ? "'" + raw : raw
  return '"' + safe.replaceAll('"', '""') + '"'
}

/** The approval of the commit on the row that still counts. The JSON export has every one. */
function withApproval(row: Summary): Record<string, unknown> {
  const approvals = Array.isArray(row.approvals) ? row.approvals as Record<string, unknown>[] : []
  const now = approvals.find((a) => a.counts === true && a.headSha === row.headSha
    && a.attempt === row.attempt && a.baseRef === row.baseRef)
  return { ...row, approvedBy: now?.label, approvedAt: now?.approvedAt, waitingForApproval: row.approvalHold != null }
}

export function csv(rows: Summary[]) {
  return [columns.join(','), ...rows.map((row) => columns.map((key) => cell(withApproval(row)[key])).join(','))].join('\r\n') + '\r\n'
}

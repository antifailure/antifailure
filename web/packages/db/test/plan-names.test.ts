// Migration 0059 on the rows it is for, run by the kind of owner a managed Postgres
// has: one that owns the table and cannot bypass its row policies. As a superuser the
// same file passes with the policy left on, so that would prove nothing.

import { test, describe, before, after } from 'node:test'
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import postgres from 'postgres'
import { migrate, migrationsDir } from '../src/migrate.ts'
import { adminUrl, available } from './harness.ts'

const id = randomUUID().replace(/-/g, '').slice(0, 12)
const database = `af_plan_names_${id}`
const owner = `af_plan_owner_${id}`

describe('the plan names saved before the form refused them', { skip: (await available()) ? false : 'no Postgres at AF_TEST_DATABASE_URL' }, () => {
  let server: postgres.Sql
  let sql: postgres.Sql

  before(async () => {
    server = postgres(adminUrl, { max: 1, onnotice: () => {} })
    await server.unsafe(`CREATE DATABASE ${database}`)
    const url = new URL(adminUrl)
    url.pathname = `/${database}`
    sql = postgres(url.toString(), { max: 1, onnotice: () => {} })
    await migrate(sql, { log: () => {} })
    await sql.unsafe(`CREATE ROLE ${owner} NOLOGIN NOBYPASSRLS;
      GRANT USAGE, CREATE ON SCHEMA public TO ${owner};
      ALTER TABLE organizations OWNER TO ${owner}`)
  })

  after(async () => {
    await sql?.end({ timeout: 5 })
    await server?.unsafe(`DROP DATABASE IF EXISTS ${database} WITH (FORCE)`)
    await server?.unsafe(`DROP ROLE IF EXISTS ${owner}`)
    await server?.end({ timeout: 5 })
  })

  test('only the spelling is corrected, and the row policy is back on afterwards', async () => {
    const saved: Record<string, string> = {
      Enterprise: 'enterprise', ' TEAM ': 'team', Free: 'free',
      enterprise: 'enterprise', team: 'team', free: 'free',
      'enterprise plan': 'enterprise plan', pro: 'pro',
    }
    for (const plan of Object.keys(saved)) {
      await sql`INSERT INTO organizations (slug, name, plan, updated_at)
        VALUES (${randomUUID()}, ${plan}, ${plan}, '2026-01-01')`
    }
    const body = await readFile(path.join(migrationsDir, '0059_the_plan_that_was_spelled_differently.sql'), 'utf8')
    await sql.unsafe(`SET ROLE ${owner}`)
    try { await sql.unsafe(body) } finally { await sql.unsafe('RESET ROLE') }

    const rows = await sql<{ name: string; plan: string; touched: boolean }[]>`
      SELECT name, plan, updated_at > '2026-01-02' AS touched FROM organizations`
    assert.deepEqual(Object.fromEntries(rows.map((r) => [r.name, r.plan])), saved)
    assert.deepEqual(rows.filter((r) => r.touched).map((r) => r.name).sort(), [' TEAM ', 'Enterprise', 'Free'])

    const [table] = await sql<{ on: boolean; forced: boolean }[]>`
      SELECT relrowsecurity AS on, relforcerowsecurity AS forced FROM pg_class WHERE oid = 'organizations'::regclass`
    assert.deepEqual({ ...table }, { on: true, forced: true })
  })
})

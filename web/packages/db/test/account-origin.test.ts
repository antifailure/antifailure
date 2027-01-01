// What migration 0058 does to accounts and directory entries that are there already.
//
// The rules it brings refuse two entries on one account and need to know who
// made each account. Neither was so before, and a migration that failed on such
// a row would stop every deploy, so this runs it over rows of that kind.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { cp, mkdtemp, readdir, rm } from 'node:fs/promises'
import { randomBytes, randomUUID } from 'node:crypto'
import { tmpdir } from 'node:os'
import path from 'node:path'
import postgres from 'postgres'
import { migrate, migrationsDir } from '../src/migrate.ts'
import { adminUrl, available } from './harness.ts'

const hasDatabase = await available()
const FILE = '0058_the_company_an_account_came_from.sql'

describe('accounts that were there before 0058', { skip: hasDatabase ? false : 'no Postgres at AF_TEST_DATABASE_URL' }, () => {
  const name = `af_origin_${randomUUID().slice(0, 8)}`
  let server: postgres.Sql
  let sql: postgres.Sql
  let dir: string
  const notices: string[] = []
  const org: Record<string, string> = {}
  const who: Record<string, string> = {}

  async function account(key: string, email: string, source = 'scim') {
    const [row] = await sql<{ id: string }[]>`
      INSERT INTO users (email, name, identity_source) VALUES (${email}, ${key}, ${source}) RETURNING id`
    who[key] = row!.id
  }
  const entry = (o: string, key: string, userName: string, extra: { active?: boolean; ref?: string; at?: string } = {}) => sql`
    INSERT INTO scim_resources (org_id, user_id, user_name, active, external_id, created_at)
    VALUES (${org[o]!}, ${who[key]!}, ${userName}, ${extra.active ?? true}, ${extra.ref ?? null}, ${extra.at ?? '2026-01-01'})`
  const member = (o: string, key: string, source: string) => sql`
    INSERT INTO members (org_id, user_id, role, source) VALUES (${org[o]!}, ${who[key]!}, 'member', ${source})`

  before(async () => {
    server = postgres(adminUrl, { max: 1, onnotice: () => {} })
    await server.unsafe(`CREATE DATABASE ${name}`)
    const url = new URL(adminUrl)
    url.pathname = `/${name}`
    sql = postgres(url.toString(), { max: 2, onnotice: (n) => notices.push(String(n.message)) })
    dir = await mkdtemp(path.join(tmpdir(), 'af-origin-'))
    for (const file of await readdir(migrationsDir)) {
      if (file.endsWith('.sql') && file < FILE) await cp(path.join(migrationsDir, file), path.join(dir, file))
    }
    await migrate(sql, { dir, log: () => {} })

    for (const o of ['one', 'two']) {
      const [row] = await sql<{ id: string }[]>`INSERT INTO organizations (slug, name) VALUES (${o}, ${o}) RETURNING id`
      org[o] = row!.id
      const [c] = await sql<{ id: string }[]>`
        INSERT INTO sso_connections (org_id, handle, kind, display_name)
        VALUES (${row!.id}, ${randomBytes(32).toString('base64url')}, 'saml', 'Test') RETURNING id`
      await sql`INSERT INTO sso_domains (org_id, connection_id, domain, verification_token, verified_at)
        VALUES (${row!.id}, ${c!.id}, ${`${o}.test`}, 'token', now())`
    }
    // Three entries on one account: the one with its address is the youngest and
    // the only inactive one, so neither age nor activity could pick it.
    await account('shared', 'shared@one.test')
    await entry('one', 'shared', 'older@one.test', { ref: 'a' })
    await entry('one', 'shared', 'newer@one.test', { ref: 'b', at: '2026-02-01' })
    await entry('one', 'shared', 'shared@one.test', { ref: 'c', at: '2026-03-01', active: false })
    await member('one', 'shared', 'scim')
    // No entry has the address: the active one keeps the account.
    await account('renamed', 'renamed@one.test')
    await entry('one', 'renamed', 'gone@one.test', { active: false })
    await entry('one', 'renamed', 'here@one.test', { at: '2026-02-01' })
    // One entry each in two organizations is no conflict.
    await account('both', 'both@two.test')
    await entry('one', 'both', 'both@two.test', { ref: 'one-ref' })
    await entry('two', 'both', 'both@two.test', { ref: 'two-ref' })
    await account('unclear', 'unclear@home.test')
    await member('one', 'unclear', 'sso')
    await member('two', 'unclear', 'scim')
    await account('single', 'single@home.test', 'sso')
    await member('two', 'single', 'sso')
    await account('invited', 'invited@home.test')
    await member('two', 'invited', 'invitation')
    await account('person', 'person@one.test', 'github')
    await entry('one', 'person', 'person@one.test', { ref: 'p' })
    await member('one', 'person', 'github')

    await account('deleted', 'deleted@one.test')
    await member('one', 'deleted', 'scim')
    await account('blank', 'blank@one.test')
    await entry('one', 'blank', 'blank@one.test', { ref: '  ' })
    await account('closed', 'closed@invalid')
    await entry('one', 'closed', 'closed@one.test', { ref: 'x' })
    await sql`UPDATE users SET closed_at = now() WHERE id = ${who.closed!}`

    // Links that are open or used while the migration runs.
    for (const [address, used] of [['shared@one.test', false], ['deleted@one.test', false], ['person@one.test', false],
      ['unclear@home.test', false], ['nobody@one.test', false], ['person@one.test', true]] as const) {
      await sql`INSERT INTO email_signin_tokens (token_hash, email, expires_at, consumed_at)
        VALUES (${randomBytes(32)}, ${address}, now() + interval '10 minutes', ${used ? new Date() : null})`
    }

    notices.length = 0
    await migrate(sql, { log: () => {} })
  })

  after(async () => {
    await sql?.end({ timeout: 5 })
    await server.unsafe(`DROP DATABASE IF EXISTS ${name} WITH (FORCE)`)
    await server.end({ timeout: 5 })
    await rm(dir, { recursive: true, force: true })
  })

  it('keeps every entry, and one of them on each account', async () => {
    const rows = await sql<{ user_name: string }[]>`
      SELECT user_name FROM scim_resources WHERE org_id = ${org.one!} AND user_id IS NOT NULL ORDER BY user_name`
    assert.deepEqual(rows.map((r) => r.user_name), ['blank@one.test', 'both@two.test', 'here@one.test', 'person@one.test', 'shared@one.test'])
    const [all] = await sql`SELECT count(*)::int AS n FROM scim_resources`
    assert.equal(all!.n, 10)
    assert.ok(notices.some((n) => /share an account with another entry: 3$/.test(n)), notices.join())
    const shared = await sql<{ user_name: string; name: string; person_ref: string | null }[]>`
      SELECT r.user_name, u.name, r.person_ref FROM scim_resources r JOIN users u ON u.id = r.shared_user_id ORDER BY 1`
    assert.deepEqual(shared.map((r) => ({ ...r })), [
      { user_name: 'gone@one.test', name: 'renamed', person_ref: null },
      { user_name: 'newer@one.test', name: 'shared', person_ref: 'b' },
      { user_name: 'older@one.test', name: 'shared', person_ref: 'a' },
    ])
    const [left] = await sql`SELECT count(*)::int AS n FROM members WHERE user_id = ${who.shared!}`
    assert.equal(left!.n, 1, 'nobody loses access')
  })

  it('names who made an account only where that is known', async () => {
    const rows = await sql<{ name: string; by: string | null }[]>`
      SELECT u.name, o.slug AS by
      FROM users u LEFT JOIN organizations o ON o.id = u.provisioned_by ORDER BY u.name`
    assert.deepEqual(rows.map((r) => ({ ...r })), [
      { name: 'blank', by: 'one' },
      { name: 'both', by: 'two' },
      { name: 'closed', by: null },
      { name: 'deleted', by: 'one' },
      { name: 'invited', by: null },
      { name: 'person', by: null },
      { name: 'renamed', by: 'one' },
      { name: 'shared', by: 'one' },
      { name: 'single', by: 'two' },
      { name: 'unclear', by: null },
    ])
  })

  it('ties each open link to the account its address opens now, if there is one', async () => {
    const rows = await sql<{ email: string; name: string | null }[]>`
      SELECT t.email, u.name FROM email_signin_tokens t LEFT JOIN users u ON u.id = t.account_id
      ORDER BY t.consumed_at IS NOT NULL, 1`
    assert.deepEqual(rows.map((r) => ({ ...r })), [
      { email: 'deleted@one.test', name: null },
      { email: 'nobody@one.test', name: null },
      { email: 'person@one.test', name: 'person' },
      { email: 'shared@one.test', name: null },
      { email: 'unclear@home.test', name: null },
      { email: 'person@one.test', name: null },
    ], 'the last one was used already')
  })

  it('records whom each directory has stood for, and says so when it is not known who that was', async () => {
    const rows = await sql<{ slug: string; name: string; ref: string | null }[]>`
      SELECT o.slug, u.name, a.person_ref AS ref FROM scim_accounts a
      JOIN users u ON u.id = a.user_id JOIN organizations o ON o.id = a.org_id ORDER BY 1, 2`
    assert.deepEqual(rows.map((r) => ({ ...r })), [
      { slug: 'one', name: 'blank', ref: null },
      { slug: 'one', name: 'both', ref: 'one-ref' },
      { slug: 'one', name: 'deleted', ref: null },
      { slug: 'one', name: 'person', ref: 'p' },
      { slug: 'one', name: 'renamed', ref: null },
      { slug: 'one', name: 'shared', ref: 'c' },
      { slug: 'two', name: 'both', ref: 'two-ref' },
    ])
  })
})

// The analytics contract, tested where it can actually fail.
//
// Three claims are made about this subsystem and each one is worthless unless a
// test has watched it hold under the case that breaks it:
//
//   the schema is CLOSED          an unknown name or field is refused and
//                                 counted, not stored and cleaned up later
//   the store is WRITE ONLY       the application role cannot read the stream
//                                 back, and gets an error rather than nothing
//   the answer is ORDER FREE      the same events in any order, duplicated, or
//                                 arriving before the organization exists,
//                                 produce the same facts
//
// The third is the one that needed the design to change. The activation
// milestone was an event until the ordering cases below showed two concurrent
// batches could both claim to be the first, so it became a column set with
// LEAST. Every ordering case here is written against that column.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { format } from 'node:util'
import { sql } from 'drizzle-orm'
import { available, seedOrg, startApi, TEST_ANALYTICS_SECRET, type ApiHarness, type Org } from './harness.ts'
import { ANALYTICS_EVENTS, applyPartitions } from '@antifailure/db'
import { CATALOG, EVENT_NAMES, validatePayload } from '../src/analytics/catalog.ts'
import { rollUp } from '../src/analytics/rollup.ts'
import { createAnalytics, surrogateSecretFrom } from '../src/analytics/record.ts'
import { catalogStatus, freshness, organizationFunnel, retention, series } from '../src/analytics/read.ts'
import { FakeClock } from '../src/clock.ts'

const hasDatabase = await available()

// ---------------------------------------------------------------------------
// The catalog, which needs no database at all. Deliberately its own describe so
// it runs on a machine with no Postgres: the closed schema is the property most
// worth being unable to skip.
// ---------------------------------------------------------------------------

describe('the analytics catalog is closed', () => {
  it('refuses a field it does not declare rather than dropping it', () => {
    const out = validatePayload('site.page_viewed', {
      route: 'home',
      source: 'search',
      // The exact shape of the leak this whole subsystem exists to prevent.
      repository: 'antifailure/antifailure',
    })
    assert.equal(out.ok, false)
    assert.equal(out.ok === false && out.problem.reason, 'unknown_field')
  })

  it('refuses a value outside the enum, so the vocabulary cannot grow at a producer', () => {
    const out = validatePayload('site.page_viewed', { route: 'home', source: 'https://news.example/post' })
    assert.equal(out.ok, false)
    assert.equal(out.ok === false && out.problem.reason, 'bad_value')
  })

  it('refuses a campaign id that is not one, because the pattern is the domain', () => {
    const bad = validatePayload('site.page_viewed', {
      route: 'home', source: 'campaign', campaign: 'utm_source=x&utm_medium=y',
    })
    assert.equal(bad.ok, false)
    const good = validatePayload('site.page_viewed', {
      route: 'home', source: 'campaign', campaign: 'launch-2026',
    })
    assert.equal(good.ok, true)
  })

  it('never puts a rejected value in the message, because a message reaches a log', () => {
    const secret = 'ghp_averyrealisticlookingsecret'
    const out = validatePayload('site.page_viewed', { route: secret })
    assert.equal(out.ok, false)
    assert.ok(
      out.ok === false && !out.problem.detail.includes(secret),
      `the rejection quoted the value it refused: ${out.ok === false ? out.problem.detail : ''}`,
    )
  })

  it('declares no free-text field anywhere, which is what makes the rest of this true', () => {
    // The property, not a list that happens to have the property today. A field
    // kind added later that accepts arbitrary strings fails here.
    const kinds = new Set<string>()
    for (const name of EVENT_NAMES) {
      for (const field of Object.values(CATALOG[name].payload)) kinds.add(field.kind)
    }
    assert.deepEqual(
      [...kinds].filter((k) => !['enum', 'id', 'count', 'boolean'].includes(k)),
      [],
      'a payload field kind exists that is not one of the four bounded ones',
    )
  })

  it('gives every event a named producer and a question it answers', () => {
    const missing = EVENT_NAMES.filter(
      (n) => CATALOG[n].producer.trim().length === 0 || CATALOG[n].answers.trim().length === 0,
    )
    assert.deepEqual(missing, [])
  })

  it('rolls up under dimensions that are fields it actually declares', () => {
    // A dimension naming a field the payload does not have would roll up as the
    // empty string forever, which renders as one unlabelled bar on a chart and
    // looks like data.
    const wrong: string[] = []
    for (const name of EVENT_NAMES) {
      for (const dim of CATALOG[name].dimensions) {
        if (!Object.hasOwn(CATALOG[name].payload, dim)) wrong.push(`${name}.${dim}`)
      }
    }
    assert.deepEqual(wrong, [])
  })

  it('refuses an event id with a control character before it reaches a statement', async () => {
    // The id is the one value in the row no catalog entry vets, and from the
    // site beacon it comes from outside. Postgres refuses a NUL in a text
    // value, so it is refused before the insert, as a rejection, and `failed`
    // stays the outcome that says the database or a producer is broken. A
    // rejection never touches the database, which is what the throwing handle
    // proves.
    const untouched = {
      transaction: async () => {
        throw new Error('record() opened a transaction for an event it should have refused')
      },
      execute: async () => {
        throw new Error('record() ran a statement for an event it should have refused')
      },
    }
    const counted: string[] = []
    const analytics = createAnalytics({
      secret: TEST_ANALYTICS_SECRET,
      clock: new FakeClock(),
      counters: {
        events: { inc: (labels) => { counted.push(labels.outcome ?? '') } },
        rejections: { inc: (labels) => { counted.push(labels.reason ?? '') } },
      },
    })

    // Both ends of the range, and the tab and line break a log splits on.
    for (const eventId of ['a\u0000b', 'tab\tseparated', 'line one\nline two', 'unit\u001fseparator', 'del\u007f']) {
      counted.length = 0
      const outcome = await analytics.record(untouched as never, {
        name: 'site.page_viewed',
        eventId,
        occurredAt: new Date('2026-06-30T00:00:00Z'),
        session: 'a-session-identifier',
        payload: { route: 'home', source: 'direct', entry: true },
      })
      assert.equal(outcome.status, 'rejected', `an id holding ${JSON.stringify(eventId)} was not refused`)
      assert.equal(outcome.status === 'rejected' && outcome.problem.reason, 'bad_envelope')
      assert.deepEqual(counted, ['bad_envelope', 'rejected'])
      // Never quotes the value, the rule every rejection here keeps: the id is
      // one nobody vetted, and the detail goes back to whoever called record().
      assert.ok(outcome.status === 'rejected' && !outcome.problem.detail.includes(eventId))
    }
  })

  it('still records the event ids producers send, and the printable characters beside the range', async () => {
    // The refusal is a class of character rather than a shape, so what the
    // site and the control plane actually send has to keep landing: the
    // beacon's 32 hex characters, a generated UUID, and the teardown id built
    // from an environment and an instant. A space and a tilde sit on either
    // side of the refused range, so a bound that slipped by one fails here.
    let inserts = 0
    const writes = {
      transaction: async (fn: (tx: unknown) => Promise<unknown>) =>
        fn({
          execute: async () => {
            inserts++
            return { count: 1 }
          },
        }),
      execute: async () => {
        throw new Error('record() ran the insert outside a nested transaction')
      },
    }
    const counted: string[] = []
    const analytics = createAnalytics({
      secret: TEST_ANALYTICS_SECRET,
      clock: new FakeClock(),
      counters: {
        events: { inc: (labels) => { counted.push(labels.outcome ?? '') } },
        rejections: { inc: (labels) => { counted.push(labels.reason ?? '') } },
      },
    })

    for (const eventId of [
      '0123456789abcdef0123456789abcdef',
      '6f1c2a9e-3b4d-4c5e-8f60-718293a4b5c6',
      'env-down:6f1c2a9e-3b4d-4c5e-8f60-718293a4b5c6:1782777600000',
      'a space',
      'tilde~',
    ]) {
      counted.length = 0
      inserts = 0
      const outcome = await analytics.record(writes as never, {
        name: 'site.page_viewed',
        eventId,
        occurredAt: new Date('2026-06-30T00:00:00Z'),
        session: 'a-session-identifier',
        payload: { route: 'home', source: 'direct', entry: true },
      })
      assert.equal(outcome.status, 'recorded', `an id holding ${JSON.stringify(eventId)} was refused`)
      assert.equal(inserts, 1)
      assert.deepEqual(counted, ['recorded'])
    }
  })

  it('refuses a surrogate secret of the wrong length rather than hashing with a short key', () => {
    assert.throws(() => surrogateSecretFrom('abc'), /64 hex characters/)
    assert.equal(surrogateSecretFrom(undefined), null)
    assert.equal(surrogateSecretFrom('aa'.repeat(32))?.length, 32)
  })

  it('opens a savepoint, so a failed insert cannot poison the caller transaction', async () => {
    // THE FAILURE THIS EXISTS FOR, which cost an afternoon. Postgres aborts the
    // whole transaction on the first failed statement, so catching the error
    // and returning is not recovering from it: every statement AFTER it fails
    // with 25P02, and the sign-in that analytics was not allowed to break
    // breaks one statement later with an error about something else entirely.
    //
    // Against a stub rather than a real database, and deliberately. The closed
    // schema makes every CHECK constraint on the table UNREACHABLE from a
    // caller, which is the design working: there is no payload the catalog
    // accepts that the database refuses. The savepoint therefore guards a bug
    // in record.ts or an operational failure, a revoked grant or a full disk,
    // and neither of those can be provoked from a test without a change that
    // is global to the database and would break whatever else is running.
    //
    // What this asserts is exactly what a stub can settle and what the removal
    // of the savepoint would change: that the insert runs inside a nested
    // transaction, and that a failure inside it comes back as an outcome
    // rather than as a throw.
    let openedNested = false
    const failing = {
      transaction: async (fn: (tx: unknown) => Promise<unknown>) => {
        openedNested = true
        return fn({
          execute: async () => {
            throw Object.assign(new Error('insufficient_privilege'), { code: '42501' })
          },
        })
      },
      execute: async () => {
        throw new Error('record() ran the insert outside a nested transaction')
      },
    }

    let counted = ''
    const analytics = createAnalytics({
      secret: TEST_ANALYTICS_SECRET,
      clock: new FakeClock(),
      counters: {
        events: { inc: (labels) => { counted = labels.outcome ?? '' } },
        rejections: { inc() {} },
      },
    })

    const outcome = await analytics.record(failing as never, {
      name: 'validation.run_finished',
      occurredAt: new Date('2026-06-30T00:00:00Z'),
      orgId: '00000000-0000-0000-0000-000000000001',
      payload: { kind: 'test', verdict: 'pass' },
    })

    assert.equal(outcome.status, 'failed', 'a failed insert was not reported as a failure')
    assert.ok(openedNested, 'the insert did not run inside a nested transaction, so there is no savepoint')
    assert.equal(counted, 'failed', 'a failed insert was not counted, so the swallow is silent')
  })

  it('logs a failed insert by its class and driver code, never by a message that carries the row', async (t) => {
    // drizzle writes a query failure as "Failed query: <statement>" followed by
    // every bound parameter, so logging the message logged the row: the id as
    // the sender typed it, both surrogates and the payload. The error here has
    // that shape, a plain Error wrapping the server's, and the assertion is
    // that none of it reaches the log. The same failure against a real server
    // is in the stream block below; this one runs with no Postgres at all.
    const marker = 'an-event-id-nobody-vetted'
    const session = 'a-session-identifier'
    const failing = {
      transaction: async (fn: (tx: unknown) => Promise<unknown>) =>
        fn({
          execute: async () => {
            throw Object.assign(
              new Error(`Failed query: INSERT INTO analytics_events\nparams: ${marker},site.page_viewed,{"route":"home"}`),
              { cause: Object.assign(new Error(`invalid input near "${marker}"`), { name: 'PostgresError', code: '22021' }) },
            )
          },
        }),
      execute: async () => {
        throw new Error('record() ran the insert outside a nested transaction')
      },
    }
    const logged = t.mock.method(console, 'error', () => {})
    const analytics = createAnalytics({
      secret: TEST_ANALYTICS_SECRET,
      clock: new FakeClock(),
      counters: { events: { inc() {} }, rejections: { inc() {} } },
    })

    const outcome = await analytics.record(failing as never, {
      name: 'site.page_viewed',
      eventId: marker,
      occurredAt: new Date('2026-06-30T00:00:00Z'),
      session,
      payload: { route: 'home', source: 'direct', entry: true },
    })

    assert.equal(outcome.status, 'failed')
    assert.equal(logged.mock.callCount(), 1, 'a failed insert was not logged, so the counter says how many and nothing says why')
    // Rendered the way console.error renders it, because that is what reaches
    // the log. JSON.stringify would not do: it drops an Error's message and
    // stack, so an error object passed whole would look clean here.
    const line = format(...logged.mock.calls[0]!.arguments)
    assert.ok(!line.includes(marker), `the event id reached the log: ${line}`)
    assert.ok(!line.includes('INSERT INTO'), `the statement reached the log: ${line}`)
    assert.ok(!line.includes('"route"'), `the payload reached the log: ${line}`)
    // What is left has to be enough to act on, or the fix is a blindness.
    assert.deepEqual(logged.mock.calls[0]!.arguments, [
      'analytics insert failed',
      { type: 'PostgresError', code: '22021' },
    ])
  })

  it('records nothing at all when no secret is configured', async () => {
    const off = createAnalytics({
      secret: null,
      clock: new FakeClock(),
      counters: { events: { inc() {} }, rejections: { inc() {} } },
    })
    assert.equal(off.enabled, false)
    assert.equal(off.surrogate('any-org'), null)
    // The database is never touched, so this passes with no Postgres. That is
    // the point: a caller does not have to check enabled before calling.
    const outcome = await off.record(null as never, {
      name: 'identity.signed_in',
      occurredAt: new Date(),
      payload: { method: 'github', first_time: true },
    })
    assert.equal(outcome.status, 'disabled')
  })
})

// ---------------------------------------------------------------------------

describe('the analytics stream', { skip: hasDatabase ? false : 'no Postgres at AF_TEST_DATABASE_URL' }, () => {
  let h: ApiHarness
  let org: Org
  let surrogate: string

  before(async () => {
    h = await startApi()
    org = await seedOrg(h.admin, 'analytics')
    surrogate = h.analytics.surrogate(org.orgId)!
  })

  after(async () => {
    await h.admin`DELETE FROM analytics_events WHERE org_surrogate = ${surrogate}`
    await h.admin`DELETE FROM analytics_org_facts WHERE org_surrogate = ${surrogate}`
    await h.admin`DELETE FROM organizations WHERE id = ${org.orgId}`
    await h.close()
  })

  /** Records one event through the shipped recorder, on the shipped pool. */
  async function record(event: Parameters<typeof h.analytics.record>[1]) {
    return h.pool.withoutTenant((db) => h.analytics.record(db, event))
  }

  /** Reads the stream as the OWNER, because the application cannot. */
  async function streamFor(orgSurrogate: string) {
    return h.admin<{ event_id: string; name: string; payload: Record<string, unknown> }[]>`
      SELECT event_id, name, payload FROM analytics_events
      WHERE org_surrogate = ${orgSurrogate} ORDER BY occurred_at, event_id`
  }

  async function factsFor(orgSurrogate: string) {
    const rows = await h.admin<Record<string, unknown>[]>`
      SELECT * FROM analytics_org_facts WHERE org_surrogate = ${orgSurrogate}`
    return rows[0] ?? null
  }

  // -------------------------------------------------------------------------
  // Write only
  // -------------------------------------------------------------------------

  it('records inside the caller transaction, and rolls back with it', async () => {
    // The property the whole "same transaction as the thing it describes"
    // argument rests on, and it is not free: drizzle's nested transaction could
    // in principle be a second connection, and then a rolled-back sign-in would
    // leave an analytics row claiming it happened. Asserted three ways because
    // any one of them alone is consistent with a second connection.
    const orgId = randomUUID()
    const s = h.analytics.surrogate(orgId)!
    const ids = await h.pool.withoutTenant(async (db) => {
      const outer = await db.execute<{ t: string; p: number }>(sql`
        SELECT txid_current()::text AS t, pg_backend_pid() AS p`)
      const inner = await db.transaction(async (tx) =>
        tx.execute<{ t: string; p: number }>(sql`
          SELECT txid_current()::text AS t, pg_backend_pid() AS p`))
      return { outer: outer[0]!, inner: inner[0]! }
    })
    assert.equal(ids.inner.t, ids.outer.t, 'the nested block is a different transaction, not a savepoint')
    assert.equal(ids.inner.p, ids.outer.p, 'the nested block ran on a different connection')

    await assert.rejects(
      h.pool.withoutTenant(async (db) => {
        const wrote = await h.analytics.record(db, {
          name: 'environment.created',
          eventId: `rollback-${orgId}`,
          occurredAt: new Date('2026-05-06T00:00:00Z'),
          orgId,
          payload: { runtime_class: 'docker' },
        })
        assert.equal(wrote.status, 'recorded', 'the fixture wrote nothing, so the rollback proves nothing')
        // What a failing sign-in does one statement later.
        throw new Error('the caller rolled back')
      }),
    )
    assert.equal((await streamFor(s)).length, 0, 'an analytics row survived a rolled-back caller')
  })

  it('a caught failure with no savepoint still reaches the caller, which is why there is one', async () => {
    // The measurement behind record()'s savepoint, kept as a test because it is
    // a fact about this driver rather than about this code, and a driver upgrade
    // that changed it would silently remove the reason the savepoint exists.
    //
    // postgres.js records the first failed query of a transaction and rethrows
    // it once the callback returns, whatever the callback did about it. So
    // catching is not recovering, and a producer that caught its own failure
    // would still take the caller down.
    await assert.rejects(
      h.pool.withoutTenant(async (db) => {
        try {
          await db.execute(sql`
            INSERT INTO analytics_events (event_id, name, occurred_at, source, actor_kind, privacy_basis)
            VALUES ('no-savepoint', 'x', now(), 'not-a-source', 'engine', 'contract')`)
        } catch {
          // Caught, and deliberately swallowed. The pool rethrows anyway.
        }
        return 'the callback returned normally'
      }),
      (err: unknown) => {
        assert.equal(codeOf(err), '23514', 'the driver stopped rethrowing, so the savepoint may be unnecessary now')
        return true
      },
    )

    // And the same failure inside a savepoint, which is what record() does: the
    // catch holds, the outer transaction survives, and the caller carries on.
    const survived = await h.pool.withoutTenant(async (db) => {
      let caught: string | null = null
      try {
        await db.transaction(async (tx) => {
          await tx.execute(sql`
            INSERT INTO analytics_events (event_id, name, occurred_at, source, actor_kind, privacy_basis)
            VALUES ('with-savepoint', 'x', now(), 'not-a-source', 'engine', 'contract')`)
        })
      } catch (err) {
        caught = codeOf(err)
      }
      const after = await db.execute<{ ok: number }>(sql`SELECT 1 AS ok`)
      return { caught, carriedOn: after.length === 1 }
    })
    assert.equal(survived.caught, '23514')
    assert.equal(survived.carriedOn, true, 'the savepoint did not protect the caller transaction')
  })

  it('logs a real failed insert by the server error class and SQLSTATE, and nothing of the row', async (t) => {
    // The stub in the catalog block copies drizzle's error by hand. This is
    // the error itself: a real statement refused by a real server, wrapped by
    // the shipped driver, through the shipped pool, so a driver upgrade that
    // nested the server's error deeper or stopped wrapping it shows up here.
    //
    // A read-only transaction is how, because it is what every write meets on
    // a primary that has failed over to a standby, and it is local to this one
    // transaction. Nothing else running against the database sees it.
    const eventId = 'log-line-probe-an-id-nobody-vetted'
    const logged = t.mock.method(console, 'error', () => {})
    const outcome = await h.pool.withoutTenant(async (db) => {
      await db.execute(sql`SET TRANSACTION READ ONLY`)
      return h.analytics.record(db, {
        name: 'environment.created',
        eventId,
        occurredAt: new Date('2026-05-07T00:00:00Z'),
        orgId: org.orgId,
        payload: { runtime_class: 'docker' },
      })
    })

    assert.equal(outcome.status, 'failed', 'the insert did not fail, so the log line proves nothing')
    // Every line written while it ran, and not only the recorder's, because
    // the leak is a value reaching the log by any route.
    const lines = logged.mock.calls.map((call) => format(...call.arguments))
    for (const leaked of [eventId, surrogate, 'runtime_class', 'Failed query', 'INSERT INTO']) {
      for (const line of lines) assert.ok(!line.includes(leaked), `${leaked} reached the log: ${line}`)
    }
    const ours = logged.mock.calls.filter((call) => call.arguments[0] === 'analytics insert failed')
    assert.equal(ours.length, 1, 'a failed insert was not logged, so the counter says how many and nothing says why')
    assert.deepEqual(ours[0]!.arguments, [
      'analytics insert failed',
      { type: 'PostgresError', code: '25006' },
    ])
  })

  it('the application role cannot read the stream, and gets an error rather than nothing', async () => {
    await record({
      name: 'environment.created',
      occurredAt: new Date('2026-05-01T00:00:00Z'),
      orgId: org.orgId,
      payload: { runtime_class: 'docker', declared_lifetime: true },
    })

    // Proves the row is there before proving it is unreachable. Without this a
    // query that returns nothing because nothing was written looks exactly like
    // a permission working.
    assert.ok((await streamFor(surrogate)).length > 0, 'the fixture wrote nothing to read')

    await assert.rejects(
      h.pool.withoutTenant((db) => db.execute(sql`SELECT count(*) FROM analytics_events`)),
      (err: unknown) => {
        // 42501 is insufficient_privilege. Asserting on the SQLSTATE rather
        // than on a message, because the outer message would match a typo in
        // this test's own SQL just as happily.
        const code = codeOf(err)
        assert.equal(code, '42501', `expected insufficient_privilege, got ${code}`)
        return true
      },
    )
  })

  it('the surrogate is not the organization id, and does not contain it', async () => {
    assert.notEqual(surrogate, org.orgId)
    assert.equal(surrogate.length, 32)
    assert.ok(!surrogate.includes(org.orgId.slice(0, 8)))

    // And a different key gives a different answer, which is what makes the
    // hash a one-way door rather than an encoding anybody can reverse.
    const other = createAnalytics({
      secret: Buffer.alloc(32, 7),
      clock: h.clock,
      counters: { events: { inc() {} }, rejections: { inc() {} } },
    })
    assert.notEqual(other.surrogate(org.orgId), surrogate)
  })

  it('domain separates, so one value used as both hashes to two surrogates', async () => {
    // The same string, once as an organization and once as a session. Without a
    // domain prefix in the hash these would be the same 32 characters, and a
    // browser tab would then be indistinguishable from an organization in every
    // count the rollup makes.
    const value = randomUUID()
    const orgHash = h.analytics.surrogate(value)!
    await record({
      name: 'site.page_viewed',
      eventId: randomUUID(),
      occurredAt: new Date('2026-08-01T00:00:00Z'),
      session: value,
      payload: { route: 'home', source: 'direct', entry: true },
    })
    const rows = await h.admin<{ session_surrogate: string }[]>`
      SELECT session_surrogate FROM analytics_events
      WHERE occurred_at = '2026-08-01T00:00:00Z'::timestamptz AND name = 'site.page_viewed'`
    assert.ok(rows.length > 0, 'the fixture recorded nothing, so this proves nothing')
    assert.notEqual(rows[0]!.session_surrogate, orgHash)
    assert.notEqual(rows[0]!.session_surrogate, value)
  })

  it('has exactly one unique constraint, which is what makes a bare ON CONFLICT correct', async () => {
    // The recorder cannot name a conflict target, because naming one needs
    // SELECT on the arbiter columns and this role deliberately has none. Bare
    // DO NOTHING therefore covers every unique constraint on the table, so a
    // second one added later would start silently dropping rows. This is the
    // gate on that, asserted as a property rather than as a list.
    const rows = await h.admin<{ conname: string }[]>`
      SELECT conname FROM pg_constraint
      WHERE conrelid = 'analytics_events'::regclass AND contype IN ('p', 'u')`
    assert.equal(
      rows.length,
      1,
      `analytics_events now has ${rows.length} unique constraints: ` +
        `${rows.map((r) => r.conname).join(', ')}. The recorder's bare ON CONFLICT DO NOTHING ` +
        `would silently swallow a conflict on the new one.`,
    )
  })

  // -------------------------------------------------------------------------
  // The closed schema, end to end rather than in the validator alone
  // -------------------------------------------------------------------------

  it('refuses an unknown event name and writes nothing', async () => {
    const before = (await streamFor(surrogate)).length
    const outcome = await record({
      name: 'environment.exploded' as never,
      occurredAt: new Date(),
      orgId: org.orgId,
    })
    assert.equal(outcome.status, 'rejected')
    assert.equal(outcome.status === 'rejected' && outcome.problem.reason, 'unknown_event')
    assert.equal((await streamFor(surrogate)).length, before)
  })

  it('refuses an event that should carry an organization and does not', async () => {
    const outcome = await record({
      name: 'environment.created',
      occurredAt: new Date(),
      payload: { runtime_class: 'docker' },
    })
    assert.equal(outcome.status === 'rejected' && outcome.problem.reason, 'organization_required')
  })

  it('refuses an anonymous event that arrives carrying an organization', async () => {
    const outcome = await record({
      name: 'site.page_viewed',
      occurredAt: new Date(),
      orgId: org.orgId,
      session: 'a-session-identifier',
      payload: { route: 'home', source: 'direct', entry: true },
    })
    assert.equal(outcome.status === 'rejected' && outcome.problem.reason, 'organization_forbidden')
  })

  it('answers a beacon whose event id holds a NUL as a refusal, never as a database failure', async () => {
    // The premise first: the database refuses this value outright, so an id
    // that reached the insert could only fail there, and that failure is the
    // one the `failed` series exists to report.
    await assert.rejects(h.admin`SELECT ${'a\u0000b'}::text`, (err: unknown) => {
      assert.equal(codeOf(err), '22021')
      return true
    })

    // Through the site beacon's public route. The answer is a rejection, so
    // the response and the graph both say the event was refused and nothing
    // says the database broke.
    const res = await h.fetch('/v1/site/events', {
      method: 'POST',
      headers: { 'content-type': 'application/json', origin: 'https://www.test' },
      body: JSON.stringify({
        events: [
          {
            id: `nul-${randomUUID()}\u0000`,
            name: 'site.page_viewed',
            at: h.clock.now().toISOString(),
            session: 'a-browsing-session-identifier',
            payload: { route: 'home', source: 'direct', entry: true },
          },
        ],
      }),
    })
    assert.equal(res.status, 207, 'a refused event was not reported as a partial batch')
    assert.deepEqual(await res.json(), { recorded: 0, duplicates: 0, rejected: 1, failed: 0 })
  })

  // -------------------------------------------------------------------------
  // The ordering table. One test per cell.
  // -------------------------------------------------------------------------

  describe('arrival order', () => {
    /** A fresh surrogate per case, so one case cannot pass because of another. */
    function freshOrg(): { orgId: string; surrogate: string } {
      const orgId = randomUUID()
      return { orgId, surrogate: h.analytics.surrogate(orgId)! }
    }

    it('an event about an organization that does not exist yet is recorded, not lost', async () => {
      // The whole point of the surrogate: there is no foreign key, so the
      // analytics store has no opinion about whether the organizations table
      // has caught up. An event that arrived before its organization row is a
      // real case on the sign-in path and it must not be dropped.
      const { orgId, surrogate: s } = freshOrg()
      const exists = await h.admin<{ n: string }[]>`
        SELECT count(*) AS n FROM organizations WHERE id = ${orgId}`
      assert.equal(Number(exists[0]!.n), 0, 'the fixture accidentally created the organization')

      const outcome = await record({
        name: 'identity.organization_created',
        occurredAt: new Date('2026-05-02T00:00:00Z'),
        orgId,
        payload: {},
      })
      assert.equal(outcome.status, 'recorded')
      const facts = await factsFor(s)
      assert.ok(facts !== null, 'no facts row was written for an organization that does not exist')
      assert.equal(day(facts.first_seen_on), '2026-05-02')
    })

    it('the same event delivered twice is recorded once and counts once', async () => {
      const { orgId, surrogate: s } = freshOrg()
      const eventId = randomUUID()
      const at = new Date('2026-05-03T10:00:00Z')
      const event = {
        name: 'environment.created' as const,
        eventId,
        occurredAt: at,
        orgId,
        payload: { runtime_class: 'docker', declared_lifetime: true },
      }

      assert.equal((await record(event)).status, 'recorded')
      assert.equal((await record(event)).status, 'duplicate')

      assert.equal((await streamFor(s)).length, 1)
      // And the counter did not move on the duplicate, which is the half that
      // is easy to get wrong: an environments_created that grows every time an
      // engine retries a batch is the number a bill gets checked against.
      assert.equal(Number((await factsFor(s))!.environments_created), 1)
    })

    it('a retry that restamps the time inserts a second row, so producers must not', async () => {
      // Not a bug being tolerated: a demonstration of the trap, so that the
      // rule in AnalyticsEvent.occurredAt has a test behind it rather than a
      // comment. The table is partitioned on occurred_at, so the unique key
      // carries it and a retry with a new timestamp does not collide.
      const { orgId, surrogate: s } = freshOrg()
      const eventId = randomUUID()
      const base = {
        name: 'environment.created' as const,
        eventId,
        orgId,
        payload: { runtime_class: 'docker' },
      }
      await record({ ...base, occurredAt: new Date('2026-05-04T10:00:00Z') })
      await record({ ...base, occurredAt: new Date('2026-05-04T10:00:01Z') })
      assert.equal(
        (await streamFor(s)).length,
        2,
        'a restamped retry collided, which would mean the partition key changed',
      )
    })

    it('out of order occurred times move a milestone earlier and never later', async () => {
      const { orgId, surrogate: s } = freshOrg()
      const later = {
        name: 'validation.run_finished' as const,
        orgId,
        payload: { kind: 'test', verdict: 'pass' },
      }
      // The later day arrives first, which is the normal case for a backlog.
      await record({ ...later, eventId: randomUUID(), occurredAt: new Date('2026-05-20T00:00:00Z') })
      assert.equal(day((await factsFor(s))!.first_proven_run_on), '2026-05-20')

      // Then the earlier one. It must move the milestone back.
      await record({ ...later, eventId: randomUUID(), occurredAt: new Date('2026-05-11T00:00:00Z') })
      assert.equal(day((await factsFor(s))!.first_proven_run_on), '2026-05-11')

      // And a third, later again, must not move it forward.
      await record({ ...later, eventId: randomUUID(), occurredAt: new Date('2026-05-25T00:00:00Z') })
      assert.equal(day((await factsFor(s))!.first_proven_run_on), '2026-05-11')
      assert.equal(day((await factsFor(s))!.last_active_on), '2026-05-25')
    })

    it('the two orderings of the same two events produce identical facts', async () => {
      // The property the milestone redesign exists for, stated as a comparison
      // rather than as an assertion about one order.
      const forwards = freshOrg()
      const backwards = freshOrg()
      const early = { occurredAt: new Date('2026-06-01T00:00:00Z'), payload: { kind: 'test', verdict: 'pass' } }
      const late = { occurredAt: new Date('2026-06-09T00:00:00Z'), payload: { kind: 'agent', verdict: 'fail' } }

      for (const e of [early, late]) {
        await record({ name: 'validation.run_finished', eventId: randomUUID(), orgId: forwards.orgId, ...e })
      }
      for (const e of [late, early]) {
        await record({ name: 'validation.run_finished', eventId: randomUUID(), orgId: backwards.orgId, ...e })
      }

      const a = await factsFor(forwards.surrogate)
      const b = await factsFor(backwards.surrogate)
      assert.deepEqual(
        [day(a!.first_seen_on), day(a!.last_active_on), day(a!.first_proven_run_on), Number(a!.runs_finished)],
        [day(b!.first_seen_on), day(b!.last_active_on), day(b!.first_proven_run_on), Number(b!.runs_finished)],
      )
    })

    it('an unverified verdict finishes a run and does not activate the organization', async () => {
      // The green-over-nothing this product exists to refuse, in its analytics
      // form: counting `unverified` as activation would report every customer
      // as activated on the day they installed.
      const { orgId, surrogate: s } = freshOrg()
      await record({
        name: 'validation.run_finished',
        eventId: randomUUID(),
        occurredAt: new Date('2026-06-15T00:00:00Z'),
        orgId,
        payload: { kind: 'test', verdict: 'unverified' },
      })
      const facts = (await factsFor(s))!
      assert.equal(Number(facts.runs_finished), 1)
      assert.equal(facts.first_proven_run_on, null)

      await record({
        name: 'validation.run_finished',
        eventId: randomUUID(),
        occurredAt: new Date('2026-06-16T00:00:00Z'),
        orgId,
        payload: { kind: 'test', verdict: 'blocked' },
      })
      assert.equal((await factsFor(s))!.first_proven_run_on, null, 'blocked activated an organization')
    })

    it('the organization existing first changes nothing about the answer', async () => {
      // The other half of the case above, written down rather than assumed.
      // The analytics store has no foreign key to organizations by design, so
      // whether the row exists when the event arrives must make no difference,
      // and "it obviously does not" is how a difference goes unnoticed.
      const early = freshOrg()
      await record({
        name: 'environment.created',
        eventId: randomUUID(),
        occurredAt: new Date('2026-06-25T00:00:00Z'),
        orgId: early.orgId,
        payload: { runtime_class: 'docker' },
      })

      const late = randomUUID()
      await h.admin`
        INSERT INTO organizations (slug, name) VALUES (${`exists-${late.slice(0, 8)}`}, 'exists')`
      const lateSurrogate = h.analytics.surrogate(late)!
      await record({
        name: 'environment.created',
        eventId: randomUUID(),
        occurredAt: new Date('2026-06-25T00:00:00Z'),
        orgId: late,
        payload: { runtime_class: 'docker' },
      })

      const a = (await factsFor(early.surrogate))!
      const b = (await factsFor(lateSurrogate))!
      assert.deepEqual(
        [day(a.first_seen_on), day(a.first_environment_on), Number(a.environments_created)],
        [day(b.first_seen_on), day(b.first_environment_on), Number(b.environments_created)],
      )
      await h.admin`DELETE FROM organizations WHERE slug = ${`exists-${late.slice(0, 8)}`}`
    })

    it('one malformed event never discards the good ones around it', async () => {
      const { orgId, surrogate: s } = freshOrg()
      const outcome = await h.pool.withoutTenant((db) =>
        h.analytics.recordAll(db, [
          {
            name: 'environment.created',
            eventId: randomUUID(),
            occurredAt: new Date('2026-06-20T00:00:00Z'),
            orgId,
            payload: { runtime_class: 'docker' },
          },
          {
            name: 'environment.created',
            eventId: randomUUID(),
            occurredAt: new Date('2026-06-20T00:00:00Z'),
            orgId,
            payload: { runtime_class: 'a-runtime-nobody-declared' },
          },
          {
            name: 'environment.created',
            eventId: randomUUID(),
            occurredAt: new Date('2026-06-20T00:00:00Z'),
            orgId,
            payload: { runtime_class: 'kubernetes' },
          },
        ]),
      )
      assert.equal(outcome.recorded, 2)
      assert.equal(outcome.rejected, 1)
      assert.equal((await streamFor(s)).length, 2)
      assert.equal(outcome.outcomes[1]!.status, 'rejected')
    })
  })

  // -------------------------------------------------------------------------
  // The rollup
  // -------------------------------------------------------------------------

  describe('the rollup', () => {
    it('recomputes a day to the same numbers however many times it runs', async () => {
      const orgId = randomUUID()
      const at = new Date('2026-07-04T09:00:00Z')
      for (const verdict of ['pass', 'pass', 'fail']) {
        await record({
          name: 'validation.run_finished',
          eventId: randomUUID(),
          occurredAt: at,
          orgId,
          payload: { kind: 'test', verdict },
        })
      }

      const clock = new FakeClock('2026-07-04T23:00:00Z')
      const first = await rollUp(h.admin, clock, { lookbackDays: 2 })
      const after = await readDaily('2026-07-04', 'validation.run_finished')
      const second = await rollUp(h.admin, clock, { lookbackDays: 2 })
      const again = await readDaily('2026-07-04', 'validation.run_finished')

      assert.deepEqual(again, after, 'a second run of the rollup changed the numbers')
      assert.deepEqual(first.days, second.days)
      const pass = after.find((r) => r.dim_b === 'pass')
      assert.equal(Number(pass?.events), 2)
      assert.equal(Number(pass?.organizations), 1)
    })

    it('removes a row for a combination that no longer has events, rather than leaving it', async () => {
      // The failure an upsert would have. A stale row sits on a chart forever
      // with a count nobody can trace back to an event.
      const at = new Date('2026-07-11T09:00:00Z')
      const orgId = randomUUID()
      await record({
        name: 'adoption.feature_used',
        eventId: randomUUID(),
        occurredAt: at,
        orgId,
        payload: { feature: 'audit_exported' },
      })
      const clock = new FakeClock('2026-07-11T23:00:00Z')
      await rollUp(h.admin, clock, { lookbackDays: 1 })
      assert.equal((await readDaily('2026-07-11', 'adoption.feature_used')).length, 1)

      await h.admin`DELETE FROM analytics_events WHERE occurred_at = ${at.toISOString()}::timestamptz`
      await rollUp(h.admin, clock, { lookbackDays: 1 })
      // Length rather than deepEqual against a literal: postgres.js returns a
      // Result, which is an Array subclass, and deepStrictEqual distinguishes
      // the two even when the contents match.
      assert.equal((await readDaily('2026-07-11', 'adoption.feature_used')).length, 0)
    })

    it('records when it last ran, so a dashboard can tell empty from never', async () => {
      const clock = new FakeClock('2026-07-12T06:00:00Z')
      await rollUp(h.admin, clock, { lookbackDays: 1 })
      const state = await h.pool.withoutTenant((db) => freshness(db))
      assert.ok(state.lastRunAt !== null)
      assert.equal(state.settledAfter, '2026-07-12')
    })

    it('deletes raw events past the retention while the aggregates stay', async () => {
      const orgId = randomUUID()
      const old = new Date('2026-04-01T00:00:00Z')
      await record({
        name: 'environment.created',
        eventId: randomUUID(),
        occurredAt: old,
        orgId,
        payload: { runtime_class: 'local' },
      })
      const clock = new FakeClock('2026-04-02T00:00:00Z')
      await rollUp(h.admin, clock, { lookbackDays: 2 })
      const rolled = await readDaily('2026-04-01', 'environment.created')
      assert.ok(rolled.length > 0, 'the fixture rolled up nothing, so the retention proves nothing')

      // A year later, with a thirty day window.
      const later = new FakeClock('2027-04-02T00:00:00Z')
      const result = await rollUp(h.admin, later, { lookbackDays: 1, retentionDays: 30 })
      assert.ok(result.pruned > 0, 'retention deleted nothing')
      const left = await h.admin<{ n: string }[]>`
        SELECT count(*) AS n FROM analytics_events WHERE occurred_at = ${old.toISOString()}::timestamptz`
      assert.equal(Number(left[0]!.n), 0)
      // The aggregate for that day is still there, which is the shape a
      // retention policy should have: the rows that carry a surrogate go, and
      // the counts computed from them do not.
      assert.deepEqual(await readDaily('2026-04-01', 'environment.created'), rolled)
    })

    it('retention leaves a recent event alone when an old one sits at the same place in another month', async () => {
      // The stream is a table per month, and a row's place in its table is
      // unique only inside that month: the first row written to one month sits
      // at the same place as the first row written to every other. Retention
      // chose old rows by place alone, so each old row it found took the row
      // at the same place in every other month with it, however recent. The
      // next rollup then recomputed those days from what was left and the
      // dashboard went down by rows nobody had asked to delete.
      //
      // Two months nothing else writes to, created here and dropped again, so
      // both start empty and their first rows are certain to share a place.
      await applyPartitions(h.admin, {
        table: ANALYTICS_EVENTS,
        now: new Date('2090-01-10T00:00:00Z'),
        monthsAhead: 1,
      })
      const orgId = randomUUID()
      try {
        const stale = new Date('2090-01-05T00:00:00Z')
        const fresh = new Date('2090-02-25T00:00:00Z')
        for (const occurredAt of [stale, stale, stale, fresh, fresh, fresh]) {
          const outcome = await record({
            name: 'environment.created',
            eventId: randomUUID(),
            occurredAt,
            orgId,
            payload: { runtime_class: 'local' },
          })
          assert.equal(outcome.status, 'recorded')
        }
        const shared = await h.admin<{ n: string }[]>`
          SELECT count(*) AS n
          FROM analytics_events_2090_01 old
          JOIN analytics_events_2090_02 recent ON recent.ctid = old.ctid`
        assert.equal(
          Number(shared[0]!.n),
          3,
          'the two months do not hold their rows at the same places, so the retention below proves nothing',
        )

        // Thirty days back from the last day of February is the end of
        // January: the January rows are past the window and the February
        // ones are three days old.
        const result = await rollUp(h.admin, new FakeClock('2090-02-28T00:00:00Z'), {
          lookbackDays: 1,
          retentionDays: 30,
        })
        assert.ok(result.pruned >= 3, 'retention did not delete the old rows')

        const left = await h.admin<{ month: string; n: string }[]>`
          SELECT to_char(occurred_at AT TIME ZONE 'UTC', 'YYYY-MM') AS month, count(*) AS n
          FROM analytics_events
          WHERE org_surrogate = ${h.analytics.surrogate(orgId)}
          GROUP BY 1 ORDER BY 1`
        assert.deepEqual(
          left.map((r) => [r.month, Number(r.n)]),
          [['2090-02', 3]],
          'retention deleted events that were three days old',
        )
      } finally {
        await h.admin`DROP TABLE IF EXISTS analytics_events_2090_01, analytics_events_2090_02`
        await h.admin`DELETE FROM analytics_org_facts WHERE org_surrogate = ${h.analytics.surrogate(orgId)}`
      }
    })
  })

  // -------------------------------------------------------------------------
  // What the dashboard reads
  // -------------------------------------------------------------------------

  describe('the read side', () => {
    it('returns every day in a window, including the ones with nothing in them', async () => {
      const points = await h.pool.withoutTenant((db) =>
        series(db, 'site.page_viewed', 7, new Date('2026-07-20T00:00:00Z')),
      )
      assert.equal(points.length, 7)
      assert.equal(points[0]!.day, '2026-07-14')
      assert.equal(points[6]!.day, '2026-07-20')
    })

    it('reports an event nothing has ever emitted as zero rather than as a blank', async () => {
      const rows = await h.pool.withoutTenant((db) => catalogStatus(db))
      assert.equal(rows.length, EVENT_NAMES.length)
      for (const row of rows) {
        assert.ok(typeof row.everRecorded === 'number')
        assert.ok(row.producer.length > 0)
      }
    })

    it('builds a funnel that cannot have a step wider than the one before it', async () => {
      // The case the earlier version of this test did not have, and whose
      // absence let a broken funnel reach a rendered page: an organization
      // whose milestones are NOT nested. A verdict without a lifecycle event
      // is the state the engine is actually in, so this is the ordinary case
      // rather than a contrived one.
      //
      // The day is cleared first, and that is not tidiness. Every other case in
      // this file writes facts rows that outlive the suite, so a window over a
      // shared day accumulates organizations from previous runs and the
      // assertion below stops being about the orphan. It read 5 instead of 1
      // the first time. One day, used by nothing else, emptied before use.
      const day = '2026-10-07'
      await h.admin`DELETE FROM analytics_org_facts WHERE first_seen_on = ${day}::date`
      const orphan = randomUUID()
      await record({
        name: 'validation.run_finished',
        eventId: randomUUID(),
        occurredAt: new Date(`${day}T00:00:00Z`),
        orgId: orphan,
        payload: { kind: 'test', verdict: 'pass' },
      })
      const facts = (await factsFor(h.analytics.surrogate(orphan)!))!
      assert.ok(facts.first_proven_run_on !== null, 'the fixture set no proven run')
      assert.equal(facts.first_environment_on, null, 'the fixture set an environment after all')

      // A one day window holding exactly the organization above, so the
      // assertion is about that organization rather than about whatever else
      // the database happens to contain. A monotonicity check over an
      // accumulated table passes by luck as often as by correctness, which is
      // how the broken version of this query reached a rendered page.
      const steps = await h.pool.withoutTenant((db) =>
        organizationFunnel(db, 1, new Date(`${day}T00:00:00Z`)),
      )
      const by = new Map(steps.map((s) => [s.step, s.organizations]))
      assert.equal(by.get('Organizations'), 1, 'the one day window did not hold exactly the orphan')
      assert.equal(by.get('App copy started'), 0)
      assert.equal(
        by.get('First real result'),
        0,
        'an organization with a proven run and no environment was counted at the proven step, ' +
          'so the funnel is not nested and the caption on the page is false',
      )

      for (let i = 1; i < steps.length; i += 1) {
        assert.ok(
          steps[i]!.organizations <= steps[i - 1]!.organizations,
          `${steps[i]!.step} is wider than ${steps[i - 1]!.step}, which a funnel cannot be`,
        )
      }
    })

    it('counts a dormant organization as the difference rather than as a separate query', async () => {
      const r = await h.pool.withoutTenant((db) => retention(db, new Date('2027-01-01T00:00:00Z')))
      assert.equal(r.dormant, r.total - r.activeLast28)
      assert.ok(r.activeLast7 <= r.activeLast28)
    })
  })

  async function readDaily(day: string, name: string) {
    return h.admin<{ dim_a: string; dim_b: string; events: string; organizations: string; sessions: string }[]>`
      SELECT dim_a, dim_b, events::text, organizations::text, sessions::text
      FROM analytics_daily WHERE day = ${day}::date AND name = ${name}
      ORDER BY dim_a, dim_b`
  }
})

/** The Postgres error underneath whatever the query builder wrapped it in. */
function codeOf(err: unknown): string | null {
  let cur: unknown = err
  for (let depth = 0; depth < 8 && cur; depth += 1) {
    const e = cur as { code?: string; cause?: unknown }
    if (typeof e.code === 'string' && /^[0-9A-Z]{5}$/.test(e.code)) return e.code
    cur = e.cause
  }
  return null
}

function day(v: unknown): string | null {
  if (v === null || v === undefined) return null
  return v instanceof Date ? v.toISOString().slice(0, 10) : String(v).slice(0, 10)
}

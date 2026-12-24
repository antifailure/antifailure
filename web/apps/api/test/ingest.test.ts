// Ingestion, against the orderings the network actually produces.
//
// The rule this suite is written to is that testing the states is not testing
// the system. Every property here is about an ordering or a repetition, because
// those are what a lossy, retrying, unsynchronised set of senders produces, and
// a suite that only sends one well-formed event in the right order proves
// nothing that matters.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { randomUUID, createHash } from 'node:crypto'
import { applyPartitions } from '@antifailure/db'
import { MAX_BATCH, jsonDocument, runRowFor } from '../src/ingest.ts'
import {
  available, startApi, seedOrg, dropOrg, type ApiHarness, type Org,
} from './harness.ts'

const hasDatabase = await available()

describe('event ingestion', { skip: hasDatabase ? false : 'no Postgres at AF_TEST_DATABASE_URL' }, () => {
  let h: ApiHarness
  let org: Org
  let token: string

  before(async () => {
    h = await startApi()
    org = await seedOrg(h.admin, 'ingest')
    token = `aft_${randomUUID().replace(/-/g, '')}`
    await h.admin`
      INSERT INTO engine_tokens (org_id, name, token_hash, prefix)
      VALUES (${org.orgId}, 'ci', ${createHash('sha256').update(token).digest()}, 'aft_test')`
  })

  after(async () => {
    await dropOrg(h.admin, org.orgId)
    await h.close()
  })

  async function send(
    events: unknown[],
    bearer = token,
  ): Promise<{ status: number; body: any; retryAfter: string | null }> {
    const res = await h.fetch('/v1/events', {
      method: 'POST',
      headers: { authorization: `Bearer ${bearer}`, 'content-type': 'application/json' },
      body: JSON.stringify({ events }),
    })
    return {
      status: res.status,
      body: await res.json(),
      retryAfter: res.headers.get('retry-after'),
    }
  }

  function event(over: Record<string, unknown> = {}): Record<string, unknown> {
    return {
      id: randomUUID(),
      type: 'environment.ready',
      envId: org.envId,
      sequence: 1,
      occurredAt: h.clock.now().toISOString(),
      payload: {},
      ...over,
    }
  }

  // -------------------------------------------------------------------------

  it('refuses a token that does not exist, and one that was revoked, alike', async () => {
    const made_up = await send([event()], 'aft_not-a-real-token-at-all-here')
    assert.equal(made_up.status, 401)

    const revoked = `aft_${randomUUID().replace(/-/g, '')}`
    await h.admin`
      INSERT INTO engine_tokens (org_id, name, token_hash, prefix, revoked_at)
      VALUES (${org.orgId}, 'old', ${createHash('sha256').update(revoked).digest()}, 'aft_old', now())`
    const dead = await send([event()], revoked)
    assert.equal(dead.status, 401)
    // Identical bodies. Telling them apart tells somebody probing tokens that
    // one of their guesses was once real.
    assert.deepEqual(dead.body, made_up.body)
  })

  it('accepts a batch and applies it to the environment', async () => {
    const res = await send([event({ sequence: 5, payload: { preview_url: 'http://preview.test' } })])
    assert.equal(res.status, 202)
    assert.equal(res.body.accepted, 1)

    const [row] = await h.admin<{ state: string; preview_url: string; last_sequence: string }[]>`
      SELECT state::text AS state, preview_url, last_sequence FROM environments
      WHERE org_id = ${org.orgId} AND env_id = ${org.envId}`
    assert.equal(row?.state, 'running')
    assert.equal(row?.preview_url, 'http://preview.test')
    assert.equal(Number(row?.last_sequence), 5)
  })

  it('drops a repeat of an event it already has', async () => {
    const e = event({ sequence: 6 })
    const first = await send([e])
    assert.equal(first.body.accepted, 1)

    // The same event again, which is what a retry after a lost response looks
    // like. The sender cannot know whether the first one landed.
    const second = await send([e])
    assert.equal(second.body.accepted, 0)
    assert.equal(second.body.duplicates, 1)
    assert.equal(second.status, 202, 'a duplicate is a success, not an error')

    const [row] = await h.admin<{ n: string }[]>`
      SELECT count(*) AS n FROM events
      WHERE org_id = ${org.orgId} AND idempotency_key = ${e.id as string}`
    assert.equal(Number(row!.n), 1)
  })

  it('drops a retry that arrives long after the first attempt, in a later month', async () => {
    // This is the test the partitioning work exists to keep honest.
    //
    // events is partitioned on occurred_at, so the unique constraint carries
    // occurred_at as well, and a retry only collides with its first attempt
    // because the sender stamps occurred_at once and resends it unchanged.
    // Partitioning on received_at instead, which is assigned here by the
    // clock, would put a different value in the key on every attempt: the
    // conflict would never fire and every retry would duplicate silently.
    //
    // So the clock is moved by two months between the attempts. That changes
    // received_at, and changes which month is current, and neither may matter.
    // The clock the suite runs on is not the calendar the migration ran
    // against, so the month this event happens in has to be created first.
    // Doing that through the manager rather than by hand also proves the
    // manager makes a partition the writer can actually use.
    await applyPartitions(h.admin, { now: h.clock.now(), monthsAhead: 3 })

    const e = event({ sequence: 11 })
    const first = await send([e])
    assert.equal(first.body.accepted, 1)

    h.clock.advance(62 * 24 * 60 * 60 * 1000)

    const retry = await send([e])
    assert.equal(retry.body.accepted, 0, 'a retry two months later was stored a second time')
    assert.equal(retry.body.duplicates, 1)

    const [row] = await h.admin<{ n: string }[]>`
      SELECT count(*) AS n FROM events
      WHERE org_id = ${org.orgId} AND idempotency_key = ${e.id as string}`
    assert.equal(Number(row?.n), 1, 'the retry left a second row behind')

    // And it stayed in the month it happened in, not the month it arrived in.
    const [where] = await h.admin<{ partition: string }[]>`
      SELECT tableoid::regclass::text AS partition FROM events
      WHERE org_id = ${org.orgId} AND idempotency_key = ${e.id as string}`
    assert.equal(
      where?.partition,
      'events_2026_01',
      'the row is not in the partition for the month it occurred in',
    )
  })

  it('treats the same id at a different occurredAt as a different event, deliberately', async () => {
    // The honest cost of partitioning on occurred_at. The idempotency key is
    // (org_id, idempotency_key, occurred_at) rather than (org_id,
    // idempotency_key), so a sender that reuses an id under a new timestamp
    // gets two rows where it used to get one.
    //
    // No sender does this by accident: the engine mints the id and stamps the
    // timestamp together, and a resend carries both unchanged, which is what
    // the test above proves. This one pins what happens when a sender breaks
    // that contract, so the behaviour is written down rather than discovered.
    const id = randomUUID()
    const first = await send([event({ id, sequence: 12 })])
    assert.equal(first.body.accepted, 1)

    h.clock.advance(60 * 60 * 1000)
    const second = await send([event({ id, sequence: 13 })])
    assert.equal(second.body.accepted, 1, 'a new timestamp under a reused id is a new row')

    const [row] = await h.admin<{ n: string }[]>`
      SELECT count(*) AS n FROM events
      WHERE org_id = ${org.orgId} AND idempotency_key = ${id}`
    assert.equal(Number(row?.n), 2)
  })

  it('collapses duplicates inside one batch the same way', async () => {
    const e = event({ sequence: 7 })
    const res = await send([e, e, e])
    assert.equal(res.body.accepted, 1)
    assert.equal(res.body.duplicates, 2)
  })

  it('does not move an environment backwards when an event arrives late', async () => {
    await send([event({ type: 'environment.ready', sequence: 100 })])
    const [ready] = await h.admin<{ state: string }[]>`
      SELECT state::text AS state FROM environments WHERE env_id = ${org.envId}`
    assert.equal(ready?.state, 'running')

    // The event that was sent first and arrived second. Applying it would show
    // the environment as still being created, and a status that goes backwards
    // is a status nobody believes again.
    const late = await send([event({ type: 'environment.creating', sequence: 99 })])
    assert.equal(late.body.accepted, 1, 'the late event should still be stored')

    const [after] = await h.admin<{ state: string; last_sequence: string }[]>`
      SELECT state::text AS state, last_sequence FROM environments WHERE env_id = ${org.envId}`
    assert.equal(after?.state, 'running', 'a late event dragged the environment backwards')
    assert.equal(Number(after?.last_sequence), 100)
  })

  it('applies events in sequence order however they arrive', async () => {
    // Every ordering of the same three events must land in the same state.
    const orderings = [
      [1, 2, 3],
      [3, 2, 1],
      [2, 1, 3],
      [2, 3, 1],
      [3, 1, 2],
      [1, 3, 2],
    ]
    const types = ['environment.creating', 'environment.ready', 'environment.sleeping']

    for (const [index, ordering] of orderings.entries()) {
      const envId = `${org.envId}-order-${index}`
      const [repo] = await h.admin<{ id: string }[]>`
        SELECT id FROM repositories WHERE org_id = ${org.orgId} LIMIT 1`
      await h.admin`
        INSERT INTO environments (org_id, repository_id, env_id, branch, state)
        VALUES (${org.orgId}, ${repo!.id}, ${envId}, 'main', 'queued')`

      for (const seq of ordering) {
        await send([event({ envId, sequence: seq, type: types[seq - 1] })])
      }

      const [row] = await h.admin<{ state: string; last_sequence: string }[]>`
        SELECT state::text AS state, last_sequence FROM environments WHERE env_id = ${envId}`
      assert.equal(
        row?.state,
        'sleeping',
        `arriving as ${ordering.join(',')} left the environment in ${row?.state}`,
      )
      assert.equal(Number(row?.last_sequence), 3)
    }
  })

  it('keeps the good events in a batch that also contains a bad one', async () => {
    const good = event({ sequence: 200 })
    const bad = { id: randomUUID(), type: 'environment.ready' } // no occurredAt
    const alsoGood = event({ sequence: 201 })

    const res = await send([good, bad, alsoGood])
    assert.equal(res.status, 207, 'a partly rejected batch should not look like a clean success')
    assert.equal(res.body.accepted, 2)
    assert.equal(res.body.rejected, 1)

    const rejected = res.body.outcomes.find((o: any) => o.status === 'rejected')
    assert.match(rejected.reason, /occurredAt/, 'the rejection should say what was wrong')
  })

  it('rejects a timestamp from a machine with a wrong clock', async () => {
    const future = new Date(h.clock.now().getTime() + 3 * 24 * 60 * 60 * 1000).toISOString()
    const res = await send([event({ occurredAt: future })])
    assert.equal(res.body.rejected, 1)
    assert.match(res.body.outcomes[0].reason, /clock/, 'the message should name the actual problem')
  })

  it('refuses a batch larger than the limit rather than truncating it', async () => {
    const many = Array.from({ length: MAX_BATCH + 1 }, () => event())
    const res = await send(many)
    assert.equal(res.status, 413)
    // Truncation would look like success and lose events silently.
    assert.match(res.body.error, new RegExp(String(MAX_BATCH)))

    const [row] = await h.admin<{ n: string }[]>`
      SELECT count(*) AS n FROM events WHERE org_id = ${org.orgId}`
    const stored = Number(row!.n)
    const again = await send(many)
    assert.equal(again.status, 413)
    const [after] = await h.admin<{ n: string }[]>`
      SELECT count(*) AS n FROM events WHERE org_id = ${org.orgId}`
    assert.equal(Number(after!.n), stored, 'a refused batch stored some events anyway')
  })

  it('answers a burst with 429 and a Retry-After that is not zero', async () => {
    // The limiter is per token. Filling the bucket takes a burst larger than
    // the default, so this suite uses its own server with a small one.
    const small = await startApi()
    const smallOrg = await seedOrg(small.admin, 'burst')
    const burstToken = `aft_${randomUUID().replace(/-/g, '')}`
    await small.admin`
      INSERT INTO engine_tokens (org_id, name, token_hash, prefix)
      VALUES (${smallOrg.orgId}, 'ci', ${createHash('sha256').update(burstToken).digest()}, 'aft_b')`

    try {
      let refused: { status: number; retryAfter: string | null; body: any } | null = null
      for (let i = 0; i < 3000 && !refused; i += 1) {
        const res = await small.fetch('/v1/events', {
          method: 'POST',
          headers: { authorization: `Bearer ${burstToken}`, 'content-type': 'application/json' },
          body: JSON.stringify({
            events: [
              {
                id: randomUUID(),
                type: 'environment.ready',
                envId: smallOrg.envId,
                sequence: i,
                occurredAt: small.clock.now().toISOString(),
              },
            ],
          }),
        })
        if (res.status === 429) {
          refused = { status: res.status, retryAfter: res.headers.get('retry-after'), body: await res.json() }
        }
      }

      assert.ok(refused, 'the limiter never refused anything')
      assert.ok(refused.retryAfter, 'a 429 with no Retry-After makes a sender retry immediately')
      assert.ok(
        Number(refused.retryAfter) >= 1,
        `Retry-After was ${refused.retryAfter}; zero is an invitation to retry at once`,
      )

      // And the sender that waits gets through, which is the other half of the
      // contract. A limit that never refills is an outage.
      small.clock.advance(Number(refused.retryAfter) * 1000 + 1000)
      const afterWaiting = await small.fetch('/v1/events', {
        method: 'POST',
        headers: { authorization: `Bearer ${burstToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({
          events: [
            {
              id: randomUUID(),
              type: 'environment.ready',
              envId: smallOrg.envId,
              sequence: 9999,
              occurredAt: small.clock.now().toISOString(),
            },
          ],
        }),
      })
      assert.equal(afterWaiting.status, 202, 'waiting the stated time did not help')
    } finally {
      await dropOrg(small.admin, smallOrg.orgId)
      await small.close()
    }
  })

  it('stores an event type it does not understand rather than refusing it', async () => {
    // An older control plane must be able to ingest a newer engine's events.
    // Refusing an unknown type would mean an upgrade order that nobody can
    // guarantee across machines they do not control.
    const res = await send([event({ type: 'something.invented.later' })])
    assert.equal(res.body.accepted, 1)
  })

  it('rejects an event the database cannot hold, and keeps the batch it arrived in', async () => {
    const good = event({ sequence: 220 })
    const alsoGood = event({ sequence: 221 })
    // What an engine actually sends: the message of a failure, quoting the
    // output of the program that failed.
    const crashed = event({
      type: 'environment.failed',
      sequence: 222,
      payload: { message: 'migrate exited 139: \u0000\u0000ELF' },
    })
    const cases: Record<string, Record<string, unknown>> = {
      'a NUL in a payload string': crashed,
      'a NUL in a payload key': event({ payload: { ['ke\u0000y']: 1 } }),
      'a NUL deep in a payload': event({ payload: { steps: [{ output: ['fine', 'not\u0000fine'] }] } }),
      'half a surrogate pair in a payload': event({ payload: { message: 'cut in the middle of \ud83d' } }),
      'the second half of a pair in a payload': event({ payload: { message: '\ude80 is all that arrived' } }),
      'a NUL in the id': event({ id: `id\u0000${randomUUID()}` }),
      'a NUL in the type': event({ type: 'environment.re\u0000ady' }),
      'a NUL in the environment': event({ envId: `env\u0000${randomUUID()}` }),
      // A date to V8, which reads past the NUL, and not to Postgres.
      'a NUL after the timestamp': event({ occurredAt: `${h.clock.now().toISOString()}\u0000` }),
    }

    const res = await send([good, ...Object.values(cases), alsoGood])
    assert.equal(res.status, 207, `the batch was answered ${res.status}: ${JSON.stringify(res.body)}`)
    assert.equal(res.body.accepted, 2)
    assert.equal(res.body.rejected, Object.keys(cases).length)
    for (const [index, name] of Object.keys(cases).entries()) {
      const outcome = res.body.outcomes[index + 1]
      assert.equal(outcome.status, 'rejected', `${name} was not rejected`)
      assert.match(outcome.reason, /cannot store/, `${name} was rejected without saying why`)
    }

    const [row] = await h.admin<{ n: string }[]>`
      SELECT count(*) AS n FROM events
      WHERE org_id = ${org.orgId} AND idempotency_key IN (${good.id as string}, ${alsoGood.id as string})`
    assert.equal(Number(row!.n), 2, 'the good events were not stored')
  })

  it('stores a payload that only writes about a character it does not contain', async () => {
    // The text of an escape is not the character. A message quoting the
    // database's own complaint and a Windows path hold the letters of one, a
    // whole pair of surrogates is one character, and a terminal colour is an
    // escape jsonb accepts. All of them are storable, and each is here because
    // a simpler check would have refused it.
    const payload = {
      message: 'unsupported Unicode escape sequence: \\u0000 cannot be converted to text',
      path: 'C:\\users\\ud83d\\build',
      escaped: '\\\\u0000',
      emoji: 'shipped \ud83d\ude80',
      colour: '\u001b[31mfailed\u001b[0m',
    }
    const sent = event({ sequence: 230, payload })
    const res = await send([sent])
    assert.equal(res.status, 202, JSON.stringify(res.body))
    assert.equal(res.body.accepted, 1)

    const [row] = await h.admin<{ payload: typeof payload }[]>`
      SELECT payload FROM events
      WHERE org_id = ${org.orgId} AND idempotency_key = ${sent.id as string}`
    assert.deepEqual(row?.payload, payload, 'the payload was changed on the way in')
  })

  it('keeps the batch when a reproduction or an attestation quotes what jsonb refuses', async () => {
    // Both arrive as a JSON document inside a string, and the engine writes a
    // NUL in a reproduction step as the escape for one. In the payload that
    // escape is only text, so the event is storable; the document is not,
    // because the column it goes to reads the escape as the character.
    const runId = `run_${randomUUID().slice(0, 8)}`
    const version = `gv_${randomUUID().slice(0, 8)}`
    const verdict = (sequence: number, workflow: string, reproduction: string) => event({
      type: 'verdict.recorded',
      sequence,
      payload: { run_id: runId, workflow, value: 'fail', reproduction },
    })
    const crashed = verdict(240, 'checkout', '["open the page", "it printed \\u0000\\u0000ELF"]')
    // Upper case hex, which JSON allows and JSON.stringify never writes.
    const cut = verdict(241, 'search', '["cut in the middle of \\uD83D"]')
    // An escaped whole pair is a character, and jsonb stores it.
    const whole = verdict(242, 'signup', '["shipped \\ud83d\\ude80"]')
    const golden = event({
      type: 'golden.published',
      sequence: 243,
      payload: {
        version, verified: true, repository: org.repository,
        attestation: '{"report": {"sample": "a\\u0000b"}}',
      },
    })

    const res = await send([crashed, cut, whole, golden])
    assert.equal(res.status, 202, `the batch was answered ${res.status}: ${JSON.stringify(res.body)}`)
    assert.equal(res.body.accepted, 4)

    const verdicts = await h.admin<{ workflow: string; reproduction: unknown }[]>`
      SELECT workflow, reproduction FROM verdicts
      WHERE org_id = ${org.orgId} AND run_id = ${runRowFor(org.orgId, org.envId, runId)}::uuid`
    const reproductionOf = (workflow: string) => {
      const row = verdicts.find((v) => v.workflow === workflow)
      assert.ok(row, `the ${workflow} verdict was not stored`)
      return row.reproduction
    }
    assert.equal(reproductionOf('checkout'), null, 'a reproduction jsonb refuses was stored')
    assert.equal(reproductionOf('search'), null, 'a reproduction jsonb refuses was stored')
    assert.deepEqual(reproductionOf('signup'), ['shipped \ud83d\ude80'])

    const [stored] = await h.admin<{ verified: boolean; attestation: unknown }[]>`
      SELECT verified, attestation FROM golden_versions
      WHERE org_id = ${org.orgId} AND version = ${version}`
    assert.equal(stored?.verified, true, 'the golden was not stored')
    assert.equal(stored?.attestation, null, 'an attestation jsonb refuses was stored')

    // The event keeps the document as it was sent, so nothing is lost.
    const [kept] = await h.admin<{ reproduction: string }[]>`
      SELECT payload->>'reproduction' AS reproduction FROM events
      WHERE org_id = ${org.orgId} AND idempotency_key = ${crashed.id as string}`
    assert.equal(kept?.reproduction, (crashed.payload as { reproduction: string }).reproduction)
  })

  it('returns structured JSON when an unexpected database failure escapes', async () => {
    await h.admin`ALTER TABLE events ADD CONSTRAINT ingest_forced_failure CHECK (false) NOT VALID`
    try {
      const response = await h.fetch('/v1/events', {
        method: 'POST',
        headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
        body: JSON.stringify({ events: [event({ sequence: 123456 })] }),
      })
      assert.equal(response.status, 500)
      assert.match(response.headers.get('content-type') ?? '', /^application\/json/)
      const body = await response.json() as {
        error: { code: string; message: string; resolution: string; stack?: string }
        requestId: string
      }
      // A code from the published catalog rather than a name invented here, so
      // https://antifailure.dev/errors.v1.json resolves it to the same message
      // and resolution an engine-side failure would carry.
      assert.equal(body.error.code, 'AF-CP-003')
      assert.ok(body.error.message)
      assert.match(body.error.resolution, /Retry/)
      assert.equal(body.error.stack, undefined)
      // The resolution says to quote the id, so there has to be one, and it has
      // to be the same one the header carries.
      assert.equal(response.headers.get('x-request-id'), body.requestId)
      assert.match(body.requestId, /^[0-9a-f-]{36}$/)
      // The statement and its parameters do not reach the caller. This is a
      // real Postgres constraint violation, so the message on the other side of
      // this boundary is the Drizzle one.
      const raw = JSON.stringify(body)
      assert.ok(!raw.includes('INSERT'), 'the failed statement reached the caller')
      assert.ok(!raw.includes('ingest_forced_failure'), 'the constraint name reached the caller')
    } finally {
      await h.admin`ALTER TABLE events DROP CONSTRAINT ingest_forced_failure`
    }
  })

  it('one organization’s token cannot write into another organization', async () => {
    const other = await seedOrg(h.admin, 'neighbour')
    try {
      // The token names its own organization, so an event mentioning another
      // organization's environment simply does not match any row there.
      const res = await send([event({ envId: other.envId, sequence: 500 })])
      assert.equal(res.body.accepted, 1)

      const [row] = await h.admin<{ state: string }[]>`
        SELECT state::text AS state FROM environments WHERE env_id = ${other.envId}`
      assert.equal(row?.state, 'running', 'the neighbour’s environment should be untouched')

      const [stored] = await h.admin<{ org_id: string }[]>`
        SELECT org_id FROM events WHERE env_id = ${other.envId} ORDER BY received_at DESC LIMIT 1`
      assert.equal(stored?.org_id, org.orgId, 'the event was filed under the wrong organization')
    } finally {
      await dropOrg(h.admin, other.orgId)
    }
  })
})

// No database needed: what a jsonb column would refuse is decided before the
// statement, because a refusal inside it rolls back the whole batch.
describe('a reproduction or attestation document', () => {
  it('is stored as nothing when it holds a number numeric cannot hold', () => {
    // numeric holds 131072 digits before the point and 16383 after it, and
    // refuses an exponent past 2^30 even on a zero.
    for (const doc of [
      '{"n":1e200000}',
      '{"n":-1e131072}',
      '[1e-16384]',
      `[0.${'0'.repeat(16383)}1]`,
      `[1${'0'.repeat(131072)}]`,
      '[0e1073741824]',
      '{"deep":[{"n":2.5E+200000}]}',
      // Past a long string full of escapes, which a regular expression runs out
      // of stack on.
      JSON.stringify({ log: '1e5 \"'.repeat(3_000_000) }).slice(0, -1) + ',"n":1e200000}',
    ]) {
      assert.equal(jsonDocument(doc), null, `${doc.slice(0, 40)} was kept`)
    }
  })

  it('keeps a number numeric can hold as it was sent', () => {
    for (const doc of [
      '{"n":1e131071}',
      '{"n":9.99e131071}',
      '[1e-16383]',
      `[0.${'0'.repeat(16382)}1]`,
      '[0e1073741823]',
      '{"n":1e400}',
      '{"id":123456789012345678901234567890}',
      '{"text":"1e200000 is only text here","escaped":"\\"1e200000"}',
    ]) {
      assert.equal(jsonDocument(doc), doc, `${doc.slice(0, 40)} was changed`)
    }
  })
})

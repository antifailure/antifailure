// The metrics endpoint, proved wired rather than written.
//
// metrics.ts can be at a hundred percent coverage while nothing in the server
// ever calls it, which is the failure this repository has now hit in three
// separate subsystems: an event bus with no sinks, a control plane sink with no
// constructor call, a journal with no replay. So every assertion here goes
// through a real HTTP request to the real app and reads the real scrape.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { createHash, randomUUID } from 'node:crypto'
import { start as startPostgres, url as drUrl } from './pgcontainer.ts'

// Against this suite's own Postgres rather than the shared development
// container, for the reason the drill suite gives at length: a run that takes
// longer than a few seconds is a run during which somebody else recreates the
// shared one, and the failure arrives as ECONNRESET in the middle of an
// assertion about metrics. The environment variable is set before the harness
// module is loaded, which is what the dynamic import below is for; a static
// import would be evaluated first and would read the old value.
const hasDatabase = await startPostgres()
if (hasDatabase) process.env.AF_TEST_DATABASE_URL = drUrl()

const { dropOrg, seedOrg, startApi } = await import('./harness.ts')
const { MAX_FAILURE_CODES } = await import('../src/metrics.ts')
type ApiHarness = Awaited<ReturnType<typeof startApi>>
type Org = Awaited<ReturnType<typeof seedOrg>>

describe('metrics', { skip: hasDatabase ? false : 'no Docker daemon to stand a database up in' }, () => {
  let h: ApiHarness
  let org: Org
  let token: string

  before(async () => {
    h = await startApi()
    org = await seedOrg(h.admin, 'metrics')
    token = `aft_${randomUUID().replace(/-/g, '')}`
    await h.admin`
      INSERT INTO engine_tokens (org_id, name, token_hash, prefix)
      VALUES (${org.orgId}, 'ci', ${createHash('sha256').update(token).digest()}, 'aft_met')`
  })

  after(async () => {
    await dropOrg(h.admin, org.orgId)
    await h.close()
  })

  async function scrape(): Promise<string> {
    // The scrape limit is ten at once and refills by the clock, and this
    // server's clock moves only when a test moves it. One second is two
    // scrapes' worth, so the suite can hold as many cases as it needs.
    h.clock.advance(1000)
    const res = await h.fetch('/metrics')
    assert.equal(res.status, 200, 'the endpoint is not served')
    assert.match(
      res.headers.get('content-type') ?? '',
      /text\/plain/,
      'Prometheus needs the text exposition content type',
    )
    return res.text()
  }

  /** One batch, sent the way an engine holding this suite's token sends it. */
  function sendEvents(events: unknown[]) {
    return h.fetch('/v1/events', {
      method: 'POST',
      headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
      body: JSON.stringify({ events }),
    })
  }

  it('is served at all, which the declared rate limit decides', async () => {
    // limits.ts refuses to serve any path limitFor does not answer for, with a
    // 500 that says so. An endpoint added without a limit is therefore an
    // endpoint that can never serve, and this is what catches that.
    const body = await scrape()
    assert.match(body, /# TYPE af_control_plane_info gauge/)
    assert.match(body, /af_control_plane_info\{version="[^"]*"\} 1/)
  })

  it('counts a request that actually happened', async () => {
    await h.fetch('/health')
    const body = await scrape()
    assert.match(
      body,
      /af_http_requests_total\{route="GET \/health",status_class="2xx"\} [1-9]/,
      'a request was served and nothing counted it',
    )
    assert.match(body, /af_http_request_seconds_bucket\{le="\+Inf",route="GET \/health"\}/)
  })

  it('labels a request by the route it matched, not by the path it arrived on', async () => {
    // Both of these match the declared GET /v1/environments/:envId. If the
    // label were the path, every environment identifier anybody ever fetched
    // would be its own series and the endpoint would grow with traffic while
    // looking bounded.
    await h.fetch(`/v1/environments/${randomUUID()}`)
    await h.fetch(`/v1/environments/${randomUUID()}`)

    const body = await scrape()
    const parameterised = body
      .split('\n')
      .filter((l) => l.startsWith('af_http_requests_total{') && l.includes('/v1/environments/'))
    assert.equal(
      parameterised.length,
      1,
      `two identifiers produced ${parameterised.length} series: ${parameterised.join(' | ')}`,
    )
    assert.match(parameterised[0] ?? '', /route="GET \/v1\/environments\/:envId"/)
  })

  it('collapses everything undeclared into one series', async () => {
    // The property is bounded cardinality, not the name of the bucket. An
    // unknown GET is the console's static class, because that is what serves
    // it; an unknown POST is "other". Either way a scanner trying a thousand
    // URLs adds one series, not a thousand.
    await h.fetch(`/not/a/route/${randomUUID()}`)
    await h.fetch(`/also/not/${randomUUID()}`)
    await h.fetch(`/nor/this/${randomUUID()}`, { method: 'POST' })
    await h.fetch(`/nor/that/${randomUUID()}`, { method: 'POST' })

    const lines = (await scrape())
      .split('\n')
      .filter((l) => l.startsWith('af_http_requests_total{'))
    for (const label of ['"GET /console/app/*"', '"POST other"']) {
      const series = lines.filter((l) => l.includes(label))
      assert.equal(
        series.length,
        1,
        `${label} should be one series, got: ${series.join(' | ')}`,
      )
    }
    // And no series carries a path somebody made up.
    assert.ok(
      !lines.some((l) => l.includes('/not/a/route/') || l.includes('/nor/this/')),
      'a made-up path reached a metric label',
    )
  })

  it('counts the events an engine sent, by what happened to each', async () => {
    const id = randomUUID()
    const send = (events: unknown[]) =>
      h.fetch('/v1/events', {
        method: 'POST',
        headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
        body: JSON.stringify({ events }),
      })

    const event = {
      id,
      type: 'environment.ready',
      envId: org.envId,
      sequence: 41,
      occurredAt: h.clock.now().toISOString(),
      payload: { seconds: 93.5 },
    }
    assert.equal((await send([event])).status, 202)
    // The same event again. A resend after a timeout carries the same
    // identifier, and a duplicate is healthy rather than a fault, so it is
    // counted separately rather than as an acceptance.
    assert.equal((await send([event])).status, 202)

    const body = await scrape()
    assert.match(body, /af_ingest_events_total\{outcome="accepted"\} [1-9]/)
    assert.match(body, /af_ingest_events_total\{outcome="duplicate"\} [1-9]/)
    assert.match(
      body,
      /af_environment_outcomes_total\{outcome="ready"\} [1-9]/,
      'the environment creation success objective is measured from this counter',
    )
    assert.match(
      body,
      /af_environment_transitions_total\{to_state="ready"\} [1-9]/,
    )
  })

  it('counts an event it stored and could not project, separately from a rejection', async () => {
    // An engine too old to say which repository it is running against. The
    // event is stored, so it is not ingestion loss and must not touch the
    // objective measured on outcome="rejected"; it changed no environment row,
    // so counting it as an ordinary acceptance would hide a fleet of engines
    // whose environments never appear in anybody's console.
    const res = await h.fetch('/v1/events', {
      method: 'POST',
      headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
      body: JSON.stringify({
        events: [{
          id: randomUUID(),
          type: 'environment.ready',
          envId: `env-nobody-has-heard-of-${randomUUID().slice(0, 8)}`,
          sequence: 1,
          occurredAt: h.clock.now().toISOString(),
          payload: {},
        }],
      }),
    })
    assert.equal(res.status, 202)

    const body = await scrape()
    assert.match(body, /af_ingest_events_total\{outcome="unprojected"\} [1-9]/)
    assert.match(
      body,
      /af_ingest_events_total\{outcome="rejected"\} 0/,
      'an event that was stored must not count against the ingestion loss objective',
    )
  })

  it('counts an environment once however many times its event is sent', async () => {
    // A code nothing else in this suite reports, so the series is this test's.
    const failed = {
      id: randomUUID(), type: 'environment.failed', envId: org.envId, sequence: 75,
      occurredAt: h.clock.now().toISOString(), payload: { code: 'AF-RUN-001' },
    }
    assert.equal((await sendEvents([failed])).status, 202)
    // The response was lost, so the engine sends the batch again, twice. That
    // is the ordinary case, and it happens most when something is already
    // going wrong, which is when the ratio this counter feeds is being read.
    assert.equal((await sendEvents([failed])).status, 202)
    assert.equal((await sendEvents([failed])).status, 202)

    // An event that was refused is not an environment that failed either.
    const refused = {
      id: randomUUID(), type: 'environment.failed', envId: org.envId, sequence: 76,
      occurredAt: new Date(h.clock.now().getTime() + 3 * 24 * 60 * 60 * 1000).toISOString(),
      payload: { code: 'AF-RUN-001' },
    }
    assert.equal((await sendEvents([refused])).status, 207)

    const body = await scrape()
    assert.match(
      body,
      /af_environment_outcomes_total\{code="AF-RUN-001",outcome="failed"\} 1\n/,
      'one failed environment was counted more than once',
    )
  })

  it('counts each entry of a batch by what happened to that entry', async () => {
    // The time to preview histogram has one series and other tests observe it,
    // so it is read before and after rather than expected to hold a number.
    const observed = (text: string) =>
      Number(/^af_environment_ready_seconds_count (\d+)$/m.exec(text)?.[1] ?? 0)
    const before = observed(await scrape())

    // Codes, states and a verdict nothing else in this suite reports, so every
    // other series read below is this test's.
    const about = { envId: org.envId, occurredAt: h.clock.now().toISOString() }
    const failed = {
      ...about, id: randomUUID(), type: 'environment.failed', sequence: 81,
      payload: { code: 'AF-RUN-002' },
    }
    const asleep = {
      ...about, id: randomUUID(), type: 'environment.sleeping', sequence: 82, payload: {},
    }
    const verdict = {
      ...about, id: randomUUID(), type: 'verdict.recorded', sequence: 83,
      payload: { run_id: 'r-flaky', workflow: 'checkout', value: 'flaky' },
    }
    const ready = {
      ...about, id: randomUUID(), type: 'environment.ready', sequence: 84,
      payload: { seconds: 120.5 },
    }
    assert.equal((await sendEvents([failed, asleep, verdict, ready])).status, 202)

    // The same four again, which is a resend, and behind them one event that
    // is refused and one that is new. Read backwards the outcomes are a
    // different list, so an entry counted by any outcome but its own fails.
    const refused = {
      id: randomUUID(), type: 'environment.failed', envId: org.envId, sequence: 85,
      occurredAt: new Date(h.clock.now().getTime() + 3 * 24 * 60 * 60 * 1000).toISOString(),
      payload: { code: 'AF-RUN-003' },
    }
    const queued = {
      ...about, id: randomUUID(), type: 'environment.queued', sequence: 86, payload: {},
    }
    const res = await sendEvents([failed, asleep, verdict, ready, refused, queued])
    assert.equal(res.status, 207)
    const { outcomes } = (await res.json()) as { outcomes: { status: string }[] }
    assert.deepEqual(
      outcomes.map((o) => o.status),
      ['duplicate', 'duplicate', 'duplicate', 'duplicate', 'rejected', 'accepted'],
    )

    const body = await scrape()
    assert.match(
      body,
      /af_environment_outcomes_total\{code="AF-RUN-002",outcome="failed"\} 1\n/,
      'the resent failure was counted as a second environment',
    )
    assert.doesNotMatch(body, /AF-RUN-003/, 'the refused event was counted as an environment')
    assert.match(
      body,
      /af_environment_transitions_total\{to_state="sleeping"\} 1\n/,
      'the resent transition was counted again',
    )
    assert.match(
      body,
      /af_environment_transitions_total\{to_state="queued"\} 1\n/,
      'the one new event in the batch was not counted exactly once',
    )
    assert.match(
      body,
      /af_run_verdicts_total\{verdict="flaky"\} 1\n/,
      'the resent verdict was counted again',
    )
    assert.equal(observed(body) - before, 1, 'the resent environment was timed again')
  })

  it('measures time to preview from the number the engine reported', async () => {
    await h.fetch('/v1/events', {
      method: 'POST',
      headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
      body: JSON.stringify({
        events: [{
          id: randomUUID(), type: 'environment.ready', envId: org.envId, sequence: 60,
          occurredAt: h.clock.now().toISOString(), payload: { seconds: 93.5 },
        }],
      }),
    })

    const body = await scrape()
    // The objective is a p95 under eight minutes, so there is a bucket boundary
    // at 480 exactly: a quantile estimated across a bucket that straddles the
    // target is an estimate of whether the target was met.
    assert.match(body, /af_environment_ready_seconds_bucket\{le="480.0"\} [1-9]/)
    assert.match(
      body,
      /af_environment_ready_seconds_bucket\{le="60.0"\} 0/,
      'a 93 second environment was counted in the under-a-minute bucket',
    )
  })

  it('counts a failure with the error code rather than the sentence', async () => {
    await h.fetch('/v1/events', {
      method: 'POST',
      headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
      body: JSON.stringify({
        events: [{
          id: randomUUID(), type: 'environment.failed', envId: org.envId, sequence: 70,
          occurredAt: h.clock.now().toISOString(),
          payload: { code: 'AF-DB-001', detail: 'a sentence written for a terminal' },
        }],
      }),
    })

    const body = await scrape()
    assert.match(
      body,
      /af_environment_outcomes_total\{code="AF-DB-001",outcome="failed"\} [1-9]/,
      'a dashboard can group by AF-DB-001; it cannot group by a sentence',
    )
    assert.doesNotMatch(body, /a sentence written for a terminal/,
      'the detail reached a metric label, which is unbounded cardinality and possibly a secret')
  })

  it('never makes a series out of a word an engine invented', async () => {
    // Three counters are labelled from an event: the failure code, the verdict
    // and the state entered. Every event here carries a value no engine sends
    // and a different one each time, which is what an engine token filling the
    // registry looks like. The registry is one per process and the process is
    // every organization's.
    const words = Array.from({ length: 5 }, (_, i) => `nobody-sends-this-${i}`)
    const now = h.clock.now().toISOString()
    const events = words.flatMap((word, i) => [
      {
        id: randomUUID(), type: 'environment.failed', envId: org.envId, sequence: 800 + i * 3,
        occurredAt: now, payload: { code: `code-${word}` },
      },
      {
        id: randomUUID(), type: 'verdict.recorded', envId: org.envId, sequence: 801 + i * 3,
        occurredAt: now, payload: { run_id: 'r1', workflow: 'checkout', value: `verdict-${word}` },
      },
      {
        id: randomUUID(), type: `environment.state-${word}`, envId: org.envId, sequence: 802 + i * 3,
        occurredAt: now, payload: {},
      },
    ])
    const res = await h.fetch('/v1/events', {
      method: 'POST',
      headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
      body: JSON.stringify({ events }),
    })
    assert.equal(res.status, 202)

    const body = await scrape()
    assert.ok(!body.includes('nobody-sends-this'), 'a word the sender made up reached a metric label')
    // Counted all the same, under the one series that stands for all of them.
    assert.match(body, /af_environment_outcomes_total\{code="unknown",outcome="failed"\} [1-9]/)
    assert.match(body, /af_run_verdicts_total\{verdict="unknown"\} [1-9]/)
    assert.match(body, /af_environment_transitions_total\{to_state="unknown"\} [1-9]/)
  })

  it('still labels what an engine really sends by name', async () => {
    // The other half of the test above: bounding the labels must not move the
    // series a real engine's events already land in. A verdict the runner can
    // reach, two states the engine announces, and the empty code the engine
    // sends for a failure that is not from its catalog.
    //
    // On a server of its own, so the three counters hold what this test sent
    // and nothing else, and every line can be asserted exactly.
    const own = await startApi()
    try {
      const now = own.clock.now().toISOString()
      const res = await own.fetch('/v1/events', {
        method: 'POST',
        headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
        body: JSON.stringify({
          events: [
            {
              id: randomUUID(), type: 'environment.failed', envId: org.envId, sequence: 900,
              occurredAt: now, payload: { code: '' },
            },
            {
              id: randomUUID(), type: 'verdict.recorded', envId: org.envId, sequence: 901,
              occurredAt: now, payload: { run_id: 'r1', workflow: 'checkout', value: 'flaky' },
            },
            {
              id: randomUUID(), type: 'environment.torn_down', envId: org.envId, sequence: 902,
              occurredAt: now, payload: {},
            },
          ],
        }),
      })
      assert.equal(res.status, 202)

      const body = await (await own.fetch('/metrics')).text()
      const lines = (metric: string) =>
        body.split('\n').filter((l) => l.startsWith(`${metric}{`)).sort()
      assert.deepEqual(lines('af_environment_outcomes_total'), [
        'af_environment_outcomes_total{code="",outcome="failed"} 1',
      ])
      assert.deepEqual(lines('af_run_verdicts_total'), [
        'af_run_verdicts_total{verdict="flaky"} 1',
      ])
      assert.deepEqual(lines('af_environment_transitions_total'), [
        'af_environment_transitions_total{to_state="failed"} 1',
        'af_environment_transitions_total{to_state="torn_down"} 1',
      ])
    } finally {
      await own.close()
    }
  })

  it('stops giving invented failure codes a series each once the counter is full', async () => {
    // Shaped like a catalog code, every one of them, so the shape does not stop
    // them and only the cap does. On a server of its own: the counters are per
    // server and this fills one, and on the shared server every test that
    // reported a code afterwards would find it counted as "other".
    const own = await startApi()
    try {
      const beyond = 40
      const codes = Array.from(
        { length: MAX_FAILURE_CODES + beyond },
        (_, i) => `AF-ZZ${Math.floor(i / 1000)}-${String(i % 1000).padStart(3, '0')}`,
      )
      const now = own.clock.now().toISOString()
      // In batches, because one request carries at most five hundred events.
      for (let at = 0; at < codes.length; at += 250) {
        const res = await own.fetch('/v1/events', {
          method: 'POST',
          headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
          body: JSON.stringify({
            events: codes.slice(at, at + 250).map((code, i) => ({
              id: randomUUID(), type: 'environment.failed', envId: org.envId, sequence: 2000 + at + i,
              occurredAt: now, payload: { code },
            })),
          }),
        })
        assert.equal(res.status, 202)
      }

      const body = await (await own.fetch('/metrics')).text()
      const series = body.split('\n').filter((l) => l.startsWith('af_environment_outcomes_total{'))
      assert.equal(
        series.length,
        MAX_FAILURE_CODES + 1,
        `${codes.length} invented codes made ${series.length} series`,
      )
      // Counted all the same: the ones past the cap are in the one series that
      // stands for all of them, so the failures still add up.
      assert.ok(
        series.includes(`af_environment_outcomes_total{code="other",outcome="failed"} ${beyond}`),
        `the codes past the cap were not counted as "other": ${series.filter((l) => l.includes('"other"')).join(' | ')}`,
      )
    } finally {
      await own.close()
    }
  })

  it('counts a refusal, because a metric that only sees successes cannot see a limit set too low', async () => {
    // The sign-in limit is the tightest on the server: one per second with a
    // burst of twenty, keyed by address.
    let refused = false
    for (let i = 0; i < 40 && !refused; i++) {
      const res = await h.fetch('/auth/github')
      if (res.status === 429) refused = true
    }
    assert.ok(refused, 'the rate limit did not engage, so this test proves nothing')

    const body = await scrape()
    assert.match(body, /af_rate_limited_total\{route="GET \/auth\/github"\} [1-9]/)
    assert.match(
      body,
      /af_http_requests_total\{route="GET \/auth\/github",status_class="4xx"\} [1-9]/,
      'a refused request was not counted at all, so an outage and a quiet afternoon look alike',
    )
  })
})

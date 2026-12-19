import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import {
  Counter,
  Gauge,
  Histogram,
  MAX_FAILURE_CODES,
  Registry,
  boundedLabel,
  createMetrics,
  failureCodeLabel,
  routeLabel,
  statusClass,
} from '../src/metrics.ts'

const here = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(here, '../../../..')
const rulesPath = path.join(repoRoot, 'observability/alerts/antifailure.rules.yml')
const dashboardPath = path.join(repoRoot, 'observability/dashboards/control-plane.json')
const catalogPath = path.join(repoRoot, 'engine/internal/errors/catalog.yaml')

// ---------------------------------------------------------------------------
// The drift check, which is the reason the rules and the dashboard live in this
// repository rather than in a Grafana someone clicked together.
//
// An alert on a metric that does not exist fires never. A panel querying a
// metric that does not exist draws an empty graph, and an empty graph reads as
// a quiet system rather than as a broken dashboard. Both failures are silent
// and both are only discovered by the incident they were written for. So the
// names are checked against the registry that actually produces them.
//
// This is the same guard as the one over the engine's control plane event
// vocabulary, and for the same reason: two artefacts that have to agree, in two
// formats, with nothing in either able to notice when they stop.
// ---------------------------------------------------------------------------

/** Every af_-prefixed identifier in a file, with the suffixes Prometheus adds to
 *  a histogram removed, since those are derived rather than declared. */
function metricNamesIn(text: string): Set<string> {
  const found = new Set<string>()
  for (const match of text.matchAll(/\baf_[a-z0-9_]+/g)) {
    found.add(match[0].replace(/_(bucket|sum|count)$/, ''))
  }
  return found
}

function exported(): Set<string> {
  return new Set(createMetrics('test').registry.names())
}

test('every metric an alert rule names is one the control plane exports', () => {
  const rules = readFileSync(rulesPath, 'utf8')
  const referenced = metricNamesIn(rules)
  assert.ok(referenced.size >= 6, `parsed only ${referenced.size} metric names out of the rules file`)

  const have = exported()
  const missing = [...referenced].filter((n) => !have.has(n)).sort()
  assert.deepEqual(
    missing,
    [],
    `observability/alerts/antifailure.rules.yml alerts on metrics nothing exports: ${missing.join(', ')}. ` +
      `An alert on a metric that does not exist fires never, and you find out during the outage it was written for.`,
  )
})

test('every metric a dashboard panel queries is one the control plane exports', () => {
  const dashboard = readFileSync(dashboardPath, 'utf8')
  const referenced = metricNamesIn(dashboard)
  assert.ok(referenced.size >= 6, `parsed only ${referenced.size} metric names out of the dashboard`)

  const have = exported()
  const missing = [...referenced].filter((n) => !have.has(n)).sort()
  assert.deepEqual(
    missing,
    [],
    `observability/dashboards/control-plane.json queries metrics nothing exports: ${missing.join(', ')}. ` +
      `A panel on a metric that does not exist draws an empty graph, which reads as a quiet system.`,
  )
})

test('the dashboard is valid JSON with a stable uid and a panel per objective', () => {
  const dashboard = JSON.parse(readFileSync(dashboardPath, 'utf8'))
  assert.equal(dashboard.uid, 'antifailure-control-plane', 'the uid is what makes a re-import an update')
  assert.ok(Array.isArray(dashboard.panels) && dashboard.panels.length > 5)
  for (const panel of dashboard.panels) {
    assert.ok(panel.title, `a panel with no title: ${JSON.stringify(panel).slice(0, 80)}`)
    assert.ok(panel.gridPos, `panel ${panel.title} has no position`)
    if (panel.type === 'row') continue
    assert.ok(
      Array.isArray(panel.targets) && panel.targets.length > 0,
      `panel ${panel.title} queries nothing`,
    )
    for (const target of panel.targets) {
      assert.ok(target.expr, `panel ${panel.title} has a target with no expression`)
    }
  }
})

test('every alert names a runbook, because an alert with no next step is a wake-up call', () => {
  const rules = readFileSync(rulesPath, 'utf8')
  const alerts = [...rules.matchAll(/- alert: (\w+)/g)].map((m) => m[1])
  assert.ok(alerts.length >= 6, `found only ${alerts.length} alerts`)

  // Split on the alert boundary so each block is checked on its own rather than
  // the file being checked as a whole, which would pass on one runbook.
  const blocks = rules.split(/- alert: /).slice(1)
  assert.equal(blocks.length, alerts.length)
  for (const [i, block] of blocks.entries()) {
    assert.match(
      block,
      /runbook: https:\/\/antifailure\.dev\/docs\/self-hosting\/operations/,
      `${alerts[i]} has no runbook link`,
    )
    assert.match(block, /severity: (page|ticket)/, `${alerts[i]} has no severity`)
    assert.match(block, /summary:/, `${alerts[i]} has no summary`)
  }
})

// ---------------------------------------------------------------------------
// The exposition format. Getting it wrong is not a crash, it is a scrape that
// silently drops the malformed lines, so the format is asserted rather than
// eyeballed.
// ---------------------------------------------------------------------------

test('a counter renders in the text exposition format', () => {
  const c = new Counter('af_test_total', 'A counter.')
  c.inc({ outcome: 'accepted' })
  c.inc({ outcome: 'accepted' })
  c.inc({ outcome: 'rejected' }, 3)

  const out = c.render()
  assert.match(out, /^# HELP af_test_total A counter\.$/m)
  assert.match(out, /^# TYPE af_test_total counter$/m)
  assert.match(out, /^af_test_total\{outcome="accepted"\} 2$/m)
  assert.match(out, /^af_test_total\{outcome="rejected"\} 3$/m)
})

test('label values and help text are escaped, so one odd character cannot break a scrape', () => {
  const c = new Counter('af_test_total', 'Quotes " and a\nnewline.')
  c.inc({ route: 'GET /a"b\\c', note: 'line\nbreak' })

  const out = c.render()
  assert.match(out, /# HELP af_test_total Quotes " and a\\nnewline\./)
  assert.ok(out.includes('route="GET /a\\"b\\\\c"'), out)
  assert.ok(out.includes('note="line\\nbreak"'), out)
})

test('histogram buckets are cumulative, which is the only shape histogram_quantile can read', () => {
  const h = new Histogram('af_test_seconds', 'A histogram.', [1, 5, 10])
  h.observe(0.5)
  h.observe(3)
  h.observe(7)
  h.observe(100)

  const out = h.render()
  assert.match(out, /^af_test_seconds_bucket\{le="1.0"\} 1$/m)
  assert.match(out, /^af_test_seconds_bucket\{le="5.0"\} 2$/m, 'le="5" must include the 0.5 and the 3')
  assert.match(out, /^af_test_seconds_bucket\{le="10.0"\} 3$/m)
  assert.match(out, /^af_test_seconds_bucket\{le="\+Inf"\} 4$/m, '+Inf is every observation')
  assert.match(out, /^af_test_seconds_sum 110.5$/m)
  assert.match(out, /^af_test_seconds_count 4$/m)
})

test('a bucket boundary is inclusive, because le means less than or equal', () => {
  const h = new Histogram('af_test_seconds', 'A histogram.', [1])
  h.observe(1)
  assert.match(h.render(), /^af_test_seconds_bucket\{le="1.0"\} 1$/m)
})

test('bounds are sorted even when they are declared out of order', () => {
  const h = new Histogram('af_test_seconds', 'A histogram.', [10, 1, 5])
  h.observe(3)
  const lines = h
    .render()
    .split('\n')
    .filter((l) => l.includes('_bucket') && !l.includes('+Inf'))
  assert.deepEqual(
    lines.map((l) => l.match(/le="([^"]+)"/)?.[1]),
    ['1.0', '5.0', '10.0'],
  )
})

test('a gauge is set rather than accumulated', () => {
  const g = new Gauge('af_test_info', 'A gauge.')
  g.set(1, { version: 'v0.1.1' })
  g.set(1, { version: 'v0.1.1' })
  const lines = g.render().split('\n').filter((l) => l.startsWith('af_test_info'))
  assert.equal(lines.length, 1, 'setting twice is one series, not two')
  assert.match(lines[0] ?? '', /af_test_info\{version="v0\.1\.1"\} 1/)
})

test('the registry renders every metric and ends with a newline', () => {
  const r = new Registry()
  r.register(new Counter('af_a_total', 'a'))
  r.register(new Gauge('af_b', 'b'))
  const out = r.render()
  assert.ok(out.includes('af_a_total'))
  assert.ok(out.includes('af_b'))
  assert.ok(out.endsWith('\n'), 'the format requires a trailing newline')
})

test('two servers do not share counters', () => {
  const first = createMetrics('test')
  const second = createMetrics('test')
  first.httpRequests.inc({ route: 'GET /health', status_class: '2xx' })
  assert.equal(first.httpRequests.get({ route: 'GET /health', status_class: '2xx' }), 1)
  assert.equal(
    second.httpRequests.get({ route: 'GET /health', status_class: '2xx' }),
    0,
    'module level counters would make one test pass because of another',
  )
})

// ---------------------------------------------------------------------------
// Label cardinality. A metrics endpoint that grows with the requests it serves
// is the largest object in the process by the end of the week.
// ---------------------------------------------------------------------------

test('an undeclared path becomes one bucket rather than one series per path', () => {
  const declared = ['GET /health', 'GET /v1/environments/:envId', 'POST /trpc/*']

  assert.equal(routeLabel('get', '/health', declared), 'GET /health')
  assert.equal(routeLabel('POST', '/health', declared), 'POST other', 'the method is part of it')
  assert.equal(routeLabel('GET', '/nothing/declared', declared), 'GET other')

  // The one that matters. Both of these match a declared pattern, and if the
  // label were the path rather than the pattern they would be two series that
  // look bounded.
  assert.equal(routeLabel('GET', '/v1/environments/9f3c1a', declared), 'GET /v1/environments/:envId')
  assert.equal(routeLabel('GET', '/v1/environments/22b0ff', declared), 'GET /v1/environments/:envId')

  assert.equal(routeLabel('POST', '/trpc/environments.list', declared), 'POST /trpc/*')
  assert.equal(routeLabel('POST', '/trpc/runs.get', declared), 'POST /trpc/*')
})

test('a word an engine wrote is a label only when the control plane knows the word', () => {
  const verdicts = new Set(['pass', 'fail'])
  assert.equal(boundedLabel('pass', verdicts), 'pass')
  assert.equal(boundedLabel('fail', verdicts), 'fail')
  // Everything else is one series, whatever it says and whatever it is.
  for (const notAWord of [
    'passed-with-flying-colours',
    'PASS',
    ' pass',
    'pass\n',
    '',
    // Names every object answers to, which a lookup in a plain object would
    // have found and a lookup in a set does not.
    'constructor',
    '__proto__',
    undefined,
    null,
    7,
    ['pass'],
    { toString: () => 'pass' },
  ]) {
    assert.equal(boundedLabel(notAWord, verdicts), 'unknown', `${JSON.stringify(notAWord)} became a label`)
  }
})

test('a failure code is a label only when it is shaped like one', () => {
  const outcomes = new Counter('af_test_outcomes_total', 'help')
  assert.equal(failureCodeLabel('AF-DB-001', outcomes), 'AF-DB-001')
  assert.equal(failureCodeLabel('AF-EE-012', outcomes), 'AF-EE-012')

  for (const notACode of [
    'a sentence written for a terminal',
    // A code with something after it, and a code with something before it. The
    // pattern is anchored at both ends, and each of these is what one missing
    // anchor lets through.
    'AF-DB-001 and then the rest of a stack trace',
    'the rest of a stack trace and then AF-DB-001',
    'AF-DB-001\n',
    'AF-DB-001\nAF-DB-002',
    ' AF-DB-001',
    'af-db-001',
    'AF-DB-1',
    'AF-DB-0001',
    'AF-D-001',
    'AF--001',
    'AF-DB-\u0660\u0660\u0661',
    `AF-${'A'.repeat(4000)}-001`,
    'unknown',
    'other',
    undefined,
    null,
    404,
    ['AF-DB-001'],
    { toString: () => 'AF-DB-001' },
  ]) {
    assert.equal(
      failureCodeLabel(notACode, outcomes),
      'unknown',
      `${JSON.stringify(notACode)?.slice(0, 40)} became a label`,
    )
  }
})

test('the empty code an engine sends for a failure that has none is labelled as it always was', () => {
  // codeOf in engine/internal/env/env.go returns the empty string for an error
  // that is not from the catalog, and environment.failed carries it. That is a
  // real engine's event, so its label does not move: one value, however often
  // it arrives, and a panel already grouping by it keeps its series.
  const outcomes = new Counter('af_test_outcomes_total', 'help')
  assert.equal(failureCodeLabel('', outcomes), '')

  // Full or not. The cap is for values a sender can vary, and this is not one.
  for (let i = 0; i < MAX_FAILURE_CODES; i++) {
    outcomes.inc({ outcome: 'failed', code: `AF-ZZ-${String(i).padStart(3, '0')}` })
  }
  assert.equal(failureCodeLabel('', outcomes), '')
})

test('well-shaped codes stop becoming new series once the counter is full', () => {
  const outcomes = new Counter('af_test_outcomes_total', 'help')
  const count = (code: unknown) =>
    outcomes.inc({ outcome: 'failed', code: failureCodeLabel(code, outcomes) })

  // A sender inventing a well-shaped code per event, which the shape alone
  // does not bound: there are millions of them.
  const invented = (i: number) =>
    `AF-X${String(Math.floor(i / 1000)).padStart(2, '0')}-${String(i % 1000).padStart(3, '0')}`
  for (let i = 0; i < MAX_FAILURE_CODES * 3; i++) count(invented(i))

  assert.equal(
    outcomes.size,
    MAX_FAILURE_CODES + 1,
    `${MAX_FAILURE_CODES * 3} invented codes made ${outcomes.size} series`,
  )
  // Nothing was lost: what did not get a series of its own was still counted.
  assert.equal(outcomes.get({ outcome: 'failed', code: 'other' }), MAX_FAILURE_CODES * 2)

  // A code that already has a series keeps counting under its own name.
  count(invented(0))
  assert.equal(outcomes.get({ outcome: 'failed', code: invented(0) }), 2)

  // And the three values no sender can vary are still counted under their own
  // names, which is the whole of what a full counter can still grow by.
  count('')
  count('not a code')
  outcomes.inc({ outcome: 'ready' })
  assert.equal(outcomes.get({ outcome: 'failed', code: '' }), 1)
  assert.equal(outcomes.get({ outcome: 'failed', code: 'unknown' }), 1)
  assert.equal(outcomes.get({ outcome: 'ready' }), 1)
  for (let i = 0; i < MAX_FAILURE_CODES; i++) count(invented(MAX_FAILURE_CODES * 3 + i))
  assert.equal(outcomes.size, MAX_FAILURE_CODES + 4)
})

/** Every code the engine's catalog declares, read as whatever follows "code:"
 *  rather than by the shape under test, so an entry that stopped fitting the
 *  shape is found rather than skipped. */
function catalogCodes(): string[] {
  const catalog = readFileSync(catalogPath, 'utf8')
  return [...catalog.matchAll(/^\s*- code:\s*["']?([^"'\s#]+)/gm)].map((m) => m[1] ?? '')
}

test('every code in the engine catalog is counted under its own name', () => {
  // The catalog is the engine's and the shape is written here, in another
  // language, with nothing in either able to notice when they stop agreeing. A
  // code the shape refuses would be counted as "unknown" from the release that
  // introduced it, and the runbook for a failing creation objective starts by
  // breaking the count down by code.
  const codes = catalogCodes()
  assert.ok(codes.length >= 200, `parsed only ${codes.length} codes out of the catalog`)
  assert.equal(new Set(codes).size, codes.length, 'the catalog was parsed into repeated codes')

  const outcomes = new Counter('af_test_outcomes_total', 'help')
  const refused = codes.filter((code) => failureCodeLabel(code, outcomes) !== code)
  assert.deepEqual(
    refused,
    [],
    `engine/internal/errors/catalog.yaml declares codes the control plane would not label by name: ${refused.join(', ')}. ` +
      'Widen FAILURE_CODE in web/apps/api/src/metrics.ts so it accepts them.',
  )
})

test('the counter has room for every code in the catalog twice over', () => {
  // Once for the catalog as it is and once for the codes of the engines still
  // running that it no longer lists. Past the cap a real code is counted as
  // "other", silently, so the margin is held here rather than in a comment.
  const codes = catalogCodes()
  assert.ok(codes.length >= 200, `parsed only ${codes.length} codes out of the catalog`)
  assert.ok(
    codes.length * 2 <= MAX_FAILURE_CODES,
    `The catalog declares ${codes.length} codes and MAX_FAILURE_CODES is ${MAX_FAILURE_CODES}. ` +
      'Raise it in web/apps/api/src/metrics.ts to at least twice the catalog.',
  )

  // And all of them at once, each under its own name, on one counter.
  const outcomes = new Counter('af_test_outcomes_total', 'help')
  for (const code of codes) outcomes.inc({ outcome: 'failed', code: failureCodeLabel(code, outcomes) })
  assert.equal(outcomes.get({ outcome: 'failed', code: 'other' }), 0)
  assert.equal(outcomes.size, codes.length)
})

test('statuses collapse to a class', () => {
  assert.equal(statusClass(200), '2xx')
  assert.equal(statusClass(204), '2xx')
  assert.equal(statusClass(302), '3xx')
  assert.equal(statusClass(404), '4xx')
  assert.equal(statusClass(429), '4xx')
  assert.equal(statusClass(500), '5xx')
  assert.equal(statusClass(503), '5xx')
})

// A guard on the guards: if the extraction found nothing, every drift test
// above would pass while checking nothing at all.
test('the metric name extraction actually finds names', () => {
  const found = metricNamesIn('rate(af_http_requests_total[5m]) af_environment_ready_seconds_bucket')
  assert.deepEqual([...found].sort(), ['af_environment_ready_seconds', 'af_http_requests_total'])
})

// A page counts as inspected only when every check of it ended with an answer.
// What is not found on such a page any more is called fixed, so a check that
// gave up, was never begun, or did not say the same twice has to take its page
// off that list.

import assert from 'node:assert/strict'
import { createServer } from 'node:http'
import { test } from 'node:test'
import type { AddressInfo } from 'node:net'
import { checksCut, checksEnd, inspectionTimes, inspectUI, walksFor } from '../src/ui/inspect.ts'

const PROFILE = '<h1>Home</h1><p><button id="e" onclick="document.getElementById(\'d\').hidden=false">Edit profile</button></p><div id="d" hidden><h2>Your profile</h2><p><label>Name <input name="n"></label></p><p><button onclick="document.getElementById(\'d\').hidden=true">Close profile</button></p></div>'

const shell = (body: string) => `<!doctype html><html lang="en"><head><title>Shop</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"></head><body style="font:16px sans-serif">${body}</body></html>`
/** Two pages, each made before anybody asks. Nothing of what is asked for is in an answer. */
const TWO = new Map(['/a', '/b'].map((p) => [p, shell(PROFILE.replace('Home', `Page ${p}`))]))
const NONE = shell('<h1>Page not found</h1>')

/** Inspects one page. `home` is told how often the page was asked for. */
async function inspect(home: (load: number) => string, maxMs: number, more: { leastWalksMs?: number; maxWalks?: number; moreMs?: number; finishMs?: number } = {}) {
  let loads = 0
  const server = createServer((q, r) => {
    const found = q.url === '/'
    r.writeHead(found ? 200 : 404, { 'content-type': 'text/html' })
    r.end(`<!doctype html><html lang="en"><head><title>Shop</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"></head><body style="font:16px sans-serif">${found ? home(++loads) : '<h1>Page not found</h1>'}</body></html>`)
  })
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok))
  try {
    const { maxWalks = 1, moreMs, ...options } = more
    const report = await inspectUI({ baseURL: `http://127.0.0.1:${(server.address() as AddressInfo).port}`, artifacts: '/tmp', personas: [], ...options, doc: { seed: 's', users: 0, maxWalks, maxMs, ...(moreMs === undefined ? {} : { moreMs }) } })
    return { inspected: [...report.inspected], missing: report.missing.join('\n'), defects: report.findings.filter((f) => f.severity === 'defect').map((f) => f.kind as string), loads, walks: report.walks, took: report.durationMs }
  } finally { server.closeAllConnections(); server.close() }
}

test('a page with a check that gave up is not inspected', { timeout: 120_000 }, async () => {
  // What is behind the button cannot be reached in the dark, and only there.
  const got = await inspect(() => `${PROFILE}<script>if(matchMedia("(prefers-color-scheme: dark)").matches)document.getElementById("e").remove()</script>`, 90_000)
  assert.match(got.missing, /Did not finish \/ in the dark/)
  assert.deepEqual(got.inspected, [])
})

test('a page with a check the time did not reach is not inspected', { timeout: 120_000 }, async () => {
  const got = await inspect(() => PROFILE, 6_000)
  assert.match(got.missing, /The time ran out before/)
  assert.deepEqual(got.inspected, [])
})

test('the map and the checks can finish after the first time is up', { timeout: 150_000 }, async () => {
  const got = await inspect(() => PROFILE, 6_000, { moreMs: 90_000, finishMs: 0 })
  assert.doesNotMatch(got.missing, /The time ran out|Did not finish/)
  assert.deepEqual(got.inspected, ['/'], got.missing)
  assert.equal(got.walks.taken, 1)

  const short = await inspect(() => PROFILE, 1, { moreMs: 1 })
  assert.match(short.missing, /^The time ran out before the map .*set ui\.duration in antifailure\.yaml/m)
  assert.match(short.missing, /^The time ran out before \d+ of \d+ checks, .*set ui\.duration in antifailure\.yaml/m)
  assert.deepEqual(short.inspected, [])
})

test('only the page checks get the longer time', () => {
  const times = inspectionTimes(1_000, 180_000, 540_000)
  assert.equal(times.mapEnd(11_000), 62_000)
  assert.equal(times.restOfMap(61_000), 145_000)
  assert.equal(times.end, 721_000)
  assert.equal(inspectionTimes(0, 1, 1).end, 2)
  assert.equal(checksEnd(62_000, times.end, 30_000), 691_000)
  assert.equal(checksEnd(62_000, times.end), 631_000)
  assert.equal(times.afterChecks(141_000), 181_000)
  assert.equal(times.afterChecks(171_000), 201_000)
  assert.equal(times.afterChecks(201_000), 231_000)
  assert.equal(inspectionTimes(1_000, 180_000).afterChecks(201_000), 181_000)
})

test('the walks do not fill the extra time on a small app', { timeout: 150_000 }, async () => {
  const got = await inspect(() => PROFILE, 60_000, { moreMs: 540_000, maxWalks: 100_000 })
  assert.deepEqual(got.inspected, ['/'], got.missing)
  assert.ok(got.walks.taken > 0)
  assert.ok(got.took < 90_000, `it took ${got.took} ms`)
})

test('a page with a defect that was seen once is not inspected', { timeout: 300_000 }, async () => {
  // The button does nothing until the page was asked for so many times.
  const page = (dead: number) => (load: number) => `<h1>Home</h1><p><button ${load > dead ? 'onclick="document.getElementById(\'s\').textContent=\'Saved \'+Date.now()"' : ''}>Save</button></p><p id="s" role="status"></p>`
  const good = await inspect(page(0), 60_000)
  assert.deepEqual(good.inspected, ['/'], `the control: ${good.missing}`)
  // The second try comes last, and how many loads are before it depends on how
  // many checks this machine runs side by side.
  for (const back of [4, 3, 5, 2, 6, 1, 7, 0, 8]) {
    const got = await inspect(page(good.loads - back), 60_000)
    if (!got.missing.includes('was seen once')) continue
    assert.deepEqual(got.inspected, [])
    return
  }
  assert.fail('no run saw the button do nothing the first time and work the second')
})

// A machine that is slow had no time for the second try, and a dead button of the change was not reported.
test('a defect on a changed page whose second try had no time is reported, and the page is not inspected', { timeout: 600_000 }, async () => {
  const dead = '<h1>Home</h1><p><button>Save</button></p>'
  const long = await inspect(() => dead, 1_000, { moreMs: 89_000 })
  assert.ok(long.defects.includes('dead_control'), `the control: with time for both it is a defect: ${long.missing}`)
  assert.doesNotMatch(long.missing, /second try/)
  // How much time is enough for the first try and not for the second depends on the machine.
  for (const maxMs of [12_500, 15_000, 18_000, 22_000, 27_000, 33_000, 40_000, 10_000, 8_000]) {
    const short = await inspect(() => dead, maxMs)
    if (!/^Did not finish the second try of .*dead control was seen once/m.test(short.missing)) continue
    assert.match(short.missing, /^Did not finish the second try of .*: (?:there was no time left for it|the time for it ran out)\. Reported all the same, because the page is one of this change: .*dead control was seen once on \/ \("Save"\)/m)
    assert.deepEqual([short.defects.includes('dead_control'), short.inspected], [true, []])
    return
  }
  assert.fail('no run had time for the first try and not for the second')
})

// History called an old error repaired when its button had only not been pressed.
// A change to many pages had no answer, because the map may use a part of the time only. The
// walks that no answer needs had the rest.
test('what the map had no time for is asked again in the time that is left, on the pages of the change only', { timeout: 300_000 }, async () => {
  const run = async (hold: number, changed: string[], maxMs = 80_000, moreMs = 0) => {
    let loads = 0
    const server = createServer((q, r) => {
      const wait = q.url === '/a' && ++loads === 2 ? hold : 0 // the first is the look at the start, the second is the map
      const page = TWO.get(q.url ?? ''); setTimeout(() => { r.writeHead(page ? 200 : 404, { 'content-type': 'text/html' }); r.end(page ?? NONE) }, wait)
    })
    await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok))
    try {
      const got = await inspectUI({ baseURL: `http://127.0.0.1:${(server.address() as AddressInfo).port}`, artifacts: '/tmp', personas: [], doc: { seed: 's', users: 0, maxWalks: 0, conditions: [], startPaths: ['/a', '/b'], changed, maxMs, moreMs } })
      return { inspected: [...got.inspected].sort(), missing: got.missing.join('\n') }
    } finally { server.closeAllConnections(); server.close() }
  }
  assert.deepEqual((await run(0, ['/b'])).inspected, ['/a', '/b'], 'the control: with time for the map both are')
  const got = await run(26_000, ['/b'])
  assert.deepEqual(got.inspected, ['/b'], got.missing)
  assert.match(got.missing, /The time ran out with 1 known action never taken/)
  assert.doesNotMatch(got.missing, /before the map had taken/)
  const never = await run(0, ['/b'], 1, 1)
  assert.deepEqual(never.inspected, [], never.missing)
  assert.match(never.missing, /^The time ran out before the map had taken 1 known action on the changed pages, starting with \/b/m)
  const longer = await run(0, ['/b'], 1, 120_000)
  assert.deepEqual(longer.inspected, ['/b'], longer.missing)
  assert.match(longer.missing, /The time ran out with 1 known action never taken/)
  assert.doesNotMatch(longer.missing, /The time ran out before|Did not finish/)
})

/** Inspects pages of which some are slow. `wait` is told the address and how often it was asked for. */
async function slowly(pages: ReadonlyMap<string, string>, wait: (url: string, load: number) => number, doc: { startPaths: string[]; changed: string[]; maxMs: number; maxPages?: number }) {
  const loads = new Map<string, number>()
  const server = createServer((q, r) => {
    const url = q.url ?? ''; const load = (loads.get(url) ?? 0) + 1; loads.set(url, load)
    const page = pages.get(url); setTimeout(() => { r.writeHead(page ? 200 : 404, { 'content-type': 'text/html' }); r.end(page ?? NONE) }, wait(url, load))
  })
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok))
  try {
    const got = await inspectUI({ baseURL: `http://127.0.0.1:${(server.address() as AddressInfo).port}`, artifacts: '/tmp', personas: [], doc: { seed: 's', users: 0, maxWalks: 0, conditions: [], ...doc } })
    return { inspected: [...got.inspected].sort(), missing: got.missing.join('\n') }
  } finally { server.closeAllConnections(); server.close() }
}

// The list of pages to check was made before the map was finished. A page of the change that
// was found later stood in the report as seen, and nothing had checked it.
test('a changed page that the map finds late is checked as well, or named', { timeout: 300_000 }, async () => {
  const pages = new Map([['/a', shell(PROFILE.replace('Home', 'Page /a').replace('</h2>', '</h2><p><a href="/c">Orders</a></p>'))], ['/c', shell('<h1>Orders</h1><p>No orders yet.</p>')]])
  const hold = (url: string, load: number) => (url === '/a' && load === 2 ? 26_000 : 0)
  const doc = { startPaths: ['/a'], changed: ['/a', '/c'], maxMs: 80_000 }
  const [got, full] = await Promise.all([slowly(pages, hold, doc), slowly(pages, hold, { ...doc, maxPages: 2 })])
  assert.ok(got.inspected.includes('/c'), `${got.inspected} ${got.missing}`)
  assert.ok(!full.inspected.includes('/c'), 'the control: there is no place for it')
  assert.match(full.missing, /^1 changed state was found late and not inspected, because the limit is 2: \/c/m)
})

test('the other pages do not use up the time a changed page still needs', { timeout: 300_000 }, async () => {
  const hold = (url: string, load: number) => (url === '/b' && load === 2 ? 28_000 : url === '/a' && load > 2 ? 12_000 : 0)
  const got = await slowly(TWO, hold, { startPaths: ['/a', '/b'], changed: ['/b'], maxMs: 88_000 })
  assert.match(got.missing, /Did not finish .*\/a: the time for it ran out|The time ran out before \d+ of \d+ checks, starting with \/a/, 'the control: the other page filled its time')
  assert.doesNotMatch(got.missing, /before the map had taken/)
  assert.ok(got.inspected.includes('/b'), got.missing)
})

test('the first check left for another page is its short look, and it is said', { timeout: 200_000 }, async () => {
  // One check of the changed page gets no answer, twice for half a minute. All the others of
  // that page have begun by then, and the time for other pages is over when it gives up.
  let held = 0
  const server = createServer((q, r) => {
    const page = TWO.get(q.url ?? '')
    if (q.url === '/a' && /iPhone/.test(q.headers['user-agent'] ?? '') && (held === 0 || Date.now() - held > 29_000)) { held ||= Date.now(); return }
    r.writeHead(page ? 200 : 404, { 'content-type': 'text/html' }); r.end(page ?? NONE)
  })
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok))
  try {
    const got = await inspectUI({ baseURL: `http://127.0.0.1:${(server.address() as AddressInfo).port}`, artifacts: '/tmp', personas: [], doc: { seed: 's', users: 0, maxWalks: 0, conditions: [], startPaths: ['/a', '/b'], changed: ['/a'], maxMs: 80_000 } })
    assert.match(got.missing.join('\n'), /The time ran out before \d+ of \d+ checks, starting with \/b on laptop\./)
  } finally { server.closeAllConnections(); server.close() }
})

// Of sixteen minutes, a third was kept for the crowd and the walks, which fill whatever
// they get, while 70 of 261 checks of a real application were never begun.
test('the crowd and the walks get their time, and never much of it from the checks', () => {
  assert.equal(checksEnd(0, 669_000), 579_000)
  assert.equal(checksEnd(0, 60_000), 42_000)
  assert.equal(checksEnd(5_000, 65_000), 47_000)
  assert.equal(checksCut(579_000, 669_000), 624_000, 'one begun last has time to end')
  assert.equal(checksCut(42_000, 60_000), 57_000, 'a short time is not run past')
  assert.equal(checksCut(639_000, 669_000), 654_000, 'the report is still written')
})

// The page checks of our console need 24 minutes on a slow machine and 11 on a fast one.
// The walks took what was left, so the fast one would have taken 24 as well.
test('the longer walks end after five minutes or a third of the time', () => {
  const minutes = (left: number, whole: number) => walksFor(left * 60_000, whole * 60_000) / 60_000
  assert.equal(minutes(13, 24), 8, 'a fast machine ends early')
  assert.equal(minutes(1, 24), 1, 'a slow one stops when the time is up')
  assert.equal(minutes(-1, 24), 0)
  assert.equal(minutes(2, 3), 2, 'three minutes are used to the end, as before')
  assert.equal(minutes(9, 10), 5, 'never less than five')
  assert.equal(minutes(50, 60), 20, 'who gives an hour gets long walks')
})

test('an inspection whose walks were ended is finished, and early', { timeout: 200_000 }, async () => {
  const got = await inspect(() => PROFILE, 120_000, { leastWalksMs: 5_000, maxWalks: 100_000 })
  assert.equal(got.walks.ended, 'budget', 'the walks were ended and did not run out')
  assert.ok(got.walks.taken > 0)
  assert.ok(got.took < 105_000, `it took ${got.took} ms of 120000`)
  assert.doesNotMatch(got.missing, /Did not finish|The time ran out before/)
  assert.deepEqual(got.inspected, ['/'], got.missing)
})

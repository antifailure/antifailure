// A page counts as inspected only when every check of it ended with an answer.
// What is not found on such a page any more is called fixed, so a check that
// gave up, was never begun, or did not say the same twice has to take its page
// off that list.

import assert from 'node:assert/strict'
import { createServer } from 'node:http'
import { test } from 'node:test'
import type { AddressInfo } from 'node:net'
import { checksCut, checksEnd, inspectUI, walksFor } from '../src/ui/inspect.ts'

const PROFILE = '<h1>Home</h1><p><button id="e" onclick="document.getElementById(\'d\').hidden=false">Edit profile</button></p><div id="d" hidden><h2>Your profile</h2><p><label>Name <input name="n"></label></p><p><button onclick="document.getElementById(\'d\').hidden=true">Close profile</button></p></div>'

/** Inspects one page. `home` is told how often the page was asked for. */
async function inspect(home: (load: number) => string, maxMs: number, more: { leastWalksMs?: number; maxWalks?: number } = {}) {
  let loads = 0
  const server = createServer((q, r) => {
    const found = q.url === '/'
    r.writeHead(found ? 200 : 404, { 'content-type': 'text/html' })
    r.end(`<!doctype html><html lang="en"><head><title>Shop</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"></head><body style="font:16px sans-serif">${found ? home(++loads) : '<h1>Page not found</h1>'}</body></html>`)
  })
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok))
  try {
    const report = await inspectUI({ baseURL: `http://127.0.0.1:${(server.address() as AddressInfo).port}`, artifacts: '/tmp', personas: [], ...(more.leastWalksMs === undefined ? {} : { leastWalksMs: more.leastWalksMs }), doc: { seed: 's', users: 0, maxWalks: more.maxWalks ?? 1, maxMs } })
    return { inspected: [...report.inspected], missing: report.missing.join('\n'), loads, walks: report.walks, took: report.durationMs }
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
  assert.deepEqual(got.inspected, ['/'])
})

// A page counts as inspected only when every check of it ended with an answer.
// What is not found on such a page any more is called fixed, so a check that
// gave up, was never begun, or did not say the same twice has to take its page
// off that list.

import assert from 'node:assert/strict'
import { createServer } from 'node:http'
import { test } from 'node:test'
import type { AddressInfo } from 'node:net'
import { checksCut, checksEnd, inspectUI } from '../src/ui/inspect.ts'

const PROFILE = '<h1>Home</h1><p><button id="e" onclick="document.getElementById(\'d\').hidden=false">Edit profile</button></p><div id="d" hidden><h2>Your profile</h2><p><label>Name <input name="n"></label></p><p><button onclick="document.getElementById(\'d\').hidden=true">Close profile</button></p></div>'

/** Inspects one page. `home` is told how often the page was asked for. */
async function inspect(home: (load: number) => string, maxMs: number) {
  let loads = 0
  const server = createServer((q, r) => {
    const found = q.url === '/'
    r.writeHead(found ? 200 : 404, { 'content-type': 'text/html' })
    r.end(`<!doctype html><html lang="en"><head><title>Shop</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"></head><body style="font:16px sans-serif">${found ? home(++loads) : '<h1>Page not found</h1>'}</body></html>`)
  })
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok))
  try {
    const report = await inspectUI({ baseURL: `http://127.0.0.1:${(server.address() as AddressInfo).port}`, artifacts: '/tmp', personas: [], doc: { seed: 's', users: 0, maxWalks: 1, maxMs } })
    return { inspected: [...report.inspected], missing: report.missing.join('\n'), loads }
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

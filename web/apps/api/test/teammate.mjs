// Run after building the console, with the local test Postgres and Chrome:
// node --test web/apps/api/test/teammate.mjs
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { once } from 'node:events'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { getRequestListener } from '@hono/node-server'
import { connect, findBrowser, launch, sleep } from '../../../../console/test/browser.mjs'
import { adminUrl, dropOrg, seedOrg, signInWithNoOrganization, startApi } from './harness.ts'
import { recordingRun } from './recording-fixture.ts'

const film = readFileSync(new URL('../../../../console/test/recording-fixture.webm', import.meta.url))
const consoleDir = fileURLToPath(new URL('../../../../console/out/', import.meta.url))

test('a teammate can open the shared recording after signing in', async (t) => {
  assert.ok(['localhost', '127.0.0.1', '[::1]'].includes(new URL(adminUrl).hostname))
  const server = createServer().listen(0, '127.0.0.1')
  t.after(() => server.close())
  await once(server, 'listening')
  const base = 'http://127.0.0.1:' + server.address().port
  const h = await startApi({ consoleDir, appBaseUrl: base, hostedRequiredPlan: 'enterprise' })
  const orgs = []
  t.after(async () => {
    try {
      for (const org of orgs) await dropOrg(h.admin, org.orgId)
    } finally {
      await h.close()
    }
  })
  // Session cookies need to be current on the browser clock too.
  h.clock.advance(Date.now() - h.clock.now().getTime())
  server.on('request', getRequestListener(h.app.fetch))
  const binary = findBrowser()
  assert.ok(binary, 'Set AF_CHROME to a Chrome executable')
  const browser = await launch(binary)
  t.after(() => browser.close())
  const client = await connect(browser.endpoint)
  const other = await seedOrg(h.admin, 'other')
  orgs.push(other)
  const team = await seedOrg(h.admin, 'shop')
  orgs.push(team)
  await h.admin`UPDATE organizations SET plan = 'enterprise' WHERE id = ${team.orgId}`

  for (const [role, choose, at] of [
    ['viewer', false, 0], ['member', false, 5], ['admin', false, 6],
    ['viewer', true, 6.4], ['member', true, 0],
  ]) {
    await t.test(`${role}, ${choose ? 'two organizations' : 'one organization'}, second ${at}`, async (trial) => {
      h.clock.advance(5000)
      const run = await recordingRun(h, team, film)
      const response = await run.upload()
      assert.ok(response.ok, 'upload: ' + response.status)
      const { watch, id } = await response.json()
      await h.admin`UPDATE runs SET state = 'failed', finished_at = now() WHERE id = ${run.row}`
      const link = new URL(watch)
      assert.equal(link.origin, base)
      if (at) link.searchParams.set('at', at)
      const { userId, email } = await signInWithNoOrganization(h, role)
      trial.after(async () => { await h.admin`DELETE FROM users WHERE id = ${userId}` })
      for (const org of choose ? [other, team] : [team]) {
        await h.admin`INSERT INTO members (org_id, user_id, role, source)
          VALUES (${org.orgId}, ${userId}, ${role}, 'manual')`
      }

      const { browserContextId } = await client.send('Target.createBrowserContext')
      trial.after(() => client.send('Target.disposeBrowserContext', { browserContextId }))
      const { targetId } = await client.send('Target.createTarget', { url: 'about:blank', browserContextId })
      const { sessionId } = await client.send('Target.attachToTarget', { targetId, flatten: true })
      const send = (method, params) => client.send(method, params, sessionId)
      const read = async (expression) =>
        (await send('Runtime.evaluate', { expression, returnByValue: true })).result.value
      async function until(expression) {
        for (let n = 0; n < 100; n++) {
          await sleep(100)
          const value = typeof expression === 'function' ? expression() : await read(expression)
          if (value) return value
        }
        assert.fail('Waiting for ' + expression + ': ' + await read('document.body.innerText.slice(0, 400)'))
      }

      await send('Page.navigate', { url: link.href })
      await until('!!document.querySelector("input[type=email]")')
      await read('document.querySelector("input[type=email]").focus()')
      await send('Input.insertText', { text: email })
      await read('document.activeElement.form.requestSubmit()')
      await until('document.body.innerText.includes("Check your mail")')
      const message = await until(() => h.mailer.lastTo(email))
      const callback = new URL(message.text.match(/http:\/\/api\.test\/auth\/email\/callback\?token=[\w-]+/)[0])
      await send('Page.navigate', { url: base + callback.pathname + callback.search })

      let actions = 0
      if (choose) {
        await until('document.body.innerText.includes("Choose an organization")')
        await read('[...document.querySelectorAll("button")].find(b => b.innerText.includes("shop")).click()')
        actions++
      }
      const video = await until(`(() => {
        const v = document.querySelector('video')
        return v && v.readyState >= 2 && !v.seeking && v.currentTime >= ${Math.max(0, at - 3) - 0.1}
          && { src: v.currentSrc, time: v.currentTime, run: new URLSearchParams(location.search).get('run') }
      })()`)
      assert.equal(video.run, run.row)
      assert.equal(video.src, base + '/v1/artifacts/' + id)
      assert.ok(Math.abs(video.time - Math.max(0, at - 3)) < 0.2)
      trial.diagnostic(actions === 1 ? '1 action: choose the organization' : '0 actions after sign-in')
    })
  }
})

// The setting that sends recordings to a directory, through the real start.
//
// The store and the sweep have tests of their own. These prove that the process
// reads the setting, refuses a directory it cannot use, and runs the sweep of
// files that have no row.

import assert from 'node:assert/strict'
import { after, before, describe, it } from 'node:test'
import { randomUUID } from 'node:crypto'
import { mkdir, mkdtemp, readdir, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { startControlPlane, type ControlPlane } from '../src/boot.ts'
import { appUrl, available, startApi, type ApiHarness } from './harness.ts'

const hasDatabase = await available()

describe('AF_ARTIFACT_DIR', { skip: hasDatabase ? false : 'no Postgres at AF_TEST_DATABASE_URL' }, () => {
  let h: ApiHarness
  let temp: string
  const environment = { ...process.env }

  before(async () => {
    h = await startApi()
    temp = await mkdtemp(join(tmpdir(), 'test-recordings-boot-'))
    for (const key of Object.keys(process.env)) if (key.startsWith('AF_')) delete process.env[key]
    Object.assign(process.env, {
      AF_DATABASE_URL: appUrl(), AF_PORT: '0', AF_INSECURE_COOKIES: '1',
      AF_GITHUB_CLIENT_ID: 'recordings-boot-test', AF_GITHUB_CLIENT_SECRET: 'not-a-real-secret',
      AF_GITHUB_REDIRECT_URI: 'http://app.test/auth/github/callback',
    })
  })
  after(async () => {
    for (const key of Object.keys(process.env)) if (!(key in environment)) delete process.env[key]
    Object.assign(process.env, environment)
    await rm(temp, { recursive: true, force: true })
    await h.close()
  })

  async function refuses(dir: string, why: RegExp) {
    process.env.AF_ARTIFACT_DIR = dir
    let plane: ControlPlane | undefined
    try {
      await assert.rejects(async () => { plane = await startControlPlane() }, why)
    } finally {
      await plane?.close()
    }
  }

  it('does not start with a relative path', () => refuses('recordings', /absolute path/))

  it('does not start on a directory that holds something else', async () => {
    const used = join(temp, 'used')
    await mkdir(used)
    await writeFile(join(used, 'somebody-elses-file'), 'x')
    await refuses(used, /AF_ARTIFACT_DIR must be empty or marked/)
    assert.deepEqual(await readdir(used), ['somebody-elses-file'])
  })

  it('says which store it uses and removes files that have no row', async (t) => {
    const root = join(temp, 'share')
    process.env.AF_ARTIFACT_DIR = root
    const said: string[] = []
    t.mock.method(console, 'log', (line: unknown) => { said.push(String(line)) })
    const ticks: (() => void)[] = []
    const every = globalThis.setInterval
    t.mock.method(globalThis, 'setInterval', ((fn: () => void, ms: number) => {
      if (ms === 5 * 60 * 1000) ticks.push(fn)
      return every(fn, ms)
    }) as typeof setInterval)
    const plane = await startControlPlane()
    try {
      assert.ok(said.includes('Recording store: files, plan limit.'), said.join('\n'))
      const org = join(root, randomUUID())
      await mkdir(org)
      const live = `${randomUUID()}.${Math.floor(Date.now() / 1000) + 3600}`
      await writeFile(join(org, `${randomUUID()}.1000`), 'x')
      await writeFile(join(org, live), 'x')
      for (const tick of ticks) tick()
      const deadline = Date.now() + 10_000
      while ((await readdir(org)).length > 1 && Date.now() < deadline) await delay(20)
      assert.deepEqual(await readdir(org), [live])
    } finally {
      await plane.close()
    }
  })
})

import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { mkdir, mkdtemp, readdir, rename, rm, symlink, truncate, utimes, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { afterEach, beforeEach, describe, it } from 'node:test'
import type { Db } from '@antifailure/db'
import { FileArtifactStore } from '../src/artifacts/file-store.ts'

const db = {} as Db
const scope = async (): Promise<never> => { throw new Error('Unexpected database read') }
const orgId = randomUUID()
const id = randomUUID()
const expiresAt = new Date('2027-01-03T23:00:00.900Z')
const target = { orgId, artifactId: id, expiresAt }
const name = `${id}.${Math.floor(expiresAt.getTime() / 1000)}`
const border = 1024 * 1024
const bytes = Buffer.alloc(border + 5, 9)
bytes.set([1, 2, 3, 4], border - 2)
const artifact = { orgId, id, locator: `file:${orgId}/${name}`, sizeBytes: bytes.length, contentType: 'video/webm' }

describe('recordings in a directory', () => {
  let temp: string
  let root: string
  let dir: string
  let path: string
  let store: FileArtifactStore
  beforeEach(async () => {
    temp = await mkdtemp(join(tmpdir(), 'test-recordings-'))
    root = join(temp, 'share')
    dir = join(root, orgId)
    path = join(dir, name)
    store = new FileArtifactStore(root)
    await store.prepare()
  })
  afterEach(async () => { await rm(temp, { recursive: true, force: true }) })

  it('allows two replicas to initialise the same empty directory', async () => {
    const fresh = join(temp, 'fresh')
    await Promise.all([new FileArtifactStore(fresh).prepare(), new FileArtifactStore(fresh).prepare()])
    assert.deepEqual(await readdir(fresh), ['.antifailure-recordings'])
  })

  it('refuses an unrelated directory', async () => {
    await assert.rejects(new FileArtifactStore(temp).prepare(), /AF_ARTIFACT_DIR/)
    assert.deepEqual(await readdir(temp), ['share'])
  })

  it('reads the whole object in pieces', async () => {
    assert.deepEqual(await store.put(db, target, bytes), { locator: artifact.locator, sizeBytes: bytes.length })
    const result = await store.open(scope, artifact, null)
    assert.equal(result.kind, 'stream')
    const reader = result.body.getReader()
    assert.deepEqual(Buffer.from((await reader.read()).value!), bytes.subarray(0, border))
    assert.deepEqual(Buffer.from((await reader.read()).value!), bytes.subarray(border))
    assert.equal((await reader.read()).done, true)
  })

  it('includes both ends across the first MiB', async () => {
    await store.put(db, target, bytes)
    const result = await store.open(scope, artifact, { start: border - 2, end: border + 1 })
    assert.equal(result.kind, 'stream')
    assert.deepEqual([...new Uint8Array(await new Response(result.body).arrayBuffer())], [1, 2, 3, 4])
  })

  it('keeps reading the original handle after a rename and accepts cancellation', async () => {
    await store.put(db, target, bytes)
    const result = await store.open(scope, artifact, null)
    assert.equal(result.kind, 'stream')
    await rename(path, join(temp, 'moved'))
    await writeFile(path, Buffer.alloc(bytes.length))
    const reader = result.body.getReader()
    assert.deepEqual(Buffer.from((await reader.read()).value!), bytes.subarray(0, border))
    await reader.cancel()
    assert.ok((await reader.read()).done)
  })

  it('errors on a short read after stat', async () => {
    await store.put(db, target, bytes)
    const result = await store.open(scope, artifact, null)
    assert.equal(result.kind, 'stream')
    await truncate(path, 1)
    await assert.rejects(result.body.getReader().read(), /Short read/)
  })

  it('rejects traversal and foreign ids on read and delete', async () => {
    await store.put(db, target, bytes)
    for (const bad of [
      { ...artifact, id: randomUUID() },
      { ...artifact, locator: `file:../${orgId}/${name}` },
      { ...artifact, locator: `file:${orgId}/../${orgId}/${name}` },
      { ...artifact, locator: artifact.locator + '.part' },
    ]) {
      assert.equal((await store.open(scope, bad, null)).kind, 'missing')
      await store.remove(db, bad)
    }
    assert.equal((await store.open(scope, { ...artifact, orgId: randomUUID() }, null)).kind, 'missing')
    await assert.rejects(store.removeOrganization('..'))
    assert.deepEqual(await readdir(dir), [name])
  })

  it('refuses a symlink even if its target has the right size', async () => {
    await store.put(db, target, bytes)
    await rename(path, join(temp, 'other'))
    await symlink(join(temp, 'other'), path)
    await assert.rejects(store.open(scope, artifact, null), { code: 'ELOOP' })
  })

  it('reports a size mismatch as missing', async () => {
    await store.put(db, target, bytes)
    await truncate(path, 3)
    assert.equal((await store.open(scope, artifact, null)).kind, 'missing')
  })

  it('distinguishes a missing mount from a missing file', async () => {
    await store.remove(db, artifact)
    assert.equal((await store.open(scope, artifact, null)).kind, 'missing')
    await rename(root, join(temp, 'offline'))
    await mkdir(root)
    await assert.rejects(store.open(scope, artifact, null))
    await assert.rejects(store.remove(db, artifact))
    await assert.rejects(store.removeOrganization(orgId))
    await assert.rejects(store.put(db, target, bytes))
    assert.deepEqual(await readdir(root), [])
  })

  it('rejects empty writes', async () => {
    await assert.rejects(store.put(db, target, Buffer.alloc(0)))
    assert.deepEqual(await readdir(root), ['.antifailure-recordings'])
  })

  it('removes the partial file if rename fails', async () => {
    await mkdir(path, { recursive: true })
    await assert.rejects(store.put(db, target, bytes))
    assert.deepEqual(await readdir(dir), [name])
  })

  it('removes only known names more than a day past expiry or partial write', async () => {
    await mkdir(dir)
    const now = new Date('2027-01-05T00:00:00Z')
    const cutoff = now.getTime() / 1000 - 86400
    const old = [`${id}.${cutoff - 1}`, `${randomUUID()}.part`]
    const keep = [`${id}.${cutoff}`, `${id}.${cutoff + 90000}`, 'other.part', 'unknown.1', `${id}.part`]
    for (const entry of [...old, ...keep]) {
      await writeFile(join(dir, entry), 'x')
      await utimes(join(dir, entry), 1, entry === `${id}.part` ? cutoff : 1)
    }
    assert.equal(await store.removeOrphans(now, 1), 1)
    assert.equal(await store.removeOrphans(now), 1)
    assert.deepEqual((await readdir(dir)).sort(), keep.sort())
  })
})

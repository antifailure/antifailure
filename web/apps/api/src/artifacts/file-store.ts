import { randomUUID } from 'node:crypto'
import { constants } from 'node:fs'
import { lstat, mkdir, open, opendir, readFile, readdir, rename, rm, unlink, writeFile, type FileHandle } from 'node:fs/promises'
import { join } from 'node:path'
import type { Db } from '@antifailure/db'
import type { ByteRange } from './policy.ts'
import type {
  ArtifactStore, OpenedArtifact, PutTarget, StoredArtifact, StoredObject, TenantScope,
} from './store.ts'

const uuid = '[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}'
const organization = new RegExp(`^${uuid}$`)
const locatorPattern = new RegExp(`^file:(${uuid})/(${uuid})[.]([0-9]+)$`)
const partPattern = new RegExp(`^${uuid}[.]part$`)
const day = 86_400_000

function parse(locator: string) {
  const match = locatorPattern.exec(locator)
  if (!match) return null
  const [, orgId, id, expiry] = match
  return { orgId: orgId!, id: id!, name: `${id}.${expiry}`, expiry: Number(expiry) }
}

function missing(error: unknown): boolean {
  return (error as NodeJS.ErrnoException)?.code === 'ENOENT'
}

export class FileArtifactStore implements ArtifactStore {
  readonly backend = 'files'
  private readonly root: string
  private readonly marker: string

  constructor(root: string) {
    this.root = root
    this.marker = join(root, '.antifailure-recordings')
  }

  private async checkRoot(): Promise<void> {
    if (!(await lstat(this.marker)).isFile()) throw new Error('AF_ARTIFACT_DIR has no valid marker.')
  }

  async prepare(): Promise<void> {
    try {
      await mkdir(this.root, { recursive: true, mode: 0o700 })
      // Create the marker before any probe so another replica can recognise the root.
      if ((await readdir(this.root)).length === 0) {
        await writeFile(this.marker, '', { flag: 'wx', mode: 0o600 }).catch((error) => {
          if (error.code !== 'EEXIST') throw error
        })
      }
      await this.checkRoot()
      const token = randomUUID()
      const probe = join(this.root, `.${token}.probe`)
      const handle = await open(probe, 'wx', 0o600)
      try {
        try {
          await handle.writeFile(token)
        } finally {
          await handle.close()
        }
        if (await readFile(probe, 'utf8') !== token) throw new Error('The probe contents changed.')
      } finally {
        await unlink(probe)
      }
    } catch (cause) {
      throw new Error('AF_ARTIFACT_DIR must be empty or marked for recordings and allow writing, reading and removing files.', { cause })
    }
  }

  private async directory(orgId: string): Promise<string> {
    const path = join(this.root, orgId)
    if (!(await lstat(path)).isDirectory()) throw new Error('Expected a recording directory.')
    return path
  }

  async put(_db: Db, target: PutTarget, bytes: Uint8Array): Promise<StoredObject> {
    if (!bytes.length) throw new Error('A recording must contain at least one byte.')
    const locator = `file:${target.orgId}/${target.artifactId}.${Math.floor(target.expiresAt.getTime() / 1000)}`
    const key = parse(locator)
    if (!key) throw new Error('Invalid recording target.')
    await this.checkRoot()
    await mkdir(join(this.root, key.orgId), { recursive: true, mode: 0o700 })
    const dir = await this.directory(key.orgId)
    const part = join(dir, `${randomUUID()}.part`)
    const file = await open(part, 'wx', 0o600)
    try {
      await file.writeFile(bytes)
      await file.sync()
      await file.close()
      await rename(part, join(dir, key.name))
    } catch (error) {
      await file.close().catch(() => {})
      await unlink(part).catch(() => {})
      throw error
    }
    return { locator, sizeBytes: bytes.length }
  }

  async open(_scope: TenantScope, artifact: StoredArtifact, range: ByteRange | null): Promise<OpenedArtifact> {
    const key = parse(artifact.locator)
    if (!key || key.id !== artifact.id || key.orgId !== artifact.orgId) return { kind: 'missing' }
    let file: FileHandle
    try {
      const dir = await this.directory(key.orgId)
      file = await open(join(dir, key.name), constants.O_RDONLY | constants.O_NOFOLLOW | constants.O_NONBLOCK)
    } catch (error) {
      if (!missing(error)) throw error
      // A missing mount must never look like a lost recording.
      await this.checkRoot()
      return { kind: 'missing' }
    }
    try {
      const stat = await file.stat()
      if (!stat.isFile() || stat.size !== artifact.sizeBytes) {
        await file.close()
        return { kind: 'missing' }
      }
      let offset = range?.start ?? 0
      const end = range?.end ?? stat.size - 1
      const body = new ReadableStream<Uint8Array>({
        async pull(controller) {
          try {
            const length = Math.min(1024 * 1024, end + 1 - offset)
            const bytes = new Uint8Array(length)
            const read = await file.read(bytes, 0, length, offset)
            if (read.bytesRead !== length) throw new Error('Short read from a recording.')
            offset += length
            if (offset > end) await file.close()
            controller.enqueue(bytes)
            if (offset > end) controller.close()
          } catch (error) {
            await file.close()
            throw error
          }
        },
        cancel: () => file.close(),
      }, { highWaterMark: 0 })
      return { kind: 'stream', body, range }
    } catch (error) {
      await file.close()
      throw error
    }
  }

  async remove(_db: Db, artifact: Pick<StoredArtifact, 'id' | 'locator'>): Promise<void> {
    const key = parse(artifact.locator)
    if (!key || key.id !== artifact.id) return
    try {
      await unlink(join(await this.directory(key.orgId), key.name))
    } catch (error) {
      if (!missing(error)) throw error
      await this.checkRoot()
    }
  }

  async removeOrganization(orgId: string): Promise<void> {
    if (!organization.test(orgId)) throw new Error('Invalid organization identifier.')
    await this.checkRoot()
    await rm(join(this.root, orgId), { force: true, recursive: true })
    await this.checkRoot()
  }

  async removeOrphans(now: Date, limit = 500): Promise<number> {
    await this.checkRoot()
    const cutoff = now.getTime() - day
    if (!Number.isFinite(cutoff)) throw new Error('Invalid recording sweep time.')
    let removed = 0
    for await (const org of await opendir(this.root)) {
      if (!org.isDirectory() || !organization.test(org.name)) continue
      try {
        const dir = await this.directory(org.name)
        for await (const item of await opendir(dir)) {
          if (removed >= limit) return removed
          if (!item.isFile()) continue
          const key = parse(`file:${org.name}/${item.name}`)
          try {
            if (!key && !partPattern.test(item.name)) continue
            const path = join(dir, item.name)
            const since = key ? key.expiry * 1000 : (await lstat(path)).mtimeMs
            if (since >= cutoff) continue
            await unlink(path)
            removed++
          } catch (error) {
            if (!missing(error)) throw error
          }
        }
      } catch (error) {
        // Purge and other sweepers can finish first.
        if (!missing(error)) throw error
      }
    }
    await this.checkRoot()
    return removed
  }
}

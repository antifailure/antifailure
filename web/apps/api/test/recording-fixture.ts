import { createHash, randomUUID } from 'node:crypto'
import { runRowFor } from '../src/ingest.ts'
import type { ApiHarness, Org } from './harness.ts'

/** A running workflow and the token that may upload to it. */
export async function recordingRun(
  h: ApiHarness,
  org: Org,
  bytes = Buffer.from([0x1a, 0x45, 0xdf, 0xa3, 1, 2, 3, 4]),
) {
  const token = `aft_${randomUUID().replace(/-/g, '')}`
  const run = randomUUID()
  const row = runRowFor(org.orgId, org.envId, run)
  await h.admin`INSERT INTO engine_tokens (org_id, name, token_hash, prefix)
    VALUES (${org.orgId}, 'ci', ${createHash('sha256').update(token).digest()}, 'aft_test')`
  await h.admin`UPDATE organizations SET artifact_uploads_enabled = true WHERE id = ${org.orgId}`
  await h.admin`INSERT INTO runs (id, org_id, environment_id, kind, state)
    SELECT ${row}, org_id, id, 'workflows', 'running' FROM environments
    WHERE org_id = ${org.orgId} AND env_id = ${org.envId}`
  function upload(duringRead?: () => Promise<void>) {
    const body = duringRead ? new ReadableStream<Uint8Array>({
      async pull(controller) {
        await duringRead()
        controller.enqueue(bytes)
        controller.close()
      },
    }, { highWaterMark: 0 }) : bytes
    return h.fetch(`/v1/environments/${org.envId}/runs/${run}/artifacts`, {
      method: 'POST', body, duplex: 'half',
      headers: {
        authorization: `Bearer ${token}`, 'content-length': String(bytes.length),
        'content-type': 'video/webm', 'x-artifact-kind': 'video', 'x-artifact-workflow': 'test',
        'x-artifact-sha256': createHash('sha256').update(bytes).digest('hex'),
      },
    } as RequestInit)
  }
  return { row, bytes, upload }
}

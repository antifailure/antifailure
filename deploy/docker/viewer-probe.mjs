#!/usr/bin/env node
// Asks the running control plane to do things a viewer may not, as a viewer.
//
// permissions.test.ts calls every route as every role, and it reads what each
// role should be allowed from the route itself. Loosen the route by mistake and
// that test follows it. This file states the answer instead of looking it up.
//
// It runs inside a preview environment only: it signs in by writing a session
// for the preview viewer, an account that exists nowhere else.
import { createHash, createHmac, randomBytes } from 'node:crypto'
import postgres from 'postgres'

const VIEWER = 'viewer@antifailure.test'
const REFUSED = [
  ['members.setRole', { githubLogin: 'af-viewer', role: 'owner' }],
  ['members.remove', { githubLogin: 'af-owner' }],
  ['invitations.create', { email: 'nobody@antifailure.test', role: 'owner' }],
  ['tokens.revoke', { id: '00000000-0000-4000-8000-00000000af14' }],
  ['org.suspend', { reason: 'A viewer asked for this.' }],
]

if (!process.env.AF_ENV_ID || !process.env.DATABASE_URL) {
  console.error('This signs in as the preview viewer, so it runs only in an environment the engine created.')
  process.exit(2)
}

// The branch's own credential, because the api's may not write a session for
// somebody it is not signing in.
const sql = postgres(process.env.DATABASE_URL, { max: 1, onnotice: () => {} })
const token = randomBytes(32).toString('base64url')
const hash = createHash('sha256').update(token, 'utf8').digest()
let failed = 0

async function ask(path, input) {
  const base = `http://127.0.0.1:${process.env.AF_PORT || 8080}/trpc/${path}`
  const headers = {
    cookie: `af_session=${token}`,
    'content-type': 'application/json',
    'x-antifailure-csrf': createHmac('sha256', token).update('csrf').digest('base64url'),
  }
  const res = await (input === undefined
    ? fetch(base, { headers })
    : fetch(base, { method: 'POST', headers, body: JSON.stringify(input) }))
  const body = await res.json().catch(() => ({}))
  return { status: res.status, code: body?.error?.data?.code ?? 'none' }
}

try {
  const viewer = await sql`
    SELECT m.user_id, m.org_id FROM members m JOIN users u ON u.id = m.user_id WHERE u.email = ${VIEWER}`
  if (viewer.length !== 1) throw new Error(`expected one ${VIEWER}, found ${viewer.length}`)
  await sql`
    INSERT INTO sessions (token_hash, user_id, org_id, created_at, last_seen_at, expires_at)
    VALUES (${hash}, ${viewer[0].user_id}, ${viewer[0].org_id}, now(), now(), now() + interval '5 minutes')`

  // The control. If this is refused the session is no good, and every refusal
  // below would be about that and not about the viewer.
  const seen = await ask('members.list')
  if (seen.status !== 200) throw new Error(`the viewer could not read members.list: ${seen.status} ${seen.code}`)

  for (const [path, input] of REFUSED) {
    const { status, code } = await ask(path, input)
    const ok = status === 403 && code === 'FORBIDDEN'
    if (!ok) failed += 1
    console.log(`${ok ? 'refused' : 'LET THROUGH'}  ${path}  ${status} ${code}`)
  }
} finally {
  await sql`DELETE FROM sessions WHERE token_hash = ${hash}`.catch(() => {})
  await sql.end({ timeout: 5 })
}
if (failed > 0) {
  console.error(`a viewer was let through ${failed} call(s) that change who may do what`)
  process.exit(1)
}

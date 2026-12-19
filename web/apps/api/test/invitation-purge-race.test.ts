// An invitation accepted at the moment its organization is purged.
//
// Both sides lock the same two rows. The acceptance locks the invitation and
// then, through the foreign key on its new membership, takes a share of the
// organization's row. The purge's DELETE takes the organization's row and its
// cascade then needs the invitation. Taken in opposite orders, each waits on
// the other and Postgres aborts one of them as a deadlock: the purge step fails
// or the person accepting is answered with an error nobody mapped.
//
// Nothing about the timing is left to chance. A transaction here holds a
// membership row for the same person and organization, inserted without its
// foreign key check so that it holds no lock on the organization. The
// acceptance locks the invitation and then waits on that row, between the two
// locks it takes. The purge is started only once the acceptance is seen
// waiting there, and the held row is let go only once the purge is seen
// waiting on the acceptance. With the opposite order that is the deadlock;
// with one order the purge waits for the acceptance and then removes the
// organization with the new member in it.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { acceptInvitation } from '../src/enterprise/invitations.ts'
import { advanceDeletion, type DeletionDeps } from '../src/enterprise/deletion.ts'
import {
  available,
  callProcedure,
  dropOrg,
  seedOrg,
  signInAs,
  signInWithNoOrganization,
  startApi,
  type ApiHarness,
  type Org,
  type SignedIn,
} from './harness.ts'

describe(
  'an invitation accepted while its organization is purged',
  { skip: (await available()) ? false : 'no Postgres at AF_TEST_DATABASE_URL' },
  () => {
    let h: ApiHarness
    let org: Org
    let owner: SignedIn
    let deps: DeletionDeps
    const accounts: string[] = []

    before(async () => {
      h = await startApi()
      org = await seedOrg(h.admin, 'invite-purge')
      owner = await signInAs(h, org, 'owner')
      accounts.push(owner.userId)
      deps = { pool: h.pool, clock: h.clock, github: h.github, stripe: null, log: () => {} }
    })
    after(async () => {
      await dropOrg(h.admin, org.orgId)
      if (accounts.length) await h.admin`DELETE FROM users WHERE id = ANY(${accounts}::uuid[])`
      await h.close()
    })

    /** Waits until `waiter` is blocked by `holder`, or until `done` says a side finished. */
    async function blockedBy(waiter: () => number | undefined, holder: number, done: () => string) {
      for (;;) {
        if (done()) return false
        const pid = waiter()
        if (pid !== undefined) {
          const [row] = await h.admin<{ blocked: boolean }[]>`
            SELECT ${holder}::int = ANY(pg_blocking_pids(${pid}::int)) AS blocked`
          if (row!.blocked) return true
        }
        await new Promise((r) => setTimeout(r, 10))
      }
    }

    /** The backend pid of a connection running a statement that matches `pattern`. */
    async function backendRunning(pattern: string, except: number[]): Promise<number | undefined> {
      const rows = await h.admin<{ pid: number }[]>`
        SELECT pid FROM pg_stat_activity
        WHERE query ILIKE ${pattern} AND pid <> ALL(${except}::int[]) AND pid <> pg_backend_pid()
          AND state = 'active'`
      return rows[0]?.pid
    }

    it('neither side is aborted as a deadlock, and the purge takes the new member with it', async () => {
      const { body } = await callProcedure(h, owner, 'invitations.create', 'mutation', {
        email: 'joining-as-it-goes@example.test',
        role: 'viewer',
      })
      const created = (body as { result?: { data?: { id: string; link: string } } }).result?.data
      assert.ok(created, `the invitation was not created: ${JSON.stringify(body).slice(0, 300)}`)
      const token = new URL(created.link).searchParams.get('token')!
      const person = await signInWithNoOrganization(h, 'late-joiner')
      accounts.push(person.userId)

      // The record as it stands once steps 1 to 5 have happened, so the next
      // advance is the purge and nothing else.
      const now = h.clock.now()
      await h.admin`
        INSERT INTO organization_deletions (
          org_id, org_slug, org_name, requested_by_label, requested_at,
          work_stopped_at, subscription_cancelled_at, credentials_revoked_at, exported_at)
        VALUES (${org.orgId}, ${org.slug}, ${org.slug}, 'test', ${now},
                ${now}, ${now}, ${now}, ${now})`

      let early = ''
      const settle = <T>(p: Promise<T>, name: string) => {
        p.then(
          () => (early ||= `${name} finished`),
          (err: unknown) => (early ||= `${name} failed: ${String(err).slice(0, 300)}`),
        )
        return p
      }

      let acceptance!: Promise<unknown>
      let purge!: Promise<unknown>
      await h.admin.begin(async (tx) => {
        const [me] = await tx<{ pid: number }[]>`SELECT pg_backend_pid() AS pid`
        const holder = me!.pid
        // Replica mode skips the foreign key trigger, so this row holds no
        // lock on the organization: only the acceptance's own insert waits on it.
        await tx`SET LOCAL session_replication_role = replica`
        await tx`
          INSERT INTO members (org_id, user_id, role, source)
          VALUES (${org.orgId}, ${person.userId}, 'viewer', 'invitation')`

        acceptance = settle(
          acceptInvitation(h.pool, h.clock, { token, userId: person.userId }),
          'the acceptance',
        )
        let acceptPid: number | undefined
        // Found by its statement, then confirmed waiting on the held row.
        for (;;) {
          acceptPid = await backendRunning('%INSERT INTO members%', [holder])
          if (acceptPid !== undefined || early) break
          await new Promise((r) => setTimeout(r, 10))
        }
        assert.ok(
          await blockedBy(() => acceptPid, holder, () => early),
          `the acceptance never waited between its two locks (${early || 'no pid'}), so the ordering was never produced`,
        )

        purge = settle(advanceDeletion(deps, org.orgId), 'the purge')
        let purgePid: number | undefined
        for (;;) {
          purgePid = await backendRunning('%invitations%', [holder, acceptPid!])
          purgePid ??= await backendRunning('%DELETE FROM organizations%', [holder, acceptPid!])
          if (purgePid !== undefined || early) break
          await new Promise((r) => setTimeout(r, 10))
        }
        assert.ok(
          await blockedBy(() => purgePid, acceptPid!, () => early),
          `the purge never waited on the acceptance (${early || 'no pid'}), so the ordering was never produced`,
        )
        // Rolled back: the acceptance's insert now goes in and its foreign key
        // check asks for the organization's row.
        throw new RollbackHeldRow()
      }).catch((err: unknown) => {
        if (!(err instanceof RollbackHeldRow)) throw err
      })

      const [accepted, purged] = await Promise.allSettled([acceptance, purge])
      const deadlock = [accepted, purged]
        .filter((o): o is PromiseRejectedResult => o.status === 'rejected')
        .map((o) => {
          type Failure = { code?: string; message?: string; cause?: Failure }
          const err = o.reason as Failure | undefined
          const cause = err?.cause ?? err
          return `${cause?.code ?? '?'} ${cause?.message ?? String(o.reason)}`.slice(0, 200)
        })
      assert.deepEqual(deadlock, [], 'one side was aborted')
      assert.equal(
        (purged as PromiseFulfilledResult<{ moved: boolean }>).value.moved,
        true,
        'the purge did not happen',
      )

      const [left] = await h.admin<{ orgs: number; members: number }[]>`
        SELECT (SELECT count(*)::int FROM organizations WHERE id = ${org.orgId}) AS orgs,
               (SELECT count(*)::int FROM members WHERE org_id = ${org.orgId}) AS members`
      assert.deepEqual(left, { orgs: 0, members: 0 }, 'the organization or a membership outlived the purge')
    })
  },
)

class RollbackHeldRow extends Error {}

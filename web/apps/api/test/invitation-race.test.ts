// One invitation, opened by two accounts at the same moment.
//
// An invitation is one place for one person: an owner or an administrator
// chose to send it, and the record says who took it up. The handler refuses a
// link that somebody else has already used, and the suite beside this one
// proves that for two clicks one after the other.
//
// This is the other order. The check and the write are two statements, so two
// accounts holding the same link can both be between them. Nothing about the
// timing is left to chance: a transaction here holds the invitation's row
// lock, the acceptances queue on it one after the other, and only once every
// one of them is seen waiting behind that transaction is the lock let go.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { acceptInvitation, InvitationError } from '../src/enterprise/invitations.ts'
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
  'one invitation taken up by two accounts at once',
  { skip: (await available()) ? false : 'no Postgres at AF_TEST_DATABASE_URL' },
  () => {
    let h: ApiHarness
    let org: Org
    let owner: SignedIn
    const accounts: string[] = []

    before(async () => {
      h = await startApi()
      org = await seedOrg(h.admin, 'invite-race')
      owner = await signInAs(h, org, 'owner')
      accounts.push(owner.userId)
    })
    after(async () => {
      await dropOrg(h.admin, org.orgId)
      if (accounts.length) await h.admin`DELETE FROM users WHERE id = ANY(${accounts}::uuid[])`
      await h.close()
    })

    async function invite(email: string): Promise<{ id: string; token: string }> {
      const { body } = await callProcedure(h, owner, 'invitations.create', 'mutation', {
        email,
        role: 'viewer',
      })
      const created = (body as { result?: { data?: { id: string; link: string } } }).result?.data
      assert.ok(created, `the invitation was not created: ${JSON.stringify(body).slice(0, 300)}`)
      const token = new URL(created.link).searchParams.get('token')
      assert.ok(token, 'the invitation link carries no token')
      return { id: created.id, token }
    }

    async function newcomer(label: string): Promise<string> {
      const person = await signInWithNoOrganization(h, label)
      accounts.push(person.userId)
      return person.userId
    }

    /**
     * Starts each step while the invitation's row is held, one at a time, and
     * lets go of the row only once every step is queued behind it.
     *
     * One at a time because the order they queue in is the order Postgres
     * hands them the row, and the withdrawal below is about that order.
     *
     * Asked of the database rather than waited for. A pause long enough to be
     * safe on a slow machine is a pause nobody can tell from a hang, and one
     * short enough to be quick lets the race go unproduced and the test pass
     * for no reason. The asking stops when every step is queued or when any
     * step finishes, and a step always finishes: the pool's statement and
     * connection timeouts see to that.
     *
     * Queued means waiting on THIS transaction, directly or through another
     * connection that is itself waiting on it. A step can be in either place:
     * the second of two acceptances waits on the first, which holds the queue
     * for the row. Counting every connection in the database that waits on a
     * lock would also count whatever another suite against the same server is
     * waiting for, and one such stranger is enough to make the count reach two
     * while only one step is queued, so the row is let go early and the race
     * is never run.
     */
    async function queued<T>(
      invitationId: string,
      steps: (() => Promise<T>)[],
    ): Promise<PromiseSettledResult<T>[]> {
      const started: Promise<T>[] = []
      let finished = 0
      let early = ''
      await h.admin.begin(async (tx) => {
        const [holder] = await tx<{ pid: number }[]>`SELECT pg_backend_pid() AS pid`
        await tx`SELECT id FROM invitations WHERE id = ${invitationId} FOR UPDATE`
        for (const step of steps) {
          const running = step()
          // Handled here as well as by allSettled below, so a step that fails
          // while a later one is being queued is not an unhandled rejection.
          running.then(
            () => {
              finished++
              early ||= 'one of them succeeded'
            },
            (err: unknown) => {
              finished++
              early ||= `one of them failed: ${String(err).slice(0, 300)}`
            },
          )
          started.push(running)
          let behind = 0
          while (behind < started.length && finished === 0) {
            const [row] = await h.admin<{ n: number }[]>`
              WITH RECURSIVE behind(pid) AS (
                SELECT pid FROM pg_stat_activity
                WHERE ${holder!.pid}::int = ANY(pg_blocking_pids(pid))
                UNION
                SELECT a.pid FROM pg_stat_activity a
                JOIN behind b ON b.pid = ANY(pg_blocking_pids(a.pid))
              )
              SELECT count(*)::int AS n FROM behind`
            behind = row!.n
          }
          assert.ok(
            finished === 0 && behind === started.length,
            `${behind} of ${started.length} steps were queued behind the invitation's row while it ` +
              `was held${early ? ` and ${early}` : ''}, so this ordering was never produced and ` +
              'nothing below would be measuring it',
          )
        }
      })
      return Promise.allSettled(started)
    }

    it('admits one of them and refuses the other', async () => {
      const { id, token } = await invite('one-seat@example.test')
      const first = await newcomer('first')
      const second = await newcomer('second')

      const outcomes = await queued(id, [
        () => acceptInvitation(h.pool, h.clock, { token, userId: first }),
        () => acceptInvitation(h.pool, h.clock, { token, userId: second }),
      ])

      const joined = await h.admin<{ user_id: string }[]>`
        SELECT user_id FROM members
        WHERE org_id = ${org.orgId} AND user_id = ANY(${[first, second]}::uuid[])`
      assert.equal(
        joined.length,
        1,
        'one invitation put two accounts into the organization',
      )

      const refused = outcomes.filter((o) => o.status === 'rejected')
      assert.equal(refused.length, 1, 'both acceptances were told they had succeeded')
      const reason = (refused[0] as PromiseRejectedResult).reason
      assert.ok(reason instanceof InvitationError, `refused with ${String(reason)}`)
      assert.equal(reason.state, 'accepted')
      assert.match(reason.message, /already been used by somebody else/)

      // And the record names the account that is actually in the organization,
      // because it is what an owner reads to find out who took the place.
      const [invitation] = await h.admin<{ accepted_user_id: string | null }[]>`
        SELECT accepted_user_id FROM invitations WHERE id = ${id}`
      assert.equal(invitation?.accepted_user_id, joined[0]!.user_id)
    })

    it('one person pressing Accept twice at once is still one success and one "already a member"', async () => {
      const { id, token } = await invite('double-press@example.test')
      const person = await newcomer('impatient')

      const outcomes = await queued(id, [
        () => acceptInvitation(h.pool, h.clock, { token, userId: person }),
        () => acceptInvitation(h.pool, h.clock, { token, userId: person }),
      ])

      assert.deepEqual(
        outcomes.map((o) => o.status),
        ['fulfilled', 'fulfilled'],
        'a double press on Accept was answered with a refusal',
      )
      const already = outcomes.map((o) => (o as PromiseFulfilledResult<{ alreadyMember: boolean }>).value.alreadyMember)
      assert.deepEqual([...already].sort(), [false, true])

      const joined = await h.admin<{ user_id: string }[]>`
        SELECT user_id FROM members WHERE org_id = ${org.orgId} AND user_id = ${person}`
      assert.equal(joined.length, 1)
    })

    it('a withdrawal that reaches the row first is what the person accepting is told about', async () => {
      // The same two statements, raced by an administrator instead of a second
      // account. The withdrawal queues first and so gets the row first. Read
      // without the lock, the acceptance saw an open invitation, added the
      // member, and then failed on the constraint that an invitation cannot be
      // both accepted and withdrawn. The membership went with the rollback,
      // but the route answered that the control plane could not complete the
      // request instead of saying the invitation had been withdrawn.
      const { id, token } = await invite('withdrawn-meanwhile@example.test')
      const person = await newcomer('too-late')

      const [withdrawal, acceptance] = await queued<unknown>(id, [
        () => callProcedure(h, owner, 'invitations.revoke', 'mutation', { id }),
        () => acceptInvitation(h.pool, h.clock, { token, userId: person }),
      ])

      assert.equal(withdrawal!.status, 'fulfilled')
      const revoked = (withdrawal as PromiseFulfilledResult<{ status: number; body: unknown }>).value
      assert.equal(revoked.status, 200, JSON.stringify(revoked.body).slice(0, 300))

      assert.equal(acceptance!.status, 'rejected', 'a withdrawn invitation was taken up')
      const reason = (acceptance as PromiseRejectedResult).reason
      assert.ok(reason instanceof InvitationError, `refused with ${String(reason).slice(0, 300)}`)
      assert.equal(reason.state, 'revoked')
      assert.match(reason.message, /withdrawn/)

      const joined = await h.admin<{ user_id: string }[]>`
        SELECT user_id FROM members WHERE org_id = ${org.orgId} AND user_id = ${person}`
      assert.equal(joined.length, 0, 'a withdrawn invitation put somebody into the organization')
    })
  },
)

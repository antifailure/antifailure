// The member list of an organization too large to read in one sync.
//
// A membership sync removes everybody GitHub's list does not name, so the list
// has to be whole or not be used. The client pages through it for exactly that
// reason, and the comment on the loop says so. The loop also stops after a
// fixed number of pages, and what it did at that point was hand back what it
// had: a list cut short, which is the thing the paging exists to prevent, for
// the organizations with the most people to lose.
//
// No database and no network. GitHub is a function that answers from a count.

import { describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { GitHubError, RealGitHubClient } from '../src/auth/github.ts'

/**
 * A client whose GitHub is an organization of `total` members, the first of
 * which is its one administrator.
 *
 * Restored in a finally rather than in a hook, because a hook registered from
 * inside a test runs when the whole file finishes and would leave a patched
 * fetch installed for every test after this one.
 */
async function withOrganizationOf(
  total: number,
  run: (client: RealGitHubClient, pages: number[]) => Promise<void>,
): Promise<void> {
  const pages: number[] = []
  const original = globalThis.fetch
  globalThis.fetch = (async (input: string | URL | Request) => {
    const url = new URL(String(input))
    if (url.pathname === '/orgs/big/members') {
      const page = Number(url.searchParams.get('page'))
      const size = Number(url.searchParams.get('per_page'))
      pages.push(page)
      const first = (page - 1) * size
      const batch = []
      for (let i = first; i < Math.min(first + size, total); i++) {
        batch.push({ id: 1000 + i, login: `member-${i}` })
      }
      return new Response(JSON.stringify(batch), { status: 200 })
    }
    if (url.pathname.startsWith('/orgs/big/memberships/')) {
      const role = url.pathname.endsWith('/member-0') ? 'admin' : 'member'
      return new Response(JSON.stringify({ role, state: 'active' }), { status: 200 })
    }
    return new Response('{}', { status: 404 })
  }) as typeof fetch
  try {
    await run(
      new RealGitHubClient({
        clientId: 'id',
        clientSecret: 'secret',
        redirectUri: 'https://app.test/callback',
        apiBase: 'https://api.github.test',
        installationTokens: {
          for: async () => 'an-installation-token',
          onRepository: async () => null,
          forget: () => {},
          revoke: async () => ({ removed: false }),
        },
      }),
      pages,
    )
  } finally {
    globalThis.fetch = original
  }
}

describe('the member list a sync is given', () => {
  it('is refused, not cut short, when the organization is larger than one sync reads', async () => {
    await withOrganizationOf(2050, async (client) => {
      await assert.rejects(
        client.membersOf(1, 'big'),
        (err: unknown) => {
          assert.ok(err instanceof GitHubError, `refused with ${String(err)}`)
          // Read by the administrator who pressed Sync, so it has to say which
          // organization, that nothing was changed, and how people get in.
          assert.match(err.message, /more than 2000 members for big/)
          assert.match(err.message, /Nothing was changed/)
          assert.match(err.message, /sign in/)
          return true
        },
        'a list missing fifty members was handed to the sync, which removes whoever is missing',
      )
    })
  })

  it('is whole when the organization is exactly as large as one sync reads', async () => {
    // The boundary. A full last page is not evidence of more, and refusing here
    // would lock an organization out of syncing for having a round number of
    // people. The page after it is asked for, and it is empty.
    await withOrganizationOf(2000, async (client, pages) => {
      const members = await client.membersOf(1, 'big')
      assert.equal(members.length, 2000)
      assert.equal(new Set(members.map((m) => m.user.id)).size, 2000)
      assert.equal(pages.at(-1), 21, 'the page after the last full one was never asked for')
    })
  })

  it('is read to the end, with each role, for an ordinary organization', async () => {
    await withOrganizationOf(150, async (client, pages) => {
      const members = await client.membersOf(1, 'big')
      assert.equal(members.length, 150)
      assert.deepEqual(pages, [1, 2])
      assert.equal(members[0]!.role, 'admin')
      assert.equal(members[1]!.role, 'member')
    })
  })
})

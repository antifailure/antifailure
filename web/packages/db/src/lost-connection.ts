// What happens to a transaction whose connection is gone.
//
// postgres.js rejects the transaction when its connection closes, and then goes
// on using the connection for it. The first thing it sends is the ROLLBACK for
// the query that failed, on a socket that is already null, and that TypeError
// is thrown from a timer where nothing can catch it. So a database that
// restarted while one request was inside a transaction ended the process.
//
// Nothing may be sent for it later either, because the connection may be open
// again by then and in use by somebody else.
//
// So nothing is sent for a transaction that has lost its connection. Postgres
// has rolled it back already, because a session that ends takes its open
// transaction with it.

import type postgres from 'postgres'

const lostMessage = 'The connection to the database closed during this transaction, so it was rolled back.'

export class TransactionLostError extends Error {
  readonly code = 'CONNECTION_CLOSED'
  constructor() {
    super(lostMessage)
    this.name = 'TransactionLostError'
  }
}

/** admin_shutdown, crash_shutdown and cannot_connect_now. */
function endedByServer(error: unknown): boolean {
  const code = (error as { code?: unknown } | null)?.code
  return code === '57P01' || code === '57P02' || code === '57P03'
}

interface Life {
  lost: boolean
  /** The work is over, well or not, while the connection was still there. */
  over: boolean
}

type Run = (tx: unknown) => unknown

/** The same client, with transactions that end when their connection does. */
export function endLostTransactions(sql: postgres.Sql): postgres.Sql {
  return new Proxy(sql, {
    get(target, key) {
      const value = Reflect.get(target, key)
      if (key !== 'begin') return value
      const begin = value as (...a: unknown[]) => Promise<unknown>
      return async (...args: unknown[]) => {
        const run = args.pop() as Run
        let started = false
        const once = () => {
          const life: Life = { lost: false, over: false }
          const result = begin.call(target, ...args, (tx: object) => {
            started = true
            return whileAlive(life, run, tx).finally(() => {
              life.over = true
            })
          })
          // The library rejects this as soon as the connection closes, before
          // the work inside has necessarily noticed. A failure of the work
          // itself arrives here too, and then the work is over already.
          result.catch(() => {
            if (!life.over) life.lost = true
          })
          return result
        }
        try {
          return await once()
        } catch (error) {
          // The library keeps the message a server sent as it ended the
          // session, and gives it to whoever uses the connection next, instead
          // of sending their BEGIN. None of the work has run, so asking again
          // cannot do anything twice.
          if (!started && endedByServer(error)) return once()
          throw error
        }
      }
    },
  })
}

/**
 * Runs one transaction or savepoint. When the connection is gone the promise
 * never settles, because settling it is what makes the library send COMMIT or
 * ROLLBACK. The caller has its answer from the closed connection by then.
 */
async function whileAlive(life: Life, run: Run, tx: object): Promise<unknown> {
  const never = new Promise<never>(() => {})
  try {
    // An array of queries is a way to write a transaction, and they are sent
    // only when somebody waits for each.
    const work = run(guarded(life, tx))
    const result = await (Array.isArray(work) ? Promise.all(work) : work)
    return life.lost ? never : result
  } catch (error) {
    // The query fails and the connection closes in the same turn, and which of
    // the two is heard of first is not certain. One turn later both are.
    await new Promise((resolve) => setImmediate(resolve))
    if (life.lost) return never
    throw error
  }
}

function guarded(life: Life, tx: object): object {
  const check = () => {
    if (life.lost) throw new TransactionLostError()
    if (life.over) throw new Error('This transaction has ended, so nothing more can be sent in it.')
  }
  return new Proxy(tx, {
    apply(target, self, args) {
      check()
      return Reflect.apply(target as (...a: unknown[]) => unknown, self, args)
    },
    get(target, key) {
      const value = Reflect.get(target, key)
      if (key === 'savepoint') {
        return (...args: unknown[]) => {
          check()
          const run = args.pop() as Run
          return (value as (...a: unknown[]) => unknown).call(target, ...args, (inner: object) =>
            whileAlive(life, run, inner),
          )
        }
      }
      if (key === 'unsafe' || key === 'file' || key === 'notify') {
        return (...args: unknown[]) => {
          check()
          return (value as (...a: unknown[]) => unknown).apply(target, args)
        }
      }
      return value
    },
  })
}

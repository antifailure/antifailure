// Where a migration's record goes, read without a database.
//
// The runner sends each file with the INSERT that records it placed inside
// the file's own transaction, immediately before its final COMMIT. Finding that
// COMMIT means reading the file's statements, and the record has to land there
// and nowhere else. Earlier is inside a string or a function body, which
// changes what the file does; later is after the COMMIT, which is the defect
// this replaced. So every test here asserts the same property: the text sent
// is the file, byte for byte, with exactly one statement added in exactly that
// place, or the file is refused by name before any of it is sent.
//
// Needs no database, so it runs on the machine where a new migration is
// written. migrate.test.ts proves against Postgres that the server reads these
// files the same way.

import { test, describe } from 'node:test'
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { readdir, readFile } from 'node:fs/promises'
import path from 'node:path'
import { recordInside, migrationsDir } from '../src/migrate.ts'

const digest = 'ab'.repeat(32)

function recordOf(name: string, ledger = 'schema_migrations'): string {
  return `INSERT INTO ${ledger} (name, digest) VALUES ('${name}', '${digest}');\n`
}

/** Where the record was put, and the sent text with it taken out again. */
function located(sent: string, name: string): { at: number; rest: string } {
  const record = recordOf(name)
  const at = sent.indexOf(record)
  assert.ok(at >= 0, `the record is not in the sent text:\n${sent}`)
  assert.equal(sent.indexOf(record, at + 1), -1, 'the record is in the sent text twice')
  return { at, rest: sent.slice(0, at) + sent.slice(at + record.length) }
}

// The files that predate opening every migration with BEGIN. The runner still
// applies each as one transaction with its record, as the last statement of one
// simple query, but by hand psql would commit them a statement at a time.
const WITHOUT_TRANSACTION_CONTROL = [
  '0015_adopt_orphaned_directory_users.sql',
  '0016_the_device_sweeper_could_not_delete.sql',
  '0046_the_custom_roles_nothing_stored.sql',
]

describe('the migrations that ship, as the runner sends them', () => {
  test('each has its record before its final COMMIT, or is one of the three with none', async () => {
    const files = (await readdir(migrationsDir)).filter((f) => f.endsWith('.sql')).sort()
    assert.ok(files.length > 0, `no migrations in ${migrationsDir}`)

    const bare: string[] = []
    for (const name of files) {
      const body = await readFile(path.join(migrationsDir, name), 'utf8')
      const sent = recordInside(body, name, digest)

      const commits = [...body.matchAll(/^COMMIT;/gm)]
      if (commits.length === 0) {
        bare.push(name)
        assert.equal(sent, `${body}\n${recordOf(name)}`, `${name}: the record is not the last statement`)
        continue
      }
      const { at, rest } = located(sent, name)
      assert.equal(rest, body, `${name}: the runner sends something other than the file and its record`)
      // Every shipped transaction closes with COMMIT; at the start of a line,
      // which makes this an oracle that does not share the runner's reader.
      assert.equal(at, commits[commits.length - 1]!.index, `${name}: the record is not immediately before the final COMMIT`)
    }

    assert.deepEqual(
      bare,
      WITHOUT_TRANSACTION_CONTROL,
      'a migration has no BEGIN and no COMMIT. The runner applies it as one transaction with ' +
        'its record, but a person running it by hand with psql would commit it a statement at a ' +
        'time. Open it with BEGIN; and close it with COMMIT; like the others.',
    )
  })
})

describe('reading past every place COMMIT can hide', () => {
  // Each one is a statement or a comment that holds the words or the
  // semicolon the reader must not take for the file's own.
  const hiding = [
    '-- COMMIT;',
    '/* COMMIT; */',
    '/* outer /* COMMIT; */ still a comment; COMMIT; */',
    "SELECT 'COMMIT;';",
    "SELECT 'it''s; COMMIT;';",
    "SELECT E'it\\'s; COMMIT;';",
    "SELECT E'it''s \\'; COMMIT;';",
    "SELECT e'\\\\'; SELECT 'after an escaped backslash';",
    "SELECT 'C:\\';",
    "SELECT U&'COMMIT;', b'1010', x'ff';",
    'SELECT 1 AS "COMMIT;";',
    'SELECT 1 AS "a""; COMMIT;";',
    'SELECT $$COMMIT;$$;',
    'SELECT $tag$ $$ COMMIT; $$ $tag$;',
    'DO $$ BEGIN PERFORM 1; END $$;',
    'CREATE FUNCTION f() RETURNS int LANGUAGE plpgsql AS $body$\nBEGIN\n  COMMIT;\n  RETURN 1;\nEND\n$body$;',
    "CREATE FUNCTION g() RETURNS int LANGUAGE plpgsql AS '\nBEGIN\n  RETURN 1; -- it''s COMMIT;\nEND\n';",
    'CREATE RULE r AS ON UPDATE TO t DO ALSO (NOTIFY a; NOTIFY b);',
    'PREPARE p AS SELECT $1::int;',
    'SELECT a$b$ FROM t;',
    'SELECT 1.5e3, 0x1f;',
    'SELECT CASE WHEN true THEN 1 END;',
  ]

  test('in a file that is one transaction, the record is always immediately before the last COMMIT', () => {
    let checked = 0
    for (const a of hiding) {
      for (const b of hiding) {
        const body = `BEGIN;\n${a}\n${b}\nCOMMIT;\n`
        const sent = recordInside(body, '0001_hides_commit.sql', digest)
        const { at, rest } = located(sent, '0001_hides_commit.sql')
        assert.equal(rest, body)
        assert.equal(at, body.length - 'COMMIT;\n'.length, `the record landed early in:\n${body}`)
        checked += 1
      }
    }
    assert.equal(checked, hiding.length ** 2)
  })

  test('in a file with no transaction control, the record is always the last statement', () => {
    for (const a of hiding) {
      for (const b of hiding) {
        const body = `${a}\n${b}\n`
        assert.equal(recordInside(body, '0001_hides_commit.sql', digest), `${body}\n${recordOf('0001_hides_commit.sql')}`)
      }
    }
  })
})

describe('the forms of BEGIN and COMMIT Postgres has', () => {
  const accepted: [string, string][] = [
    ['BEGIN and COMMIT', 'BEGIN;\nSELECT 1;\nCOMMIT;\n'],
    ['lower case', 'begin;\nselect 1;\ncommit;\n'],
    ['WORK and TRANSACTION', 'BEGIN WORK;\nSELECT 1;\nCOMMIT TRANSACTION;\n'],
    ['START TRANSACTION with a mode, and END', 'START TRANSACTION ISOLATION LEVEL SERIALIZABLE;\nSELECT 1;\nEND;\n'],
    ['AND NO CHAIN', 'BEGIN;\nSELECT 1;\nCOMMIT AND NO CHAIN;\n'],
    ['comments around them', '-- header\n/* more */\nBEGIN; -- go\nSELECT 1;\n/* done */ COMMIT; -- end\n-- footer'],
    ['a COMMIT with no semicolon', 'BEGIN;\nSELECT 1;\nCOMMIT'],
    ['SET LOCAL inside', "BEGIN;\nSET LOCAL lock_timeout = '3s';\nSELECT 1;\nCOMMIT;\n"],
  ]
  for (const [title, body] of accepted) {
    test(`${title}: the record goes before the COMMIT`, () => {
      const sent = recordInside(body, '0001_forms.sql', digest)
      const { at, rest } = located(sent, '0001_forms.sql')
      assert.equal(rest, body)
      assert.match(body.slice(at), /^(COMMIT|commit|END)\b/)
    })
  }

  test('a last statement left open is closed before the record', () => {
    assert.equal(recordInside('SELECT 1', '0001_open.sql', digest), `SELECT 1\n;\n${recordOf('0001_open.sql')}`)
    // The newline matters: without it the record would be inside the comment.
    assert.equal(
      recordInside('SELECT 1 -- the end', '0001_open.sql', digest),
      `SELECT 1 -- the end\n;\n${recordOf('0001_open.sql')}`,
    )
    assert.equal(
      recordInside('SELECT 1; -- the end', '0001_open.sql', digest),
      `SELECT 1; -- the end\n${recordOf('0001_open.sql')}`,
    )
  })

  test('a file of nothing but comments is recorded', () => {
    assert.equal(recordInside('-- nothing yet\n', '0001_empty.sql', digest), `-- nothing yet\n\n${recordOf('0001_empty.sql')}`)
  })

  test('the ledger is named as the runner resolved it', () => {
    const sent = recordInside('BEGIN;\nSELECT 1;\nCOMMIT;\n', '0001_ledger.sql', digest, '"public"."schema_migrations"')
    assert.ok(sent.includes(recordOf('0001_ledger.sql', '"public"."schema_migrations"')), sent)
  })
})

describe('files the runner refuses before sending any of them', () => {
  const refused: [string, string, RegExp][] = [
    ['two transactions', 'BEGIN;\nSELECT 1;\nCOMMIT;\nBEGIN;\nSELECT 2;\nCOMMIT;\n', /line 4: BEGIN;/],
    ['work before BEGIN', 'SELECT 1;\nBEGIN;\nSELECT 2;\nCOMMIT;\n', /line 1: SELECT 1;/],
    ['work after COMMIT', 'BEGIN;\nSELECT 1;\nCOMMIT;\nSELECT 2;\n', /line 4: SELECT 2;/],
    ['work after END, in lower case', 'begin;\nselect 1;\nend;\nselect 2;\n', /line 4: select 2;/],
    ['a BEGIN never committed', 'BEGIN;\nSELECT 1;\n', /line 1: BEGIN;/],
    ['a COMMIT with no BEGIN', 'SELECT 1;\nCOMMIT;\n', /line 2: COMMIT;/],
    ['a ROLLBACK at the end', 'BEGIN;\nSELECT 1;\nROLLBACK;\n', /line 3: ROLLBACK;/],
    ['an ABORT in the middle', 'BEGIN;\nSELECT 1;\nABORT;\nBEGIN;\nSELECT 2;\nCOMMIT;\n', /line 3: ABORT;/],
    ['a SAVEPOINT', 'BEGIN;\nSAVEPOINT s;\nSELECT 1;\nRELEASE SAVEPOINT s;\nCOMMIT;\n', /line 2: SAVEPOINT s;/],
    ['COMMIT AND CHAIN', 'BEGIN;\nSELECT 1;\nCOMMIT AND CHAIN;\n', /line 3: COMMIT AND CHAIN;/],
    ['PREPARE TRANSACTION', "BEGIN;\nSELECT 1;\nPREPARE TRANSACTION 'x';\n", /line 3: PREPARE TRANSACTION/],
    ['COMMIT PREPARED', "COMMIT PREPARED 'x';\n", /line 1: COMMIT PREPARED/],
  ]
  for (const [title, body, line] of refused) {
    test(`${title}`, () => {
      assert.throws(
        () => recordInside(body, '0007_refused.sql', digest),
        (err: Error) => {
          assert.match(err.message, /^migration 0007_refused\.sql is not one transaction/)
          assert.match(err.message, /nothing in it was applied/)
          assert.match(err.message, line)
          return true
        },
      )
    })
  }

  test('a SQL-standard function body, whose semicolons do not end its statement', () => {
    assert.throws(
      () =>
        recordInside(
          'BEGIN;\nCREATE FUNCTION f() RETURNS int LANGUAGE sql\nBEGIN /* sic */ ATOMIC SELECT 1; END;\nCOMMIT;\n',
          '0007_atomic.sql',
          digest,
        ),
      /migration 0007_atomic\.sql defines a function with a SQL-standard body \(BEGIN ATOMIC\) on line\n2,/,
    )
  })

  const unclosed: [string, string, RegExp][] = [
    ['a string', "BEGIN;\nSELECT 'never closed;\nCOMMIT;\n", /a quoted string starting on line 2/],
    ['an escaped string', "BEGIN;\nSELECT E'it\\';\nCOMMIT;\n", /a quoted string starting on line 2/],
    ['a quoted name', 'BEGIN;\nSELECT 1 AS "never;\nCOMMIT;\n', /a quoted name starting on line 2/],
    ['a dollar quote', 'BEGIN;\nDO $x$ BEGIN END $$;\nCOMMIT;\n', /a dollar-quoted body \(\$x\$\) starting on line 2/],
    ['a block comment', 'BEGIN;\n/* /* */\nCOMMIT;\n', /a block comment starting on line 2/],
  ]
  for (const [title, body, what] of unclosed) {
    test(`${title} that never closes`, () => {
      assert.throws(() => recordInside(body, '0007_unclosed.sql', digest), what)
    })
  }

  test('a name that could end the literal it is written into', () => {
    for (const name of ["0001_it's.sql", '0001_x.sql; DROP TABLE users', '../0001_x.sql', '0001_UPPER.sql', 'x.sql']) {
      assert.throws(() => recordInside('SELECT 1;\n', name, digest), /is not named NNNN_lower_snake_case\.sql/, name)
    }
  })

  test('a digest that is not a sha256 in hex', () => {
    assert.throws(() => recordInside('SELECT 1;\n', '0001_x.sql', "x'); DROP TABLE users; --"), /not a sha256 in hex/)
    const real = createHash('sha256').update('SELECT 1;\n').digest('hex')
    assert.doesNotThrow(() => recordInside('SELECT 1;\n', '0001_x.sql', real))
  })
})

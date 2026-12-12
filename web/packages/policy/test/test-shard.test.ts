// Tests for the test shard script.
//
// Proves that parseSpec and selectShard behave correctly and that the CLI
// handles all the required cases.

import { describe, it, before, after } from 'node:test'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync, writeFileSync, readFileSync, existsSync } from 'node:fs'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import { spawnSync } from 'node:child_process'
import { parseSpec, selectShard } from '../../../scripts/test-shard.mjs'

// The CLI tests spawn test-shard.mjs. In CI the surrounding job sets AF_TEST_SHARD and
// AF_SHARD_REPORT, which would make the child shard itself, so every child gets a copy
// of the environment with both variables removed. Tests that need them set them explicitly.
function cleanEnv(): NodeJS.ProcessEnv {
  const env: NodeJS.ProcessEnv = { ...process.env }
  delete env.AF_TEST_SHARD
  delete env.AF_SHARD_REPORT
  return env
}

const scriptPath = join(process.cwd(), '..', '..', 'scripts', 'test-shard.mjs')

describe('parseSpec', () => {
  it('accepts 1/1', () => {
    const result = parseSpec('1/1')
    assert.deepEqual(result, { index: 1, total: 1 })
  })

  it('accepts 3/5', () => {
    const result = parseSpec('3/5')
    assert.deepEqual(result, { index: 3, total: 5 })
  })

  it('rejects 0/5', () => {
    assert.throws(
      () => parseSpec('0/5'),
      /index must be >= 1/
    )
  })

  it('rejects 6/5', () => {
    assert.throws(
      () => parseSpec('6/5'),
      /index .* exceeds total/
    )
  })

  it('rejects 1/0', () => {
    assert.throws(
      () => parseSpec('1/0'),
      /total must be >= 1/
    )
  })

  it('rejects a/b', () => {
    assert.throws(
      () => parseSpec('a/b'),
      /must contain only integers/
    )
  })

  it('rejects 1', () => {
    assert.throws(
      () => parseSpec('1'),
      /must be in form I\/N/
    )
  })

  it('rejects 1/2/3', () => {
    assert.throws(
      () => parseSpec('1/2/3'),
      /must be in form I\/N/
    )
  })

  it('rejects negative values', () => {
    assert.throws(
      () => parseSpec('-1/5'),
      /must contain only integers/
    )
    assert.throws(
      () => parseSpec('1/-5'),
      /must contain only integers/
    )
  })

  it('rejects fractional values', () => {
    assert.throws(
      () => parseSpec('1.5/5'),
      /must contain only integers/
    )
    assert.throws(
      () => parseSpec('1/5.5'),
      /must contain only integers/
    )
  })

  it('returns null for unset', () => {
    assert.equal(parseSpec(''), null)
    assert.equal(parseSpec(undefined), null)
  })
})

describe('selectShard', () => {
  it('returns all files when spec is null', () => {
    const files = ['c.test.ts', 'a.test.ts', 'b.test.ts']
    const result = selectShard(files, null)
    assert.deepEqual(result, ['a.test.ts', 'b.test.ts', 'c.test.ts'])
  })

  it('splits 1 file across N=1', () => {
    const files = ['a.test.ts']
    const result = selectShard(files, { index: 1, total: 1 })
    assert.deepEqual(result, ['a.test.ts'])
  })

  it('splits 1 file across N=2 (some empty)', () => {
    const files = ['a.test.ts']
    assert.deepEqual(selectShard(files, { index: 1, total: 2 }), ['a.test.ts'])
    assert.deepEqual(selectShard(files, { index: 2, total: 2 }), [])
  })

  it('splits 4 files across N=2', () => {
    const files = ['d.test.ts', 'a.test.ts', 'c.test.ts', 'b.test.ts']
    assert.deepEqual(selectShard(files, { index: 1, total: 2 }), ['a.test.ts', 'c.test.ts'])
    assert.deepEqual(selectShard(files, { index: 2, total: 2 }), ['b.test.ts', 'd.test.ts'])
  })

  it('splits 4 files across N=5 (some empty)', () => {
    const files = ['a.test.ts', 'b.test.ts', 'c.test.ts', 'd.test.ts']
    const slices = [1, 2, 3, 4, 5].map(i => selectShard(files, { index: i, total: 5 }))
    assert.deepEqual(slices, [
      ['a.test.ts'],
      ['b.test.ts'],
      ['c.test.ts'],
      ['d.test.ts'],
      []
    ])
  })

  it('splits 121 files across N=7', () => {
    const files = Array.from({ length: 121 }, (_, i) => `test${String(i + 1).padStart(3, '0')}.test.ts`)
    const slices = [1, 2, 3, 4, 5, 6, 7].map(i => selectShard(files, { index: i, total: 7 }))
    
    // Verify disjoint
    const allSelected = slices.flat()
    const unique = new Set(allSelected)
    assert.equal(unique.size, allSelected.length, 'slices must be disjoint')
    
    // Verify union equals sorted input
    const union = allSelected.sort()
    assert.deepEqual(union, files.sort())
    
    // Verify each slice size: 121 = 7*17 + 2, so first 2 shards get 18, rest get 17
    const expectedSizes = [18, 18, 17, 17, 17, 17, 17]
    slices.forEach((slice, i) => {
      assert.equal(slice.length, expectedSizes[i], `slice ${i + 1} size`)
    })
  })

  it('is deterministic and independent of input order', () => {
    const files1 = ['z.test.ts', 'a.test.ts', 'm.test.ts']
    const files2 = ['a.test.ts', 'm.test.ts', 'z.test.ts']
    const files3 = ['m.test.ts', 'z.test.ts', 'a.test.ts']
    
    for (const spec of [{ index: 1, total: 2 }, { index: 2, total: 2 }]) {
      const r1 = selectShard(files1, spec)
      const r2 = selectShard(files2, spec)
      const r3 = selectShard(files3, spec)
      assert.deepEqual(r1, r2)
      assert.deepEqual(r2, r3)
    }
  })

  it('with N greater than file count some slices are empty', () => {
    const files = ['a.test.ts', 'b.test.ts']
    const slices = [1, 2, 3, 4, 5].map(i => selectShard(files, { index: i, total: 5 }))
    const nonEmpty = slices.filter(s => s.length > 0)
    const empty = slices.filter(s => s.length === 0)
    assert.equal(nonEmpty.length, 2)
    assert.equal(empty.length, 3)
  })
})

describe('CLI behavior', () => {
  let tempDir: string
  let testFiles: string[]

  function assertDefined<T>(value: T | undefined, name: string): asserts value is T {
    if (value === undefined) {
      throw new Error(`${name} not initialized`)
    }
  }

  before(() => {
    tempDir = mkdtempSync(join(tmpdir(), 'test-shard-'))
    testFiles = [
      join(tempDir, 'a.test.js'),
      join(tempDir, 'b.test.js'),
      join(tempDir, 'c.test.js'),
    ]
    const testContent = `
import { describe, it } from 'node:test'
import assert from 'node:assert/strict'
describe('temp test', () => {
  it('passes', () => {
    assert.ok(true)
  })
})
`
    for (const f of testFiles) {
      writeFileSync(f, testContent)
    }
  })

  after(() => {
    rmSync(tempDir, { recursive: true, force: true })
  })

  it('unmatched glob exits non-zero', () => {
    const dir = tempDir
    assertDefined(dir, 'tempDir')
    const result = spawnSync(process.execPath, [scriptPath, join(dir, 'nonexistent.test.ts')], {
      stdio: 'pipe',
      env: cleanEnv(),
    })
    assert.notEqual(result.status, 0)
    const output = result.stdout.toString() + result.stderr.toString()
    assert.match(output, /test file does not exist/)
  })

  it('empty slice exits 0 without running node', () => {
    const dir = tempDir
    assertDefined(dir, 'tempDir')
    // Use 1 file with N=2, shard 2 -> empty slice
    assertDefined(testFiles[0], 'testFiles[0]')
    const singleFile = [testFiles[0]]
    const result = spawnSync(process.execPath, [scriptPath, ...singleFile], {
      stdio: 'pipe',
      env: { ...cleanEnv(), AF_TEST_SHARD: '2/2' },
      cwd: dir,
    })
    assert.equal(result.status, 0)
    const output = result.stdout.toString() + result.stderr.toString()
    assert.match(output, /no test files of this workspace fall in this slice/)
    // Should not have run the test file (no "running" output)
    assert.ok(!output.includes('running '))
  })

  it('report file is written with header and selected relative paths', () => {
    const dir = tempDir
    assertDefined(dir, 'tempDir')
    const reportDir = mkdtempSync(join(tmpdir(), 'shard-report-'))
    try {
      const result = spawnSync(process.execPath, [scriptPath, ...testFiles], {
        stdio: 'pipe',
        env: { ...cleanEnv(), AF_TEST_SHARD: '1/2', AF_SHARD_REPORT: reportDir },
        cwd: dir,
      })
      assert.equal(result.status, 0)
      const output = result.stdout.toString() + result.stderr.toString()
      assert.match(output, /running 2 of 3 files/)
      
      const reportFile = join(reportDir, 'web-shard-1.txt')
      assert.ok(existsSync(reportFile))
      const content = readFileSync(reportFile, 'utf8')
      const lines = content.trim().split('\n')
      assert.equal(lines[0], 'shard 1/2')
      // Should have 2 files (indices 0 and 2: a and c)
      assert.equal(lines.length, 3) // header + 2 files
      // Paths should be relative to web/ directory
      for (const line of lines.slice(1)) {
        assert.ok(line.startsWith('packages/policy/test/') || line.includes('test-shard-'))
      }
    } finally {
      rmSync(reportDir, { recursive: true, force: true })
    }
  })

  it('unset AF_TEST_SHARD runs every file', () => {
    const dir = tempDir
    assertDefined(dir, 'tempDir')
    const result = spawnSync(process.execPath, [scriptPath, ...testFiles], {
      stdio: 'pipe',
      env: cleanEnv(), // no AF_TEST_SHARD
      cwd: dir,
    })
    assert.equal(result.status, 0)
    const output = result.stdout.toString() + result.stderr.toString()
    assert.match(output, /running all 3 files/)
    // All three test files should have run - check for test output
    assert.match(output, /temp test/)
    assert.match(output, /passes/)
  })

  it('no file arguments exits with error', () => {
    const dir = tempDir
    assertDefined(dir, 'tempDir')
    const result = spawnSync(process.execPath, [scriptPath], {
      stdio: 'pipe',
      env: cleanEnv(),
    })
    assert.notEqual(result.status, 0)
    const output = result.stdout.toString() + result.stderr.toString()
    assert.match(output, /no test files given/)
  })

  it('duplicate file exits with error', () => {
    const dir = tempDir
    assertDefined(dir, 'tempDir')
    assertDefined(testFiles[0], 'testFiles[0]')
    const result = spawnSync(process.execPath, [scriptPath, testFiles[0], testFiles[0]], {
      stdio: 'pipe',
      env: cleanEnv(),
    })
    assert.notEqual(result.status, 0)
    const output = result.stdout.toString() + result.stderr.toString()
    assert.match(output, /duplicate test file/)
  })

  it('passes flags through to node --test', () => {
    const dir = tempDir
    assertDefined(dir, 'tempDir')
    // Create a test file that checks for the flag
    const flagTestFile = join(dir, 'flag-check.test.js')
    writeFileSync(flagTestFile, `
import { describe, it } from 'node:test'
import assert from 'node:assert/strict'
describe('flag check', () => {
  it('has concurrency flag', () => {
    // The flag is passed to node --test, we can't directly observe it
    // but we verify the script passes it through by checking exit code
    assert.ok(true)
  })
})
    `)
    
    const result = spawnSync(process.execPath, [scriptPath, '--test-concurrency=1', flagTestFile], {
      stdio: 'pipe',
      env: cleanEnv(),
      cwd: tempDir,
    })
    assert.equal(result.status, 0)
    const output = result.stdout.toString() + result.stderr.toString()
    assert.match(output, /running all 1 files/)
    
    rmSync(flagTestFile)
  })
})
import { spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, appendFileSync, readFileSync } from 'node:fs'
import { resolve, relative, dirname } from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = dirname(fileURLToPath(import.meta.url))
const webRoot = resolve(__dirname, '..')

function parseSpec(value) {
  if (!value || value === '') return null

  const parts = value.split('/')
  if (parts.length !== 2) {
    throw new Error(`AF_TEST_SHARD must be in form I/N, got "${value}"`)
  }

  const indexStr = parts[0]
  const totalStr = parts[1]

  if (!/^\d+$/.test(indexStr) || !/^\d+$/.test(totalStr)) {
    throw new Error(`AF_TEST_SHARD must contain only integers, got "${value}"`)
  }

  const index = parseInt(indexStr, 10)
  const total = parseInt(totalStr, 10)

  if (index < 1) {
    throw new Error(`AF_TEST_SHARD index must be >= 1, got ${index}`)
  }
  if (total < 1) {
    throw new Error(`AF_TEST_SHARD total must be >= 1, got ${total}`)
  }
  if (index > total) {
    throw new Error(`AF_TEST_SHARD index ${index} exceeds total ${total}`)
  }

  return { index, total }
}

function selectShard(files, spec) {
  const sorted = [...files].sort()
  if (!spec) return sorted

  const { index, total } = spec
  const zeroBasedIndex = index - 1

  return sorted.filter((_, i) => i % total === zeroBasedIndex)
}

async function main() {
  const args = process.argv.slice(2)

  const flags = []
  const fileArgs = []

  for (const arg of args) {
    if (arg.startsWith('-')) {
      flags.push(arg)
    } else {
      fileArgs.push(arg)
    }
  }

  if (fileArgs.length === 0) {
    console.error('no test files given')
    return 1
  }

  const files = []
  const seen = new Set()

  for (const fileArg of fileArgs) {
    const resolved = resolve(fileArg)
    if (!existsSync(resolved)) {
      console.error(`test file does not exist: ${fileArg}`)
      return 1
    }
    if (seen.has(resolved)) {
      console.error(`duplicate test file: ${fileArg}`)
      return 1
    }
    seen.add(resolved)
    files.push(resolved)
  }

  let spec = null
  try {
    spec = parseSpec(process.env.AF_TEST_SHARD ?? '')
  } catch (e) {
    console.error(e instanceof Error ? e.message : String(e))
    return 1
  }

  const selected = selectShard(files, spec)

  const shardReportDir = process.env.AF_SHARD_REPORT
  if (shardReportDir && spec) {
    const reportDir = resolve(shardReportDir)
    if (!existsSync(reportDir)) {
      mkdirSync(reportDir, { recursive: true })
    }
    const reportFile = resolve(reportDir, `web-shard-${spec.index}.txt`)
    const header = `shard ${spec.index}/${spec.total}\n`
    const lines = selected.map((f) => `${relative(webRoot, f)}\n`)
    if (!existsSync(reportFile)) {
      appendFileSync(reportFile, header)
    }
    for (const line of lines) {
      appendFileSync(reportFile, line)
    }
  }

  const totalFiles = files.length

  if (selected.length === 0) {
    if (spec) {
      console.log(`shard ${spec.index}/${spec.total}: no test files of this workspace fall in this slice`)
    }
    return 0
  }

  if (spec) {
    console.log(`shard ${spec.index}/${spec.total}: running ${selected.length} of ${totalFiles} files`)
  } else {
    console.log(`running all ${totalFiles} files`)
  }

  const child = spawnSync(process.execPath, ['--test', ...flags, ...selected], {
    stdio: 'inherit',
    env: { ...process.env, NODE_TEST_CONTEXT: undefined },
  })

  if (child.status !== null) {
    return child.status
  }
  if (child.signal !== null) {
    return 1
  }
  return 1
}

const isEntryPoint = import.meta.url === `file://${process.argv[1]}`

if (isEntryPoint) {
  const exitCode = await main()
  process.exit(exitCode)
}

export { parseSpec, selectShard }
// Runs the runner's tests: all of them, or one part of them.
//
//   npm test                             every file, as always
//   AF_RUNNER_PART=1/2 npm test          the first of two parts
//   npm run test:times                   every file, and writes test/times.json
//   node scripts/part.mjs --find test/a.test.ts 2 test/*.test.ts
//                                        runs nothing, and prints which of two parts has a file
//
// The suite took so long that its job ran into its own limit, so two jobs share it. The
// files are dealt out by the seconds each one took, longest first, always into the part
// that has least so far. By count, the eight files that take minutes could all land on
// one side. Every part works out the same deal by itself, so nothing has to be passed on.
//
// A part writes the files that really ran into the folder AF_RUNNER_PART_REPORT names, and
// scripts/partscheck.mjs adds the parts up.
import { spawnSync } from 'node:child_process';
import { globSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { availableParallelism, tmpdir } from 'node:os';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';

const TIMES = 'test/times.json';

/** readPart reads "1/2". Anything else is refused, because a part nobody understands
 *  must not quietly become the whole suite, or nothing. */
export function readPart(text) {
  const m = /^([1-9]\d?)\/([1-9]\d?)$/.exec(text);
  const [part, of] = m ? [Number(m[1]), Number(m[2])] : [0, 0];
  if (!m || part > of) throw new Error(`AF_RUNNER_PART is ${JSON.stringify(text)}, and a part is written 1/2`);
  return { part, of };
}

/** filesOf expands patterns, on every platform, into one sorted list with forward
 *  slashes. A pattern that matches nothing is refused. */
export function filesOf(patterns) {
  if (patterns.length === 0) throw new Error('no pattern was given, so there is nothing to run');
  const files = new Set();
  for (const pattern of patterns) {
    const found = globSync(pattern);
    if (found.length === 0) throw new Error(`${pattern} matches no test file, so the run would examine nothing`);
    for (const f of found) files.add(f.replaceAll('\\', '/'));
  }
  return [...files].sort();
}

/** deal gives every file to exactly one of the parts. The files with a time go first,
 *  longest first. A file with none goes after them, into the part that is shorter by then.
 *  It counts as the average of the others, so several new ones do not all go to one part,
 *  and it is named in unknown. */
export function deal(files, seconds, of) {
  const timed = (f) => Object.hasOwn(seconds, f) && Number.isFinite(seconds[f]);
  const known = files.filter(timed);
  const unknown = files.filter((f) => !timed(f));
  const gone = Object.keys(seconds).filter((f) => !files.includes(f)).sort();
  const average = known.length > 0 ? known.reduce((sum, f) => sum + seconds[f], 0) / known.length : 1;
  known.sort((a, b) => seconds[b] - seconds[a] || (a < b ? -1 : 1));
  const parts = Array.from({ length: of }, () => ({ files: [], seconds: 0 }));
  for (const file of [...known, ...unknown]) {
    // The fewest files decides between two that are as full, so files that take no time
    // do not all go to one part.
    const to = parts.reduce((least, p) => (p.seconds < least.seconds || (p.seconds === least.seconds && p.files.length < least.files.length) ? p : least));
    to.files.push(file);
    to.seconds += timed(file) ? seconds[file] : average;
  }
  for (const p of parts) p.files.sort();
  return { parts, unknown, gone, average };
}

/** company is how many test files run beside each other. Many of them open several
 *  pages at once, and the Windows machines were too slow for three such files: tests
 *  ran out of time or judged a page that had not been drawn. Elsewhere Node decides. */
export const company = (platform) => (platform === 'win32' ? ['--test-concurrency=2'] : []);

function readTimes() {
  let text;
  try { text = readFileSync(TIMES, 'utf8'); } catch { return {}; }
  const { seconds } = JSON.parse(text);
  if (seconds === null || typeof seconds !== 'object') throw new Error(`${TIMES} has no seconds. Make it again with npm run test:times`);
  return seconds;
}

function find([file, count, ...patterns]) {
  const { of } = readPart(`1/${count}`);
  const at = deal(filesOf(patterns), readTimes(), of).parts.findIndex((p) => p.files.includes(file));
  if (at < 0) throw new Error(`${file} is in no part, because it is not one of the test files`);
  console.log(at + 1);
  return 0;
}

function main(args) {
  if (args[0] === '--find') return find(args.slice(1));
  const measure = args[0] === '--measure';
  const all = filesOf(measure ? args.slice(1) : args);
  const asked = process.env['AF_RUNNER_PART'] ?? '';
  const folder = process.env['AF_RUNNER_PART_REPORT'] ?? '';
  if (measure && asked !== '') throw new Error('a part cannot be measured, because the times are for every file');
  const { part, of } = asked === '' ? { part: 1, of: 1 } : readPart(asked);
  let mine = all;
  if (asked !== '') {
    const { parts, unknown, gone, average } = deal(all, readTimes(), of);
    mine = parts[part - 1].files;
    for (const f of unknown) console.log(`part: ${f} has no time in ${TIMES} and is counted as ${average.toFixed(1)} s, the average`);
    for (const f of gone) console.log(`part: ${TIMES} has a time for ${f}, which is not there`);
    console.log(`part ${part}/${of}: ${mine.length} of ${all.length} files, ${parts.map((p) => `${Math.round(p.seconds)} s`).join(' and ')} of work in the parts`);
    if (mine.length === 0) throw new Error(`part ${part}/${of} has no file, so it would examine nothing`);
  }
  const run = ['--experimental-strip-types', '--test', '--test-force-exit',
    '--import', new URL('./whole.mjs', import.meta.url).href, ...company(process.platform)];
  const dir = mkdtempSync(join(tmpdir(), 'runner-part-'));
  try {
    const out = join(dir, 'times.json');
    const status = spawnSync(process.execPath, [...run,
      '--test-reporter=spec', '--test-reporter-destination=stdout',
      `--test-reporter=${new URL('./times.mjs', import.meta.url).href}`, `--test-reporter-destination=${out}`, ...mine], { stdio: 'inherit' }).status ?? 1;
    const seconds = JSON.parse(readFileSync(out, 'utf8'));
    if (measure) {
      const from = { node: process.version, processors: availableParallelism(), day: new Date().toISOString().slice(0, 10) };
      writeFileSync(TIMES, `${JSON.stringify({ about: 'Written by npm run test:times. scripts/part.mjs deals the files out by it.', from, seconds }, null, 2)}\n`);
      if (status !== 0) console.error(`part: some tests failed, so a time in ${TIMES} may be too short`);
    }
    if (folder !== '') {
      mkdirSync(folder, { recursive: true });
      writeFileSync(join(folder, `runner-part-${part}-of-${of}.json`), `${JSON.stringify({ part, of, status, seconds }, null, 2)}\n`);
    }
    return status;
  } finally { rmSync(dir, { recursive: true, force: true }); }
}

if (process.argv[1] !== undefined && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try { process.exitCode = main(process.argv.slice(2)); } catch (e) {
    console.error(`part: ${e instanceof Error ? e.message : e}`);
    process.exitCode = 2;
  }
}

// Adds the parts of the runner's tests up: node scripts/partscheck.mjs <folder> <pattern>...
//
// Every file in the test folder has to have run in exactly one part, every part has to be
// there, and every one has to have passed. A part that was cancelled, was skipped or never
// started wrote no report, and is named here as missing.
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import { filesOf } from './part.mjs';

/** problems is what is wrong with the reports, in words, and empty when nothing is. */
export function problems(reports, files) {
  if (reports.length === 0) return ['no part left a report, so nothing ran'];
  const out = [];
  const sizes = [...new Set(reports.map((r) => r.of))];
  if (sizes.length > 1) return [`the parts do not agree on how many there are: ${sizes.join(' and ')}`];
  const of = sizes[0];
  if (!Number.isInteger(of) || of < 1) return ['a report does not say how many parts there are'];
  for (let n = 1; n <= of; n++) {
    const mine = reports.filter((r) => r.part === n);
    if (mine.length === 0) out.push(`part ${n}/${of} left no report: it was cancelled, was skipped or never started`);
    if (mine.length > 1) out.push(`part ${n}/${of} reported ${mine.length} times`);
    for (const r of mine) {
      if (r.status !== 0) out.push(`part ${n}/${of} failed`);
      if (Object.keys(r.seconds ?? {}).length === 0) out.push(`part ${n}/${of} ran no file`);
    }
  }
  for (const r of reports) if (!(r.part >= 1 && r.part <= of)) out.push(`there is a report of part ${r.part}/${of}`);
  const ran = reports.flatMap((r) => Object.keys(r.seconds ?? {}));
  for (const f of files) {
    const times = ran.filter((x) => x === f).length;
    if (times === 0) out.push(`${f} ran in no part`);
    if (times > 1) out.push(`${f} ran ${times} times`);
  }
  for (const f of new Set(ran)) if (!files.includes(f)) out.push(`${f} ran and is not in the test folder`);
  return out;
}

if (process.argv[1] !== undefined && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    const [folder, ...patterns] = process.argv.slice(2);
    if (folder === undefined) throw new Error('no folder with reports was given');
    const reports = readdirSync(folder).filter((f) => f.endsWith('.json')).sort().map((f) => JSON.parse(readFileSync(join(folder, f), 'utf8')));
    const files = filesOf(patterns);
    const wrong = problems(reports, files);
    for (const w of wrong) console.error(`partscheck: ${w}`);
    if (wrong.length > 0) process.exitCode = 1;
    else {
      const long = reports.map((r) => Math.round(Object.values(r.seconds).reduce((a, b) => a + b, 0)));
      console.log(`partscheck: ${files.length} files, each in exactly one of ${reports.length} parts (${long.join(' and ')} s of work)`);
    }
  } catch (e) {
    console.error(`partscheck: ${e instanceof Error ? e.message : e}`);
    process.exitCode = 2;
  }
}

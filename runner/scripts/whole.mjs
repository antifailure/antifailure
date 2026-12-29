// Loaded into every test file by scripts/part.mjs, and into the run that collects their
// results by scripts/times.mjs, so that what they report arrives whole.
//
// With `--test-force-exit`, Node ends a process while its last results can still be waiting
// to be written, and drops them: https://github.com/nodejs/node/issues/67149. A file loses
// its last tests that way, and the run itself its summary. The run then counts fewer tests
// and, where one failed, can be red without naming it. On 28 December 2026 22 tests of
// secret_every_split.test.ts were missing from a green run.
//
// Writing at once leaves nothing waiting. If something is left all the same, because a
// later Node does this another way, the process fails and says why.
import { writeSync } from 'node:fs';

process.stdout._handle?.setBlocking?.(true);
process.on('exit', () => {
  const left = process.stdout.writableLength ?? 0;
  if (left === 0) return;
  writeSync(2, `whole: ${left} bytes of the results were never written, so some tests are missing from the count\n`);
  process.exitCode = 1;
});
// Trial only: every test file notes what it still waits for.
import { rmSync as gone, writeFileSync as note } from 'node:fs';
if (process.env.ALIVE && /\.test\.ts$/.test(process.argv[1] ?? '')) {
  const name = process.argv[1].split(/[\\/]/).pop(); const to = `${process.env.ALIVE}/${name}`;
  const beat = () => { const c = {}; for (const r of process.getActiveResourcesInfo()) c[r] = (c[r] ?? 0) + 1; note(to, `${name} pid ${process.pid} at ${new Date().toISOString().slice(11, 19)} waits for ${JSON.stringify(c)}`); };
  setInterval(beat, 5_000).unref(); process.on('exit', () => gone(to, { force: true }));
}

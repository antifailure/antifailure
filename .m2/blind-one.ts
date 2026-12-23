// blind-one.ts <ios|electron> <name> <variant>: inspects one sealed application once and writes the report
import { execFileSync, spawn } from 'node:child_process';
import { existsSync, mkdirSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:net';
import { join, resolve } from 'node:path';
import { inspectReal } from '../runner/test/fixtures/native/run.ts';
const [, , kind, name, variant] = process.argv as [string, string, 'ios' | 'electron', string, string];
const dir = resolve('.m2/blind', kind, name); let base: string | undefined;
if (existsSync(join(dir, 'server.mjs'))) {
  const port = await new Promise<number>((ok) => { const s = createServer().listen(0, '127.0.0.1', () => { const p = (s.address() as { port: number }).port; s.close(() => ok(p)); }); });
  const child = spawn(process.execPath, [join(dir, 'server.mjs')], { env: { ...process.env, PORT: String(port), APP_VARIANT: variant }, stdio: 'inherit' }); process.on('exit', () => child.kill());
  base = `http://127.0.0.1:${port}`; for (let i = 0; i < 50; i++) { if (await fetch(base).then(() => true, () => false)) break; await new Promise((r) => setTimeout(r, 200)); }
}
const id = `dev.antifailure.blind.${name.toLowerCase()}`;
const path = kind === 'ios' ? execFileSync('bash', ['runner/test/fixtures/native/ios/build.sh', join(dir, 'App.swift'), name, id, resolve('.m2/built')]).toString().trim() : dir;
const r = await inspectReal(kind, path, { id, env: { APP_VARIANT: variant }, maxMs: 100 * 60_000, ...(base ? { base } : {}) });
mkdirSync('blind-reports', { recursive: true }); writeFileSync(`blind-reports/${name}-${variant}.json`, JSON.stringify(r, null, 1));
console.log(`B ${name} ${variant}: ${r.verdict} in ${Math.round(r.durationMs / 1000)} s. ${r.findings.length} findings, ${r.unfinished.length} unfinished`);
process.exit(0);

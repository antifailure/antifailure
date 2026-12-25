// Runs the inspection on one of the programs here, healthy or with one fault.
import { cpSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import type { TerminalWorkflow } from '../../../src/drivers/terminal.ts';
import { inspectTerminal } from '../../../src/ui-terminal/inspect.ts';
import type { TerminalReport } from '../../../src/ui-terminal/types.ts';

const HERE = import.meta.dirname;
/** AF is the engine's binary, which keeps a program in. Without it these tests
 *  would prove nothing, so they do not pass quietly. */
export const AF = process.env['AF_BINARY'] ?? join(HERE, '../../../../bin/af');
export const WORKFLOWS = {
  parcels: [{ name: 'parcels-add', command: process.execPath, args: ['parcels.mjs', 'add', 'blue bicycle'], expect: ['"Added blue bicycle"'] }, { name: 'parcels-remote', command: process.execPath, args: ['parcels.mjs', 'remote'], expect: ['"a red box"'] }],
  seating: [{ name: 'seating', command: 'python3', args: ['seating.py'], input: ['Ada', '3', '2026-03-14', 'hunter22', 'y'], expect: ['"Noted for Ada, 3 guests, by the window."'] }],
  board: [{ name: 'board', command: process.execPath, args: ['board.mjs'], screen: { rows: 24, cols: 90 }, input: ['j', 'q'], expect: ['"Board"'] }],
} satisfies Record<string, TerminalWorkflow[]>;
export type Which = keyof typeof WORKFLOWS;

export async function inspectWith(which: Which, ...faults: string[]): Promise<TerminalReport> {
  const dir = mkdtempSync(join(tmpdir(), 'uiterm-fixture-'));
  mkdirSync(join(dir, 'app')); const file = which === 'seating' ? 'seating.py' : `${which}.mjs`;
  cpSync(join(HERE, file), join(dir, 'app', file));
  if (faults.length > 0) {
    const path = join(dir, 'app', file); const was = readFileSync(path, 'utf8'); const list = JSON.stringify(faults);
    for (const fault of faults) if (!was.includes(`bad('${fault}')`) && !was.includes(`bad("${fault}")`)) throw new Error(`${file} has no fault called ${fault}`);
    const now = was.replace('new Set([])', `new Set(${list})`).replace('FAULTS = set()', `FAULTS = set(${list})`);
    if (now === was) throw new Error('the fault was not turned on');
    writeFileSync(path, now);
  }
  const server = createServer((q, r) => { r.setHeader('content-type', 'application/json'); r.end(q.url === '/parcels' ? '[{"id":1,"text":"a red box"},{"id":2,"text":"a parcel of tea"}]' : q.url === '/jobs' ? '["Rake the yard"]' : 'null'); });
  await new Promise<void>((r) => server.listen(0, '127.0.0.1', r));
  try {
    return await inspectTerminal({ baseURL: `http://127.0.0.1:${(server.address() as AddressInfo).port}`, workDir: join(dir, 'app'), workflows: WORKFLOWS[which] as TerminalWorkflow[], doc: { seed: 't' }, af: AF, ...(process.env['UITERM_SAY'] ? { say: (t: string) => { process.stderr.write(`${t}\n`); } } : {}) });
  } finally { server.closeAllConnections(); server.close(); rmSync(dir, { recursive: true, force: true }); }
}

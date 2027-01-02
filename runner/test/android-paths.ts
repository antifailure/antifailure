import { createHash } from 'node:crypto';
import { readFileSync, writeFileSync } from 'node:fs';
import { walk, type AxNode } from '../src/drivers/ax.ts';
import { cases } from './platform-cases.ts';

const working = cases.filter(item => !item.injectBug);

// The mobile snapshot folds adjacent buttons with the same name into one.
export function checkShopButtons(root: AxNode) {
  const names = new Set<string>();
  for (const { node } of walk(root)) {
    if (node.role !== 'button') continue;
    if (names.has(node.name)) throw new Error('Ambiguous shop button');
    names.add(node.name);
  }
}

export function fingerprint(value: unknown) {
  return createHash('sha256').update(JSON.stringify(value)).digest('hex');
}

export function shopPaths(start: string, receipts: Map<string, string>) {
  return {
    version: 1,
    start,
    paths: Array.from(receipts, ([label, receipt]) => ({
      button: fingerprint(label),
      receipt: fingerprint(receipt),
    })),
  };
}

// Resolve only complete, known paths. Never use file contents as selectors or test names.
export function validateShop(record: ReturnType<typeof shopPaths>) {
  const remaining = new Set(working);
  if (record.version !== 1 || typeof record.start !== 'string' || !/^[a-f0-9]{64}$/.test(record.start)
    || !Array.isArray(record.paths) || record.paths.length !== working.length) {
    throw new Error('Invalid shop recording');
  }
  return record.paths.map(({ button, receipt }) => {
    const flow = working.find(item => fingerprint(item.action) === button);
    if (!flow || !remaining.delete(flow) || fingerprint(flow.expected) !== receipt) {
      throw new Error('Unexpected button or wrong starting receipt');
    }
    return { flow, receipt };
  });
}

export function loadShop(file: string) {
  try {
    const record: ReturnType<typeof shopPaths> = JSON.parse(readFileSync(file, 'utf8'));
    return { start: record.start, paths: validateShop(record) };
  } catch {
    throw new Error('Blocked: missing or invalid shop recording');
  }
}

export function saveShop(file: string, record: ReturnType<typeof shopPaths>) {
  validateShop(record);
  try {
    writeFileSync(file, JSON.stringify(record), { flag: 'wx', mode: 0o600 });
  } catch {
    throw new Error('Blocked: choose a new writable file for the shop recording');
  }
}

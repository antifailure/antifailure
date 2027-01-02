import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { fromAndroid } from '../src/drivers/axsource.ts';
import { checkShopButtons, fingerprint, loadShop, saveShop, shopPaths, validateShop } from './android-paths.ts';
import { cases } from './platform-cases.ts';

const working = cases.filter(item => !item.injectBug).reverse();
const start = fingerprint({ controls: working.map(item => item.action) });
const record = shopPaths(start, new Map(working.map(item => [item.action, item.expected])));

test('saved shop paths survive a process boundary without storing phone text', t => {
  const dir = mkdtempSync(join(tmpdir(), 'android-shop-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const file = join(dir, 'paths.json');
  saveShop(file, record);
  assert.throws(() => saveShop(file, record), /new writable file/);
  const data = readFileSync(file, 'utf8');
  for (const item of working) {
    assert.ok(!data.includes(item.action) && !data.includes(item.expected));
  }
  const module = new URL('./android-paths.ts', import.meta.url);
  const child = spawnSync(process.execPath, ['--input-type=module', '-e', `
    import { loadShop } from '${module.href}';
    const { start, paths } = loadShop(process.argv[1]);
    console.log(JSON.stringify([start, paths.map(p => p.flow.id)]));
  `, file], { encoding: 'utf8' });
  assert.equal(child.status, 0);
  assert.deepEqual(JSON.parse(child.stdout), [start, working.map(item => item.id)]);
  writeFileSync(file, 'private invalid input');
  assert.throws(() => loadShop(file), { message: 'Blocked: missing or invalid shop recording' });
});

test('reject incomplete, repeated or changed shop paths before replay', () => {
  const first = record.paths[0]!;
  for (const paths of [
    record.paths.slice(1),
    record.paths.map(() => first),
    [{ ...first, receipt: fingerprint(working[0]!.broken) }, ...record.paths.slice(1)],
    [{ ...first, button: fingerprint('unknown') }, ...record.paths.slice(1)],
  ]) {
    assert.throws(() => validateShop({ ...record, paths }));
  }
  assert.throws(() => validateShop({ ...record, version: 2 }));
});

test('reject adjacent duplicate buttons before the snapshot combines them', () => {
  const button = '<android.widget.Button text="fixture" enabled="true" />';
  checkShopButtons(fromAndroid(`<hierarchy>${button}</hierarchy>`));
  const duplicate = fromAndroid(`<hierarchy>${button}${button}</hierarchy>`);
  assert.throws(() => checkShopButtons(duplicate), /Ambiguous shop button/);
});

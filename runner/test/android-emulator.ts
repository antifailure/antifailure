import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { adbPath, androidPlatform } from '../src/drivers/android.ts';
import { runMobile } from '../src/drivers/mobile.ts';
import { cases, checkOutcome, rounds } from './platform-cases.ts';

test('Android: five working and five broken flows, three times', async t => {
  const serial = process.env['ANDROID_SERIAL'];
  assert.ok(serial && /^emulator-\d+$/.test(serial), 'Set ANDROID_SERIAL to the test emulator');
  const appPackage = 'dev.antifailure.probe';
  const app = androidPlatform({ serial, appPackage, appActivity: '.MainActivity' });
  const artifacts = mkdtempSync(join(tmpdir(), 'af-android-'));
  t.diagnostic('Recordings: ' + artifacts);
  const previous = new Map<string, string>();
  for (const round of rounds) {
    for (const item of cases) {
      const name = 'round-' + round + '-' + item.name;
      await t.test(name + ' should ' + item.verdict, async t => {
        let screen = '';
        const targets: string[] = [];
        const [result] = await runMobile({
          serverURL: 'http://127.0.0.1:4723',
          artifacts,
          settle: { budgetMs: 3000 },
          workflows: [{ name, description: item.action, expect: ['"' + item.expected + '"'] }],
          platform: {
            ...app,
            async restart(session) {
              await app.restart(session);
              execFileSync(adbPath(), ['-s', serial, 'shell', 'am', 'start', '-W',
                '-n', appPackage + '/.ShopActivity', '--ez', 'broken', String(item.injectBug)]);
            },
            locator(label) {
              targets.push(label);
              return app.locator(label);
            },
            parse(source) {
              screen = source;
              return app.parse(source);
            },
          },
        });
        assert.ok(result);
        const { outcome, steps } = result;
        const observed = outcome.verdict + ': ' + outcome.cause;
        t.diagnostic(observed + ' ' + outcome.detail);
        const last = previous.get(item.name);
        previous.set(item.name, observed);
        if (last) assert.equal(observed, last, 'Result changed since the previous round');
        checkOutcome(item.verdict, outcome);
        assert.deepEqual(targets, [item.action]);
        assert.ok(steps.includes('Press a control'));
        const receipt = item.injectBug ? item.broken : item.expected;
        assert.ok(screen.includes('text="' + receipt + '"'), 'No receipt showing ' + receipt);
        assert.ok(!JSON.stringify(outcome).includes(receipt));
      });
    }
  }
});

import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test, type TestContext } from 'node:test';
import { fileURLToPath } from 'node:url';

function fixture(t: TestContext) {
  const root = mkdtempSync(join(tmpdir(), 'mobile build '));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const sdk = join(root, 'private SDK');
  const out = join(root, 'results');
  for (const cmd of ['bash', 'dirname', 'mkdir', 'rm', 'ls', 'sort', 'tail', 'mktemp', 'mv', 'cat']) {
    symlinkSync(existsSync('/bin/' + cmd) ? '/bin/' + cmd : '/usr/bin/' + cmd, join(root, cmd));
  }
  function build(platform: 'ios' | 'android', missing?: RegExp) {
    const script = new URL('../../examples/mobile-probe/' + platform + '/build.sh', import.meta.url);
    const run = spawnSync(fileURLToPath(script), [out], {
      encoding: 'utf8', env: { PATH: root, ANDROID_HOME: sdk },
    });
    assert.ifError(run.error);
    assert.ok(run.status, run.stderr);
    assert.equal(run.stdout, '');
    const path = join(out, 'probe-' + platform + '-build.json');
    if (!missing) {
      assert.equal(existsSync(path), false);
      return run;
    }
    assert.ok(run.stderr.includes(path), run.stderr);
    const report = JSON.parse(readFileSync(path, 'utf8'));
    assert.equal(report.platform, platform);
    assert.equal(report.outcome.verdict, 'blocked');
    assert.equal(report.outcome.cause, 'environment-incomplete');
    assert.match(report.outcome.detail, missing);
    assert.deepEqual(report.steps, []);
    assert.ok(!JSON.stringify(report).includes(root));
    return run;
  }
  return { build, sdk, root };
}

test('missing Xcode blocks the probe, but a compiler error does not', { skip: process.platform === 'win32' }, t => {
  const { build, root } = fixture(t);
  build('ios', /Xcode/);
  for (const cmd of ['xcrun', 'codesign', 'plutil']) {
    writeFileSync(join(root, cmd), '#!/bin/bash\n[[ "$*" == *--find* || "$*" == *--show-sdk-path* ]] || exit 42\n', { mode: 0o755 });
  }
  assert.equal(build('ios').status, 42);
  writeFileSync(join(root, 'xcrun'), '#!/bin/bash\nexit 1\n');
  build('ios', /Select Xcode.*Simulator SDK/);
});

test('Android names the missing dependency even when the SDK is empty', { skip: process.platform === 'win32' }, t => {
  const { build, sdk, root } = fixture(t);
  build('android', /ANDROID_HOME/);
  mkdirSync(sdk);
  build('android', /build-tools/i);
  const tools = join(sdk, 'build-tools/35');
  mkdirSync(tools, { recursive: true });
  build('android', /platform/i);
  mkdirSync(join(sdk, 'platforms/android-35'), { recursive: true });
  build('android', /android.jar/);
  writeFileSync(join(sdk, 'platforms/android-35/android.jar'), '');
  build('android', /aapt2/);
  for (const cmd of ['aapt2', 'd8', 'zipalign', 'apksigner']) {
    symlinkSync('/bin/bash', join(tools, cmd));
  }
  build('android', /javac/);
  for (const cmd of ['javac', 'keytool']) {
    writeFileSync(join(root, cmd), '#!/bin/bash\nexit 1\n', { mode: 0o755 });
  }
  build('android', /javac/);
  writeFileSync(join(root, 'javac'), '#!/bin/bash\nexit 0\n');
  build('android', /keytool/);
});

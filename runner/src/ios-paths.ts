import { readFile, writeFile } from 'node:fs/promises';
import { listSimulators } from './drivers/ios.ts';
import { runIOSPaths } from './drivers/iospaths.ts';

async function main() {
  const [mode, bundleId, file, ...extra] = process.argv.slice(2);
  const udid = process.env.AF_IOS_SIMULATOR;
  if (!udid || !bundleId || !file || extra.length || !['discover', 'replay'].includes(mode ?? '')
    || process.env.AF_ISOLATED_TEST_APP !== bundleId) {
    console.error('Set AF_IOS_SIMULATOR and AF_ISOLATED_TEST_APP for a disposable, offline test app.');
    console.error('Usage: node src/ios-paths.ts discover|replay BUNDLE_ID FILE');
    return 2;
  }
  if (!(await listSimulators()).some(device => device.udid === udid && device.state === 'Booted')) {
    console.error('Blocked: boot the selected iOS simulator first.');
    return 2;
  }
  const result = await runIOSPaths({
    udid, bundleId, port: 4723,
    ...(mode === 'replay' && { replay: JSON.parse(await readFile(file, 'utf8')) }),
  });
  switch (result.verdict) {
    case 'recorded':
      await writeFile(file, JSON.stringify(result.baseline, null, 2), { flag: 'wx', mode: 0o600 });
      console.log('Recorded ' + result.baseline.paths.length + ' paths. Review before using as a baseline.');
      if (result.baseline.limited) console.log('Reached the path or depth limit. Some buttons were not tried.');
      return 0;
    case 'pass':
      console.log('Matched ' + result.paths + ' saved paths.');
      return 0;
    default:
      console.error(result.verdict + ': ' + result.detail);
      return result.verdict === 'fail' ? 1 : 2;
  }
}

process.exitCode = await main().catch(() => {
  console.error('Blocked: check Xcode and the paths file. Discovery needs a new file.');
  return 2;
});

// Inspects one application on a real device or window and prints the report.
//   node --experimental-strip-types run.ts <ios|electron> <application> [bundle id]
// AF_NATIVE_BASE is the backend's address, AF_ELECTRON_BINARY and
// AF_IOS_DEVICE what it runs on, and names starting with NOTES_ go to the
// application.
import { inspectNative } from '../../../src/ui-native/inspect.ts';
import { openBackend } from '../../../src/ui-native/backend.ts';
import { openElectronApp } from '../../../src/ui-native/electron.ts';
import { openIOS } from '../../../src/ui-native/ios.ts';
import { prepareSimulator } from '../../../src/drivers/ios.ts';
import { childEnvironment } from '../../../src/drivers/childenv.ts';

export async function inspectReal(kind: 'ios' | 'electron', path: string, o: { readonly base?: string; readonly id?: string; readonly env?: Readonly<Record<string, string>>; readonly maxMs?: number; readonly credentials?: { readonly email?: string; readonly password?: string } }) {
  const backend = o.base ? await openBackend(o.base) : undefined;
  const env = { ...o.env, ...(backend ? { AF_BASE_URL: backend.url } : {}) };
  try {
    const app = kind === 'electron'
      ? await openElectronApp({ executablePath: process.env['AF_ELECTRON_BINARY']!, args: [...(process.platform === 'linux' ? ['--no-sandbox'] : []), path], env: childEnvironment(process.env, env, [], { gui: true }) })
      : await (async () => { const target = { udid: process.env['AF_IOS_DEVICE']!, app: path, bundleId: o.id!, environment: env }; await prepareSimulator(target); return openIOS(target, process.env['AF_APPIUM'] ?? 'http://127.0.0.1:4723'); })();
    return await inspectNative({ app, seed: 'native', maxMs: o.maxMs ?? 45 * 60_000, ...(process.env['AF_NATIVE_TIMES'] ? { said: (q, ms) => console.error(`    ${(ms / 1_000).toFixed(1)} s ${q}`) } : {}), ...(backend ? { backend } : {}), ...(o.credentials ? { credentials: o.credentials } : {}) });
  } finally { await backend?.close(); }
}

if (import.meta.filename === process.argv[1]) {
  const [, , kind, path, id] = process.argv;
  const env = Object.fromEntries(Object.entries(process.env).filter((e): e is [string, string] => e[0].startsWith('NOTES_') && e[1] !== undefined));
  console.log(JSON.stringify(await inspectReal(kind as 'ios' | 'electron', path!, { env, ...(id ? { id } : {}), ...(process.env['AF_NATIVE_BASE'] ? { base: process.env['AF_NATIVE_BASE'] } : {}) }), null, 1));
  process.exit(0);
}

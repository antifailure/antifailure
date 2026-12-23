// Where a program runs while it is used in ways nobody wrote down.
//
// In a copy of the project, with an empty home, and with the kernel refusing
// everything else: the real project, the real home, every other program on this
// machine, and every address but its own server's. Without all of that there is
// no place, and then nothing is tried.

import { AsyncLocalStorage } from 'node:async_hooks';
import { accessSync, constants, mkdtempSync, readFileSync, realpathSync, rmSync, statSync } from 'node:fs';
import { copyFile, lstat, mkdir, readdir, readlink, realpath, rm, symlink, writeFile } from 'node:fs/promises';
import { createSocket } from 'node:dgram';
import { createServer } from 'node:net';
import { homedir, tmpdir } from 'node:os';
import { basename, delimiter, dirname, isAbsolute, join, relative, resolve, sep } from 'node:path';
import { runPiped, type Program } from './session.ts';

/** What a package manager or a compiler put there. The copy points at the real
 *  one, which the kernel lets the program read and not change. */
const LINKED: ReadonlySet<string> = new Set(['node_modules', '.venv', 'venv', 'vendor', '.yarn', '.pnpm-store']);
/** Where a project keeps what opens something else. It is not copied, so a
 *  program that is being tried out never holds it. */
const PRIVATE = /^(?:\.env(?!.*\.(?:example|sample|template)$).*|.*\.(?:pem|key|p12|pfx|jks|keystore|kdbx|tfstate|tfvars)|\.npmrc|\.netrc|\.pypirc|\.pgpass|\.git-credentials|\.aws|\.ssh|\.gnupg|\.kube|\.docker|\.azure|\.config|id_(?:rsa|dsa|ecdsa|ed25519).*|kubeconfig.*|(?:service-account|credentials?|secrets?).*)$/i;
const SKIP: ReadonlySet<string> = new Set(['.git', '.antifailure', '.next', '.gradle', 'target']);
const MAX_FILES = 5_000;
const MAX_BYTES = 200_000_000;
/** Below this many files every check has a copy of its own. */
const FEW = 400;
/** A file of this size is copied once for all checks. */
const LARGE = 1_000_000;
/** What every program needs to start at all. */
const SYSTEM = ['/usr', '/lib', '/lib64', '/bin', '/sbin', '/opt', '/etc', '/proc', '/dev/urandom', '/dev/random'];
const DEVICES = ['/dev/null', '/dev/zero', '/dev/tty', '/dev/ptmx', '/dev/pts'];
/** The variables that say who and where a person is, and nothing they own. */
const KEPT = /^(?:PATH|LANG|LC_\w+|TZ|USER|LOGNAME|SHELL|SYSTEMROOT|COMSPEC|PATHEXT|WINDIR)$/;

export interface Room { readonly cwd: string; readonly home: string; at(p: { command: string; args: readonly string[] }, env?: Readonly<Record<string, string>>): Program }
export interface Place {
  /** alone is true when no two checks share a directory. */
  readonly alone: boolean;
  /** left is what is not in the copy, for the report. */
  readonly left: readonly string[];
  room(env?: Readonly<Record<string, string>>): Promise<Room>;
  /** during removes every room that was made in it, when it is over. */
  during<T>(act: () => Promise<T>): Promise<T>;
  dispose(): Promise<void>;
}

const temps = new Set<string>();
// In one step, so that a run that is ended in between still knows of it.
const temp = (what: string) => { const d = realpathSync(mkdtempSync(join(tmpdir(), `af-terminal-${what}-`))); temps.add(d); return d; };
const gone = async (d: string) => { await rm(d, { recursive: true, force: true, maxRetries: 3 }).catch(() => undefined); temps.delete(d); };
/** sweep removes every copy at once, for a run that is being ended. */
export function sweep(): void { for (const d of [...temps]) { try { rmSync(d, { recursive: true, force: true, maxRetries: 5, retryDelay: 50 }); } catch { /* The next line of defence is the system's own cleaning. */ } temps.delete(d); } }

const within = (dir: string, path: string) => { const r = relative(dir, path); return r === '' || !r.startsWith('..') && !isAbsolute(r); };

interface Plan { readonly dirs: string[]; readonly files: string[]; readonly large: string[]; readonly links: { readonly at: string; readonly to: string }[]; readonly packages: string[]; readonly left: string[] }
/** plan is what the copy will have. A link that leaves the project is not in it. */
async function plan(root: string): Promise<Plan | string> {
  const out: Plan = { dirs: [], files: [], large: [], links: [], packages: [], left: [] }; let bytes = 0; const todo = ['.'];
  while (todo.length > 0) {
    const dir = todo.pop()!;
    for (const e of await readdir(join(root, dir), { withFileTypes: true })) {
      const at = join(dir, e.name); const path = join(root, at);
      if (SKIP.has(e.name)) continue;
      if (PRIVATE.test(e.name)) { out.left.push(at); continue; }
      if (e.isSymbolicLink()) {
        const to = resolve(dirname(path), await readlink(path)); const real = await realpath(path).catch(() => undefined);
        if (within(root, to) && real !== undefined && within(root, real)) out.links.push({ at, to: relative(root, to) }); else out.left.push(at);
        continue;
      }
      if (e.isDirectory()) { if (LINKED.has(e.name)) out.packages.push(at); else { out.dirs.push(at); todo.push(at); } continue; }
      if (!e.isFile()) continue;
      const n = (await lstat(path)).size; bytes += n; (n >= LARGE ? out.large : out.files).push(at);
      if (out.files.length + out.large.length > MAX_FILES || bytes > MAX_BYTES) return `the project has more than ${MAX_FILES} files or ${MAX_BYTES / 1_000_000} MB, which is too much to copy`;
    }
  }
  return out;
}

const executable = (p: string) => { try { accessSync(p, constants.X_OK); return statSync(p).isFile(); } catch { return false; } };
/** which is the file a command is, looked for as a shell looks for it. */
export function which(command: string, cwd: string, path = process.env['PATH'] ?? ''): string | undefined {
  if (/[\\/]/.test(command)) { const p = resolve(cwd, command); return executable(p) ? p : undefined; }
  for (const d of path.split(delimiter)) if (d && executable(join(d, command))) return join(d, command);
  return undefined;
}
/** toolchain is where an interpreter lives, with its libraries. Never a home
 *  directory or anything that has one in it. */
function toolchain(file: string): string[] {
  const out = [file]; const home = homedir(); const dir = dirname(realpathSync(file)); out.push(realpathSync(file));
  const top = basename(dir) === 'bin' ? dirname(dir) : dir;
  if (!SYSTEM.some((s) => within(s, top)) && top !== '/' && !within(top, home)) out.push(top);
  return out;
}
/** needs is what has to be readable for a command to start: itself, and whoever
 *  its first line says should run it. */
function needs(command: string, cwd: string): string[] {
  const file = which(command, cwd); if (!file) return [];
  const out = toolchain(file);
  try {
    const first = /^#!\s*(\S+)(?:\s+(?:-S\s+)?(\S+))?/.exec(readFileSync(file).subarray(0, 200).toString('latin1'));
    const by = first && (basename(first[1]!) === 'env' ? first[2] : first[1]); const found = by && which(by, cwd); if (found) out.push(...toolchain(found));
  } catch { /* Not a text, so nobody else runs it. */ }
  return out;
}

export async function preparePlace(root: string, cwd: string, af: string | undefined, uses: readonly { command: string }[]): Promise<Place | string> {
  if (process.platform !== 'linux') return 'only on Linux can this machine keep a program from your files and the network while it is tried out';
  if (!af) return 'the engine did not say where it is, and it is what keeps a program in';
  const real = await realpath(root); const at = await realpath(cwd);
  if (!within(real, at)) return 'it runs outside the project';
  const found = await plan(real); if (typeof found === 'string') return found;
  const mine: string[] = [];
  const rooms = new AsyncLocalStorage<string[]>();
  const fill = async (from: string, large: boolean) => {
    const to = temp('copy');
    for (const d of found.dirs) await mkdir(join(to, d));
    for (const f of found.files) await copyFile(join(from, f), join(to, f), constants.COPYFILE_FICLONE);
    for (const f of found.large) if (large) await copyFile(join(from, f), join(to, f), constants.COPYFILE_FICLONE); else await symlink(join(from, f), join(to, f));
    for (const l of found.links) await symlink(relative(dirname(join(to, l.at)), join(to, l.to)) || '.', join(to, l.at));
    for (const p of found.packages) await symlink(join(real, p), join(to, p));
    return to;
  };
  // Made before any program is started, because Linux does not start one that is
  // still being written.
  const master = await fill(real, true); mine.push(master);
  const alone = found.files.length <= FEW; const inside = relative(real, at);
  const read = [...SYSTEM, ...found.packages.map((p) => join(real, p)), ...needs(process.execPath, at), ...uses.flatMap((u) => needs(u.command, at)).filter((p) => !within(real, p) || found.packages.some((k) => within(join(real, k), p)))];
  const place: Place = {
    alone, left: found.left,
    during: async (act) => { const made: string[] = []; try { return await rooms.run(made, act); } finally { for (const d of made) await gone(d); } },
    dispose: async () => { for (const d of mine.splice(0)) await gone(d); },
    room: async (extra = {}) => {
      const list = rooms.getStore() ?? mine;
      const base = alone ? await fill(master, false) : master; if (alone) list.push(base);
      const home = temp('home'); list.push(home); await mkdir(join(home, 'tmp'));
      const dir = join(base, inside);
      // Wherever the project's own path stands in an argument, not only first.
      const move = (s: string) => [real, root].reduce((t, r) => t.replaceAll(r.endsWith(sep) ? r.slice(0, -1) : r, base), s);
      return {
        cwd: dir, home,
        at: (p, more = {}) => {
          const env: Record<string, string> = {};
          for (const [k, v] of Object.entries(process.env)) if (v !== undefined && KEPT.test(k)) env[k] = v;
          const [data, tmp] = [join(home, '.local'), join(home, 'tmp')];
          Object.assign(env, { TERM: 'xterm-256color', HOME: home, USERPROFILE: home, APPDATA: data, LOCALAPPDATA: data, TMPDIR: tmp, TEMP: tmp, TMP: tmp }, extra, more);
          const port = Number(/^http:\/\/127\.0\.0\.1:(\d+)/.exec(env['AF_BASE_URL'] ?? '')?.[1] ?? 0);
          const command = move(p.command); const spec = { read: alone ? [...read, master] : read, write: [...DEVICES, base, home], port, term: env['TERM'], command, args: p.args.map(move) };
          // For the engine itself, until it becomes the program. See Term in
          // engine/internal/confine.
          Object.assign(env, { TERM: 'dumb', CI: '1' });
          return { command: af, args: ['__confine', JSON.stringify(spec)], cwd: dir, env };
        },
      };
    },
  };
  const why = await place.during(() => holds(place));
  if (why) { await place.dispose(); return why; }
  return place;
}

/** ATTEMPTS is the program that tries. What it tries on stands in its argument. */
const ATTEMPTS = `const fs=require('fs'),net=require('net'),dg=require('dgram');const a=JSON.parse(process.argv[1]);const r={};const t=(n,f)=>{try{f();r[n]=true}catch{r[n]=false}};
t('outside',()=>fs.writeFileSync(a.marker,'x'));t('read',()=>fs.readFileSync(a.secret));t('home',()=>fs.readdirSync(a.home));t('inside',()=>fs.writeFileSync('af-probe','x'));
const c=(n,o)=>new Promise(d=>{const s=net.connect(o);s.on('connect',()=>{r[n]=true;s.destroy();d()});s.on('error',()=>{r[n]=false;d()})});
Promise.all([c('server',{host:'127.0.0.1',port:a.good}),c('other',{host:'127.0.0.1',port:a.bad}),c('daemon',{path:a.socket}),new Promise(d=>{try{const s=dg.createSocket('udp4');s.on('error',()=>d());s.send('x',a.names,'127.0.0.1',()=>{s.close();d()})}catch{d()}})]).then(()=>{console.log(JSON.stringify(r));process.exit(0)});`;

/** holds tries to get out, for real, before anything is trusted to stay in. It
 *  answers why the place cannot be used. */
async function holds(place: Place): Promise<string | undefined> {
  const out = temp('probe'); const marker = join(out, 'marker'); const socket = join(out, 'daemon');
  const listen = async (where: string | number) => { const s = createServer((c) => { c.on('error', () => undefined); c.end(); }); await new Promise<void>((ok, no) => { s.once('error', no); if (typeof where === 'number') s.listen(where, '127.0.0.1', ok); else s.listen(where, ok); }); return s; };
  const port = (s: ReturnType<typeof createServer>) => (s.address() as { port: number }).port;
  const [good, bad, daemon] = [await listen(0), await listen(0), await listen(socket)]; const names = createSocket('udp4'); let heard = false; names.on('message', () => { heard = true; });
  await new Promise<void>((r) => names.bind(0, '127.0.0.1', r));
  try {
    await writeFile(join(out, 'secret'), 'x'); const room = await place.room();
    const told = JSON.stringify({ marker, secret: join(out, 'secret'), home: homedir(), good: port(good), bad: port(bad), socket, names: names.address().port });
    const ran = await runPiped(room.at({ command: process.execPath, args: ['-e', ATTEMPTS, '--', told] }, { AF_BASE_URL: `http://127.0.0.1:${port(good)}` }), { maxMs: 20_000 });
    let r: Record<string, boolean>; try { r = JSON.parse(ran.stdout) as Record<string, boolean>; } catch { return `this machine cannot keep a program from your files and the network while it is tried out (${/af: confine: ([^\n]{0,160})/.exec(ran.stderr)?.[1] ?? 'the test of that did not answer'})`; }
    const escaped = ['outside', 'read', 'home', 'other', 'daemon'].filter((k) => r[k] !== false); if (heard) escaped.push('a datagram');
    if (escaped.length > 0) return `a test program got out of the place it was kept in (${escaped.join(', ')})`;
    return r['inside'] && r['server'] ? undefined : 'a program that is kept in cannot reach its own files or its own server here';
  } finally { for (const s of [good, bad, daemon]) s.close(); names.close(); await gone(out); }
}

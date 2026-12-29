// Trial only: runs the suite, and says every two minutes which processes still live.
import { spawn, spawnSync } from 'node:child_process';
import { mkdirSync, readdirSync, readFileSync } from 'node:fs';
const dir = process.env.ALIVE; mkdirSync(dir, { recursive: true });
const began = Date.now();
const look = () => {
  const p = spawnSync('powershell', ['-NoProfile', '-Command', "Get-CimInstance Win32_Process -Filter \"Name='node.exe' OR Name LIKE '%chrome%' OR Name LIKE '%headless%'\" | ForEach-Object { \"$($_.ProcessId)|$($_.ParentProcessId)|$($_.Name)|$($_.CreationDate.ToString('HH:mm:ss'))|$(if ($_.Name -eq 'node.exe' -or $_.CommandLine -notmatch '--type=') { $_.CommandLine })\" }"], { encoding: 'utf8', timeout: 60_000 });
  const at = Math.round((Date.now() - began) / 1000);
  for (const l of (p.stdout ?? '').split(/\r?\n/)) { const f = /test[\\/][\w]+\.test\.ts/g; const [pid, up, name, born, cmd = ''] = l.split('|'); if (!pid) continue; const files = cmd.match(f) ?? []; console.log(`ALIVE ${at}s ${name} ${pid} parent ${up} born ${born} ${files.length > 3 ? 'the runner' : files.join(' ')}`); }
  for (const f of readdirSync(dir)) console.log(`BEAT ${at}s ${readFileSync(`${dir}/${f}`, 'utf8').trim()}`);
};
const timer = setInterval(look, 120_000);
const child = spawn(process.execPath, ['scripts/part.mjs', ...process.argv.slice(2)], { stdio: 'inherit' }).on('exit', (c) => { clearInterval(timer); process.exitCode = c ?? 1; });
setTimeout(() => { console.log('HUNG: this is what still lives'); look(); spawnSync('taskkill', ['/pid', String(child.pid), '/T', '/F']); process.exit(99); }, Number(process.env.LIMIT_S) * 1000).unref();

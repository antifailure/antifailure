/**
 * Measures the schema changes in cases.mjs on real Postgres servers, and writes measured/<case>.json.
 *
 *   node www/answers/postgres/measure.mjs --versions 15,16,17,18,19 --rows 1000000,10000000 [--only a,b] [--disk]
 *
 * It needs Docker and node, nothing else. It starts one server at a time, named sa-measure, with 4 cores. The
 * database lives in memory (a tmpfs), so the numbers do not depend on what else uses the disk; --disk puts it on the
 * disk instead and records the result apart. Every run starts from a fresh copy of the same table.
 *
 * Each case runs once with nothing else going on, to read the locks, the rewrite and the size of the log. Then it runs
 * three more times while one session reads a row and another updates a row, over and over. The longest time that one
 * of those had to wait is what a page reports. A case that takes over a minute runs once instead of three times.
 */
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { cpus } from "node:os";
import { fileURLToPath } from "node:url";
import { CASES, SCHEMA } from "./cases.mjs";
import { Session, docker, quietly, sleep } from "./server.mjs";

const flag = (name, fallback) => {
  const at = process.argv.indexOf(`--${name}`);
  return at < 0 ? fallback : process.argv[at + 1];
};
const versions = flag("versions", "18").split(",").map(Number);
const sizes = flag("rows", "1000000").split(",").map(Number);
const only = flag("only", "")?.split(",").filter(Boolean);
const disk = process.argv.includes("--disk");
const machine = flag("machine", "a 4 core share of this machine");
const NAME = "sa-measure";
const open = (db, options) => new Session(NAME, db, options);
const OUT = fileURLToPath(new URL("./measured/", import.meta.url));
const unknown = only.filter((id) => !CASES[id]);
if (unknown.length) throw new Error(`no such case: ${unknown}`);
mkdirSync(OUT, { recursive: true });


/** Sends one statement after another until told to stop, and keeps the longest time one took. */
function probe(db, sql, rows) {
  const session = open(db);
  const state = { longest: 0, count: 0, errors: [] };
  let going = true;
  const loop = (async () => {
    await session.run("SELECT 1;");
    while (going) {
      const id = 1 + Math.floor(Math.random() * rows);
      const from = performance.now();
      const out = await session.run(sql(id));
      const took = performance.now() - from;
      if (state.on) { state.longest = Math.max(state.longest, took); state.count++; }
      if (/ERROR|ENDED/.test(out)) state.errors.push(out);
      await sleep(1);
    }
    await session.close();
  })();
  return { state, stop: () => { going = false; return loop; } };
}

const STRENGTH = ["AccessShareLock", "RowShareLock", "RowExclusiveLock", "ShareUpdateExclusiveLock", "ShareLock", "ShareRowExclusiveLock", "ExclusiveLock", "AccessExclusiveLock"];
const strongest = (rows, into = {}) => {
  for (const row of rows.split("\n").filter((line) => line.includes("|"))) {
    const [table, mode] = row.split("|");
    if (STRENGTH.indexOf(mode) > STRENGTH.indexOf(into[table] ?? "")) into[table] = mode;
  }
  return into;
};
const LOCKS = (pid) => `SELECT c.relname || '|' || l.mode FROM pg_locks l JOIN pg_class c ON c.oid = l.relation
  WHERE l.locktype = 'relation' AND l.granted AND l.pid = ${pid} AND c.relname IN ('orders', 'customers');`;
const FILES = "SELECT string_agg(relfilenode::text, ',' ORDER BY relname) FROM pg_class WHERE relname IN ('orders', 'customers') AND relkind = 'r';";
const outsideTransaction = (sql) => /CONCURRENTLY|COMMIT/.test(sql);

async function fresh(admin, setup) {
  await admin.run("DROP DATABASE IF EXISTS work WITH (FORCE);");
  const made = await admin.run("CREATE DATABASE work TEMPLATE base STRATEGY FILE_COPY;");
  if (/ERROR/.test(made)) throw new Error(made);
  if (setup) {
    const prepare = open("work");
    const out = await prepare.run(setup);
    if (/ERROR/.test(out)) throw new Error(`setup: ${out}`);
    await prepare.close();
  }
  await admin.run("CHECKPOINT;");
}

const milliseconds = (out) => [...out.matchAll(/^Time: ([\d.]+) ms/gm)].reduce((sum, match) => sum + Number(match[1]), 0);

/** Once, with nothing else going on: which locks, whether the table is written again, and how much log. */
async function inspect(admin, test) {
  await fresh(admin, test.setup);
  const main = open("work");
  const watch = open("work");
  const pid = (await main.run("SELECT pg_backend_pid();")).trim();
  const steps = [];
  for (const sql of test.steps) {
    const before = [await watch.run(FILES), await watch.run("SELECT pg_current_wal_insert_lsn();")];
    let locks = {};
    let out;
    if (outsideTransaction(sql)) {
      let running = true;
      const looking = (async () => { while (running) locks = strongest(await watch.run(LOCKS(pid)), locks); })();
      out = await main.run(sql);
      running = false;
      await looking;
    } else {
      out = await main.run(`BEGIN;\n${sql}`);
      locks = strongest(await main.run(LOCKS("pg_backend_pid()")));
      await main.run("COMMIT;");
    }
    if (/ERROR|ENDED/.test(out)) throw new Error(`${sql}\n${out}`);
    steps.push({
      locks,
      rewrites: (await watch.run(FILES)) !== before[0],
      logBytes: Number(await watch.run(`SELECT pg_wal_lsn_diff(pg_current_wal_insert_lsn(), '${before[1]}');`)),
    });
  }
  await Promise.all([main.close(), watch.close()]);
  return steps;
}

/** With one session reading and one writing: how long each step takes and how long the other two waited. */
async function timed(admin, test, rows) {
  await fresh(admin, test.setup);
  const main = open("work", "");
  await main.run("\\timing on");
  const reader = probe("work", (id) => `SELECT status, quantity FROM orders WHERE id = ${id};`, rows);
  const writer = probe("work", (id) => `UPDATE orders SET quantity = quantity + 1 WHERE id = ${id};`, rows);
  await sleep(300);
  const steps = [];
  for (const sql of test.steps) {
    for (const { state } of [reader, writer]) Object.assign(state, { on: true, longest: 0, count: 0 });
    const out = await main.run(sql);
    // A probe that waited is only counted when it comes back, so give it the moment to do so.
    await sleep(60);
    for (const { state } of [reader, writer]) state.on = false;
    if (/ERROR|ENDED/.test(out)) throw new Error(`${sql}\n${out}`);
    steps.push({ ms: milliseconds(out), readMs: reader.state.longest, writeMs: writer.state.longest, output: out });
  }
  await Promise.all([reader.stop(), writer.stop()]);
  const wrong = [...reader.state.errors, ...writer.state.errors];
  if (wrong.length) throw new Error(`the reader or the writer failed: ${wrong[0]}`);
  await main.close();
  return steps;
}

async function refused(admin, test) {
  await fresh(admin, test.setup);
  const main = open("work", "");
  const out = await main.run(test.steps.join("\n"));
  if (!/ERROR/.test(out)) throw new Error(`should have been refused: ${out}`);
  const after = test.after && (await main.run(test.after));
  const code = (await main.run("\\echo :LAST_ERROR_SQLSTATE")).trim();
  await main.close();
  return { output: out, ...(after ? { after } : {}), code };
}

const round = (value) => Math.round(value * 10) / 10;
const middle = (values) => [...values].sort((a, b) => a - b)[Math.floor(values.length / 2)];

function save(id, version, rows, result) {
  const file = `${OUT}${id}.json`;
  const old = existsSync(file) ? JSON.parse(readFileSync(file, "utf8")) : {};
  const test = CASES[id];
  const sql = [test.setup ?? "", ...test.steps];
  // A number that was measured with other SQL says nothing about this SQL.
  const runs = JSON.stringify(old.sql) === JSON.stringify(sql) ? old.runs : [];
  const key = (run) => run.version * 1e9 + run.rows + (run.disk ? 0.5 : 0);
  const next = { version, rows, ...(disk ? { disk: true } : {}), ...result };
  writeFileSync(file, `${JSON.stringify({ sql, runs: [...runs.filter((run) => key(run) !== key(next)), next].sort((a, b) => key(a) - key(b)) }, null, 1)}\n`);
}

for (const version of versions) {
  const image = `postgres:${version}`;
  const had = quietly(() => docker("image", "inspect", image)) !== undefined;
  for (const rows of sizes) {
    quietly(() => docker("rm", "-fv", NAME));
    docker("run", "-d", "--name", NAME, "--cpus", "4", "--memory", "30g", "--shm-size", "3g",
      ...(disk ? [] : ["--tmpfs", "/data:size=24g"]), "-e", "PGDATA=/data/pg", "-e", "POSTGRES_HOST_AUTH_METHOD=trust", image,
      "-c", "shared_buffers=2GB", "-c", "max_wal_size=8GB", "-c", "autovacuum=off", "-c", "max_connections=30", "-c", "lc_messages=en_US.utf8");
    try {
      for (let tries = 0; ; tries++) {
        if (quietly(() => docker("exec", NAME, "psql", "-h", "127.0.0.1", "-U", "postgres", "-c", "SELECT 1"))) break;
        if (tries > 60) throw new Error(docker("logs", NAME));
        await sleep(500);
      }
      const admin = open("postgres");
      const full = (await admin.run("SHOW server_version;")).split(" ")[0];
      await admin.run("CREATE DATABASE base;");
      const base = open("base");
      const made = await base.run(`${SCHEMA(rows)}\nVACUUM (FREEZE, ANALYZE);`);
      if (/ERROR/.test(made)) throw new Error(made);
      const tableBytes = Number(await base.run("SELECT pg_table_size('orders');"));
      await base.close();
      console.log(`Postgres ${full}, ${rows} rows, ${Math.round(tableBytes / 1e6)} MB`);
      for (const [id, test] of Object.entries(CASES)) {
        if ((only.length && !only.includes(id)) || (test.since ?? 0) > version) continue;
        const common = { full, measured: new Date().toISOString().slice(0, 10), machine };
        try {
          if (test.fails) {
            if (rows !== sizes[0]) continue;
            save(id, version, rows, { ...common, ...(await refused(admin, test)) });
            console.log(`  ${id}: refused, as it should be`);
            continue;
          }
          const seen = await inspect(admin, test);
          const runs = [];
          do runs.push(await timed(admin, test, rows));
          while (runs.length < 3 && runs[0].reduce((sum, step) => sum + step.ms, 0) < 60_000);
          const total = (run) => run.reduce((sum, step) => sum + step.ms, 0);
          const typical = runs.find((run) => total(run) === middle(runs.map(total)));
          const steps = seen.map((step, at) => ({
            ...step,
            ms: round(middle(runs.map((run) => run[at].ms))),
            readMs: round(middle(runs.map((run) => run[at].readMs))),
            writeMs: round(middle(runs.map((run) => run[at].writeMs))),
            output: typical[at].output,
          }));
          save(id, version, rows, { ...common, tableBytes, times: runs.length, steps });
          console.log(`  ${id}: ${steps.map((step) => `${step.ms} ms (read ${step.readMs}, write ${step.writeMs}${step.rewrites ? ", rewritten" : ""})`).join(" | ")}`);
        } catch (error) {
          console.error(`  ${id}: FAILED ${error.message}`);
          process.exitCode = 1;
        }
      }
      await admin.close();
    } finally {
      quietly(() => docker("rm", "-fv", NAME));
      if (!had) quietly(() => docker("rmi", image));
    }
  }
}
console.log(`done, ${cpus().length} cores in the machine`);

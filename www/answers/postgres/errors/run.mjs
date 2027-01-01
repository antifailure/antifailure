/**
 * Runs the SQL of every page in errors/pages on real servers and writes down what came out, in errors/seen.
 *
 *   node www/answers/postgres/errors/run.mjs [--versions 15,16,17,18,19] [--only slug,slug] [--again]
 *
 * It needs Docker and node. A page that ran already is skipped while its SQL is the same. All versions run at the same
 * time, each page in a database of its own. A page is refused when a block that should fail works, a block that
 * should work fails, or the message is not the one that the page is about.
 */
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { readErrors, runsOn, says } from "./parse.mjs";
import { Session, docker, quietly, sleep } from "../server.mjs";

const flag = (name, fallback) => {
  const at = process.argv.indexOf(`--${name}`);
  return at < 0 ? fallback : process.argv[at + 1];
};
const root = fileURLToPath(new URL("../", import.meta.url));
const versions = flag("versions", "15,16,17,18,19").split(",").map(Number);
const only = flag("only", "").split(",").filter(Boolean);
const label = flag("label", "sa-errors");
const unknown = only.filter((slug) => !existsSync(`${root}errors/pages/${slug}.md`));
if (unknown.length) { console.error(`no such page: ${unknown.join(", ")}`); process.exit(2); }
mkdirSync(`${root}errors/seen`, { recursive: true });
const seenFile = (slug) => `${root}errors/seen/${slug}.json`;
const known = (page) => (existsSync(seenFile(page.slug)) ? JSON.parse(readFileSync(seenFile(page.slug), "utf8")) : undefined);
const pages = readErrors(root).filter((page) => (only.length ? only.includes(page.slug) : true) && (process.argv.includes("--again") || known(page)?.hash !== page.hash));

/** Numbers that are different in every run would make every run look new. Two different ones stay different. */
function steady(text) {
  const seen = { process: [], transaction: [] };
  return text.replace(/\b(process|transaction|PID) (\d+)/gi, (whole, word, number) => {
    const kind = word.toLowerCase() === "transaction" ? "transaction" : "process";
    if (!seen[kind].includes(number)) seen[kind].push(number);
    return `${word} ${(kind === "process" ? 4710 : 810) + seen[kind].indexOf(number) + 1}`;
  });
}

const LIMIT = 20_000;
async function runPage(name, version, page) {
  const db = "work";
  const admin = new Session(name, "postgres");
  await admin.run(`DROP DATABASE IF EXISTS ${db} WITH (FORCE);`);
  const made = await admin.run(`CREATE DATABASE ${db};`);
  if (/ERROR/.test(made)) throw new Error(made);
  const sessions = {};
  const waiting = {};
  const session = async (key) => {
    if (!sessions[key]) {
      sessions[key] = new Session(name, db, "-P pager=off");
      await sessions[key].run("SET client_min_messages = notice;");
    }
    if (waiting[key]) await waiting[key];
    return sessions[key];
  };
  const results = page.blocks.map(() => null);
  const problems = [];
  const judge = async (at, out, psql) => {
    const block = page.blocks[at];
    const errors = [...out.matchAll(/^(?:psql:.*?: )?(ERROR|FATAL):  ([\s\S]*?)(?=\n(?:LINE \d|DETAIL|HINT|CONTEXT|QUERY|ERROR|FATAL|[A-Z]+( \d+)*$)|$(?![\s\S]))/gm)];
    const result = { out: steady(out) };
    if (block.kind === "fails") {
      if (!errors.length) problems.push(`block ${at + 1} should fail and gave: ${out}`);
      else if (!page.messages.some((message) => errors.some((error) => says(message, error[2])))) problems.push(`block ${at + 1} failed with another message: ${out}`);
      const more = await psql.run("\\errverbose");
      result.code = more.match(/(?:ERROR|FATAL):\s+([0-9A-Z]{5}):/)?.[1];
      result.from = more.match(/LOCATION:\s+(.*)/)?.[1].replace(/:\d+$/, "");
      if (!result.code) problems.push(`block ${at + 1} gave no SQLSTATE`);
    } else if (errors.length || /SESSION ENDED/.test(out)) problems.push(`block ${at + 1} should work and gave: ${out}`);
    results[at] = result;
  };
  // A statement that never ends, or a COPY that swallows what comes after it, would hold the run for ever.
  let stuck = false;
  const limited = async (at, psql, sql) => {
    const out = await Promise.race([psql.run(sql), sleep(LIMIT).then(() => undefined)]);
    if (out !== undefined) return judge(at, out, psql);
    stuck = true;
    problems.push(`block ${at + 1} took more than ${LIMIT / 1000} seconds`);
    psql.child.kill("SIGKILL");
  };
  for (const [at, block] of page.blocks.entries()) {
    if (stuck) break;
    if (!runsOn(block, version)) continue;
    const key = block.b ? "b" : "a";
    const psql = await session(key);
    if (stuck) break;
    const going = limited(at, psql, block.sql);
    if (block.later) { waiting[key] = going; await sleep(300); } else await going;
  }
  await Promise.all(Object.values(waiting));
  await Promise.all(Object.values(sessions).map((one) => Promise.race([one.close(), sleep(500)])));
  // What a page makes outside of its database would be there for the next page.
  await admin.run("SELECT pg_drop_replication_slot(slot_name) FROM pg_replication_slots WHERE NOT active;");
  await admin.run("SELECT format('ROLLBACK PREPARED %L', gid) FROM pg_prepared_xacts WHERE database = current_database() \\gexec");
  await admin.run(`SELECT format('DROP DATABASE %I WITH (FORCE)', datname) FROM pg_database WHERE oid >= 16384 \\gexec`);
  await admin.run("SELECT format('DROP OWNED BY %I', rolname) FROM pg_roles WHERE oid >= 16384 \\gexec");
  await admin.run("SELECT format('DROP ROLE %I', rolname) FROM pg_roles WHERE oid >= 16384 \\gexec");
  await admin.run("ALTER SYSTEM RESET ALL;"); await admin.run("SELECT pg_reload_conf();");
  const left = await admin.run("SELECT 'database ' || datname FROM pg_database WHERE oid >= 16384 UNION ALL SELECT 'role ' || rolname FROM pg_roles WHERE oid >= 16384 UNION ALL SELECT 'slot ' || slot_name FROM pg_replication_slots UNION ALL SELECT 'tablespace ' || spcname FROM pg_tablespace WHERE oid >= 16384;");
  if (left) problems.push(`left behind for the next page: ${left.replaceAll("\n", ", ")}`);
  await admin.close();
  return { results, problems };
}

if (!pages.length) { console.log("every page ran already with the SQL it has now"); process.exit(0); }
const found = new Map(pages.map((page) => [page.slug, { hash: page.hash, ran: new Date().toISOString().slice(0, 10), versions: {}, names: {}, problems: [] }]));
await Promise.all(versions.map(async (version) => {
  const name = `${label}-${version}`;
  quietly(() => docker("rm", "-fv", name));
  docker("run", "-d", "--name", name, "--cpus", flag("cpus", "0.5"), "--memory", "2g", "--shm-size", "256m", "--tmpfs", "/data:size=1500m", "-e", "PGDATA=/data/pg", "-e", "POSTGRES_HOST_AUTH_METHOD=trust",
    `postgres:${version}`, "-c", "fsync=off", "-c", "max_prepared_transactions=5", "-c", "wal_level=logical", "-c", "lc_messages=en_US.utf8");
  try {
    for (let tries = 0; !quietly(() => docker("exec", name, "psql", "-h", "127.0.0.1", "-U", "postgres", "-c", "SELECT 1")); tries++) {
      if (tries > 60) throw new Error(docker("logs", name));
      await sleep(500);
    }
    const admin = new Session(name, "postgres");
    const full = (await admin.run("SHOW server_version;")).split(" ")[0];
    await admin.close();
    const codes = docker("exec", name, "sh", "-c", "cat $(pg_config --sharedir)/errcodes.txt");
    for (const page of pages) {
      const { results, problems } = await runPage(name, version, page).catch((error) => ({ results: [], problems: [error.message] }));
      const record = found.get(page.slug);
      record.versions[version] = { full, results };
      for (const { code } of results.filter(Boolean)) if (code) record.names[code] = codes.match(new RegExp(`^${code}[ \\t]+\\S[ \\t]+\\S+[ \\t]+(\\S+)`, "m"))?.[1];
      record.problems.push(...problems.map((problem) => `Postgres ${version}, ${problem}`));
    }
  } finally { quietly(() => docker("rm", "-fv", name)); }
}));

let bad = 0;
for (const [slug, record] of found) {
  const { problems, ...rest } = record;
  if (problems.length) {
    bad++;
    console.error(`${slug}: REFUSED\n  ${problems.join("\n").replaceAll("\n", "\n  ")}`);
    continue;
  }
  // The same result on all versions is written once.
  const all = Object.values(rest.versions);
  const same = all.every((one) => JSON.stringify(one.results) === JSON.stringify(all[0].results));
  const slim = { hash: rest.hash, ran: rest.ran, names: rest.names, servers: Object.fromEntries(Object.entries(rest.versions).map(([version, one]) => [version, one.full])),
    results: same ? { all: all[0].results } : Object.fromEntries(Object.entries(rest.versions).map(([version, one]) => [version, one.results])) };
  if (versions.length === 5) writeFileSync(seenFile(slug), `${JSON.stringify(slim, null, 1)}\n`);
}
console.log(`${pages.length - bad} pages ran as they say, ${bad} refused`);
process.exitCode = bad ? 1 : 0;

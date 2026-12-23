/* Writes the safer version of one statement, where that is mechanical. It works on the visitor's own text and names.
   Two rules keep it honest: it returns null for anything it is not sure of, and every migration it writes is read by the
   same checker, so nothing is shown that the checker would complain about. */
import * as lint from "./sql-lint.js";

const TIMEOUT = "SET lock_timeout = '3s';\n";
const BATCH = "id BETWEEN :first AND :last";

const word = (t, i) => (t[i] && t[i].t === "w" ? t[i].u : "");
// A name as the visitor writes it, quoted or not, or null. Spaces and odd characters are left to the reader.
function name(t, i) {
  const parts = [];
  for (;;) {
    const k = t[i];
    if (!k || !/^[wq]$/.test(k.t)) return null;
    parts.push({ raw: k.t === "q" ? k.text : k.v.toLowerCase(), q: k.t === "q" });
    i++;
    if (t[i] && t[i].v === ".") i++;
    else break;
  }
  if (!parts.every((p) => /^[A-Za-z_][A-Za-z0-9_]*$/.test(p.raw))) return null;
  const { raw, q } = parts[parts.length - 1];
  return { text: parts.map((p) => (p.q ? `"${p.raw}"` : p.raw)).join("."), raw, q, dotted: parts.length > 1, next: i };
}
// A new name made from theirs, in their quoting, or null where Postgres would cut it short.
const make = (raw, ...from) => (raw.length > 63 ? null : from.some((n) => n.q) ? `"${raw}"` : raw);
// The top level of a list of tokens, cut at commas.
function commas(t) {
  const out = [[]];
  let d = 0;
  for (const k of t) {
    if (k.v === "(" || k.v === "[") d++;
    if (k.v === ")" || k.v === "]") d--;
    if (k.v === "," && !d) out.push([]);
    else out[out.length - 1].push(k);
  }
  return out;
}
const find = (t, words) => {
  let d = 0;
  for (let i = 0; i < t.length; i++) {
    if (t[i].v === "(") d++;
    else if (t[i].v === ")") d--;
    if (!d && words.every((w, k) => word(t, i + k) === w)) return i;
  }
  return -1;
};
// "( a, b )" as plain column names. Expressions, sort orders and operator classes are not plain.
function columns(t, i) {
  if (!t[i] || t[i].v !== "(") return null;
  const out = [];
  let k = i + 1;
  for (;;) {
    const c = name(t, k);
    if (!c || c.dotted) return null;
    out.push(c);
    k = c.next;
    if (t[k] && t[k].v === ",") {
      k++;
      continue;
    }
    if (t[k] && t[k].v === ")") return { list: out, next: k + 1 };
    return null;
  }
}

const step = (say, sql, more) => Object.assign({ say, sql }, more);
const alone = { alone: true }; // has to run outside a transaction
// Adds CONCURRENTLY after a word, in the case the visitor writes in.
const insert = (sql, at) =>
  sql.slice(0, at.e) + (at.v === at.v.toLowerCase() ? " concurrently" : " CONCURRENTLY") + sql.slice(at.e) + ";";

// The three statements that turn "every row must have a value" into a check that reads and writes pass through.
const ORDER = ["First", "Second", "Third", "Fourth"].map((w) => w + " migration");
const notNull = (table, col, from = 0) => {
  const c = make(`${table.raw}_${col.raw}_is_set`, table, col);
  if (!c) return null;
  return [
    step(
      ORDER[from],
      `${TIMEOUT}ALTER TABLE ${table.text}\n  ADD CONSTRAINT ${c} CHECK (${col.text} IS NOT NULL) NOT VALID;`,
    ),
    step(ORDER[from + 1], `ALTER TABLE ${table.text} VALIDATE CONSTRAINT ${c};`),
    step(
      ORDER[from + 2],
      `${TIMEOUT}ALTER TABLE ${table.text} ALTER COLUMN ${col.text} SET NOT NULL;\nALTER TABLE ${table.text} DROP CONSTRAINT ${c};`,
    ),
  ];
};

function build(sql, toks) {
  const t = toks,
    a = word(t, 0);

  if (a === "CREATE") {
    let i = 1;
    if (word(t, i) === "UNIQUE") i++;
    if (word(t, i) !== "INDEX" || word(t, i + 1) === "CONCURRENTLY") return null;
    const on = find(t, ["ON"]);
    if (on < 0 || word(t, on + 1) === "ONLY") return null;
    return [
      step("Instead, on its own", insert(sql, t[i]), {
        ...alone,
        but: " Postgres refuses it on a partitioned table. There, build the index on each partition first.",
      }),
    ];
  }
  if (a === "DROP") {
    if (word(t, 1) !== "INDEX" || word(t, 2) === "CONCURRENTLY" || t.some((k) => k.v === "," || k.u === "CASCADE"))
      return null;
    return [
      step("Instead, on its own", insert(sql, t[1]), {
        ...alone,
        but: " Postgres refuses it for the index of a partitioned table.",
      }),
    ];
  }
  if (a === "REINDEX") {
    if (!/^(INDEX|TABLE)$/.test(word(t, 1)) || word(t, 2) === "CONCURRENTLY") return null;
    return [step("Instead, on its own", insert(sql, t[1]), alone)];
  }
  if (a !== "ALTER" || word(t, 1) !== "TABLE") return null;

  // One change to one table. IF EXISTS and ONLY change what the later statements would mean, so they are left alone.
  const table = name(t, 2);
  if (!table) return null;
  const act = t.slice(table.next);
  if (!act.length || commas(act).length > 1) return null;
  const verb = word(act, 0),
    raw = (i, j) => sql.slice(act[i].s, act[(j === undefined ? act.length : j) - 1].e);

  if (verb === "ADD" && /^(CONSTRAINT|FOREIGN|CHECK|UNIQUE)$/.test(word(act, 1))) {
    let i = 1,
      given = null;
    if (word(act, 1) === "CONSTRAINT") {
      given = name(act, 2);
      if (!given || given.dotted) return null;
      i = given.next;
    }
    const kind = word(act, i);
    if (find(act, ["NOT", "VALID"]) >= 0) return null;
    if (kind === "FOREIGN" || kind === "CHECK") {
      let nm = given && given.text;
      if (!nm) {
        if (kind === "CHECK") return null;
        const c = columns(act, i + 2);
        if (!c || c.list.length > 1) return null;
        nm = make(`${table.raw}_${c.list[0].raw}_fkey`, table, c.list[0]);
      }
      if (!nm) return null;
      return [
        step("First migration", `${TIMEOUT}ALTER TABLE ${table.text}\n  ADD CONSTRAINT ${nm}\n  ${raw(i)} NOT VALID;`),
        step("Second migration", `ALTER TABLE ${table.text} VALIDATE CONSTRAINT ${nm};`),
      ];
    }
    if (kind === "UNIQUE") {
      const c = columns(act, i + 1);
      if (!c || c.next !== act.length) return null;
      const nm = given ? given.text : make(`${table.raw}_${c.list.map((x) => x.raw).join("_")}_key`, table, ...c.list);
      if (!nm) return null;
      return [
        step(
          "First, on its own",
          `CREATE UNIQUE INDEX CONCURRENTLY ${nm}\n  ON ${table.text} (${c.list.map((x) => x.text).join(", ")});`,
          alone,
        ),
        step(
          "Then a migration",
          `${TIMEOUT}ALTER TABLE ${table.text}\n  ADD CONSTRAINT ${nm} UNIQUE USING INDEX ${nm};`,
        ),
      ];
    }
    return null;
  }

  if (verb === "ADD") {
    let i = word(act, 1) === "COLUMN" ? 2 : 1;
    const given = word(act, i) === "IF";
    if (given) i += 3;
    const col = name(act, i);
    if (!col || col.dotted) return null;
    // Only "name type NOT NULL", with or without a table it points at, and nothing else said about the column.
    const nn = find(act, ["NOT", "NULL"]),
      fk = find(act, ["REFERENCES"]);
    if (nn <= col.next) return null;
    if (
      ["GENERATED", "DEFAULT", "CONSTRAINT", "COLLATE", "UNIQUE", "PRIMARY", "CHECK"].some(
        (w) => find(act, [w]) >= 0,
      ) ||
      /SERIAL/.test(word(act, col.next))
    )
      return null;
    const add = `${TIMEOUT}ALTER TABLE ${table.text}\n  ADD COLUMN ${given ? "IF NOT EXISTS " : ""}${col.text} ${raw(col.next, nn)}`;
    // One line instead of the five it takes to fill the rows by hand: Postgres stores a constant default once, without a rewrite.
    if (fk < 0)
      return nn + 2 === act.length
        ? [step("Give the old rows a value as the column arrives", `${add} NOT NULL DEFAULT :value;`, { value: true })]
        : null;
    // A default would make Postgres check every row against the other table. An empty column has nothing to check.
    const must = notNull(table, col, 1);
    if (!must) return null;
    return [
      step(ORDER[0], `${add}${nn + 2 < act.length ? " " + raw(nn + 2) : ""};`),
      step(
        "Write it from your app, then fill the old rows in batches",
        `UPDATE ${table.text} SET ${col.text} = :value\nWHERE ${BATCH};`,
        { batch: true, points: true },
      ),
      ...must,
    ];
  }

  if (verb === "ALTER") {
    const col = name(act, word(act, 1) === "COLUMN" ? 2 : 1);
    if (!col || col.dotted) return null;
    let r = col.next;
    if (word(act, r) === "SET" && word(act, r + 1) === "NOT" && word(act, r + 2) === "NULL" && r + 3 === act.length)
      return notNull(table, col);
    if (word(act, r) === "SET" && word(act, r + 1) === "DATA") r += 2;
    if (word(act, r) !== "TYPE" || !act[r + 1]) return null;
    const using = find(act, ["USING"]),
      end = using < 0 ? act.length : using;
    if (find(act, ["COLLATE"]) >= 0 || end <= r + 1) return null;
    const v = /^(.*(?:_v|[a-z0-9]V))(\d+)$/.exec(col.raw),
      camel = /[a-z][A-Z]/.test(col.raw) && !col.raw.includes("_"),
      next = make(v ? v[1] + (+v[2] + 1) : col.raw + (camel ? "V2" : "_v2"), col);
    if (!next) return null;
    const type = raw(r + 1, end),
      value = using < 0 ? col.text : raw(using + 1);
    return [
      step("Add a new column", `${TIMEOUT}ALTER TABLE ${table.text} ADD COLUMN ${next} ${type};`),
      step(
        "Write to both from your app, then fill the old rows in batches",
        `UPDATE ${table.text} SET ${next} = ${value}\nWHERE ${BATCH};`,
        { batch: true },
      ),
      step(
        "Read from the new one, then drop the old one",
        `${TIMEOUT}ALTER TABLE ${table.text} DROP COLUMN ${col.text};`,
      ),
    ];
  }
  return null;
}

// The findings a rewrite can answer. Anything else on the statement means the advice in words is the better answer.
const ANSWERS = new Set([
  "LINT-001",
  "LINT-002",
  "LINT-003",
  "LINT-004",
  "LINT-005",
  "LINT-006",
  "LINT-007",
  "LINT-008",
  "LINT-009",
  "LINT-010",
]);
// Held for a moment and nothing else wrong: the same line, with a limit on how long it may stand in the queue for its lock.
function limited(st) {
  if (!st || st.unread || !st.quick || st.until || st.findings.length !== 1 || st.findings[0].id !== "LINT-001")
    return null;
  const parts = lint.split(st.sql);
  if (parts.length !== 1 || parts[0].broken) return null;
  const t = parts[0].toks,
    sql = `${TIMEOUT}${st.sql.slice(0, t[t.length - 1].e)};`,
    back = lint.read(sql);
  return back.unread || back.findings || back.warnings
    ? null
    : [step("Give up after three seconds instead of making everyone queue", sql, { timeout: true })];
}
function rewrite(st) {
  const short = limited(st);
  if (short) return short;
  if (
    !st ||
    st.unread ||
    !st.findings.some((f) => f.id !== "LINT-001") ||
    st.findings.some((f) => !ANSWERS.has(f.id)) ||
    st.notes.some((n) => n.level === "red")
  )
    return null;
  const parts = lint.split(st.sql);
  if (parts.length !== 1 || parts[0].broken) return null;
  let steps;
  try {
    steps = build(parts[0].sql, lint.split(parts[0].sql)[0].toks);
  } catch {
    return null;
  }
  if (!steps) return null;
  // Read as they would run: one transaction each, in this order, so a later step can rely on what an earlier one proved.
  const all = lint.read(steps.map((s) => (s.alone ? s.sql : `BEGIN;\n${s.sql}\nCOMMIT;`)).join("\n"));
  return all.unread || all.findings || all.warnings ? null : steps;
}
export { rewrite };

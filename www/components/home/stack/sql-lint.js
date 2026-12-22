/* Reads a Postgres migration in the browser. No network, no database.
   It splits the text into statements, names the lock each one takes, and applies the migration rules
   from Antifailure's own list. When it is unsure it says so: a statement it cannot read is reported as unread. */

// Lock modes in Postgres order. Weight 5 and up makes writes wait, 8 makes reads wait too.
const MODES = [
  "none",
  "ACCESS SHARE",
  "ROW SHARE",
  "ROW EXCLUSIVE",
  "SHARE UPDATE EXCLUSIVE",
  "SHARE",
  "SHARE ROW EXCLUSIVE",
  "EXCLUSIVE",
  "ACCESS EXCLUSIVE",
];
const PG_LOCKS = [
  "",
  "AccessShareLock",
  "RowShareLock",
  "RowExclusiveLock",
  "ShareUpdateExclusiveLock",
  "ShareLock",
  "ShareRowExclusiveLock",
  "ExclusiveLock",
  "AccessExclusiveLock",
];
const NONE = 0,
  READ = 1,
  ROWSHARE = 2,
  WRITE = 3,
  SUE = 4,
  SHARE = 5,
  SRE = 6,
  EXCL = 7,
  AE = 8;

const RULES = {
  "LINT-001": {
    level: "amber",
    title: "No lock_timeout, so a lock wait becomes an outage",
    why: "A lock request that is not granted immediately queues, and every query arriving after it queues behind the request rather than behind the table. A four millisecond `ALTER TABLE` blocked behind one long transaction stops all traffic on that table for as long as that transaction runs.",
    fix: "`SET lock_timeout = '3s'` before the first statement, and have the deploy retry. The statement gives up instead of queueing, which turns a stalled table into a failed migration somebody runs again.",
  },
  "LINT-002": {
    level: "red",
    title: "NOT NULL column added with no default",
    why: "Refused outright on a table with any rows, because every existing row would violate it.",
    fix: "Add it nullable, backfill in batches, then add the constraint `NOT VALID` and validate separately. A constant `DEFAULT` also works from Postgres 11 and does not rewrite.",
  },
  "LINT-003": {
    level: "red",
    title: "NOT NULL set on a column that already exists",
    why: "`SET NOT NULL` reads every row to prove none is null, under an `ACCESS EXCLUSIVE` lock held for the whole scan.",
    fix: "Add `CHECK (col IS NOT NULL) NOT VALID`, `VALIDATE CONSTRAINT` it separately, then `SET NOT NULL`. From Postgres 12 the validated `CHECK` is proof enough and the scan is skipped.",
  },
  "LINT-004": {
    level: "red",
    title: "Column type change that rewrites the table",
    why: "Copies every row under an `ACCESS EXCLUSIVE` lock, so nothing can read it either.",
    fix: "Add a new column, backfill, switch reads and writes over, drop the old one.",
  },
  "LINT-005": {
    level: "red",
    title: "Index built without CONCURRENTLY",
    why: "Takes a `SHARE` lock, blocking every insert, update and delete until the index is built.",
    fix: "`CREATE INDEX CONCURRENTLY`. It cannot run inside a transaction, and a failed build leaves an invalid index to drop and retry.",
  },
  "LINT-006": {
    level: "amber",
    title: "Index dropped without CONCURRENTLY",
    why: "`DROP INDEX` takes an `ACCESS EXCLUSIVE` lock on the table, not on the index alone. The drop itself is instant; the wait for the lock is the whole cost.",
    fix: "`DROP INDEX CONCURRENTLY`, which takes a `SHARE UPDATE EXCLUSIVE` lock. Like the concurrent build it cannot run inside a transaction.",
  },
  "LINT-007": {
    level: "red",
    title: "Index rebuilt without CONCURRENTLY",
    why: "`REINDEX` takes an `ACCESS EXCLUSIVE` lock on the index and a `SHARE` lock on the table, so writes wait for the whole rebuild. Postgres opens every index of a table to plan a query, so most reads of the table wait too.",
    fix: "`REINDEX CONCURRENTLY`, from Postgres 12. A failed run leaves an invalid index with a `_ccnew` suffix to drop before retrying.",
  },
  "LINT-008": {
    level: "red",
    title: "Foreign key added without NOT VALID",
    why: "Scans every existing row to validate, holding a `SHARE ROW EXCLUSIVE` lock on both tables, so writes to the referenced table block too.",
    fix: "`ADD CONSTRAINT ... NOT VALID`, then `VALIDATE CONSTRAINT` separately. New rows are checked from the moment the constraint exists either way.",
  },
  "LINT-009": {
    level: "red",
    title: "CHECK constraint added without NOT VALID",
    why: "Reads every existing row to validate it, under an `ACCESS EXCLUSIVE` lock held for the whole scan.",
    fix: "`ADD CONSTRAINT ... CHECK (...) NOT VALID`, then `VALIDATE CONSTRAINT` in a second migration under a lock reads and writes pass through.",
  },
  "LINT-010": {
    level: "red",
    title: "Unique constraint that builds its index in place",
    why: "A unique constraint is an index with a catalogue entry, and `ADD CONSTRAINT` builds that index without `CONCURRENTLY`, under `ACCESS EXCLUSIVE` for the whole build.",
    fix: "`CREATE UNIQUE INDEX CONCURRENTLY`, then `ADD CONSTRAINT ... UNIQUE USING INDEX`. Name the index what the constraint should be called: `USING INDEX` renames it.",
  },
  "LINT-011": {
    level: "red",
    title: "Rows changed in the same transaction as the schema",
    why: "Most migration tools run one file in one transaction, so the lock the schema change took is held until the file commits: for the length of the backfill, not the length of the schema change.",
    fix: "Put the row change in its own migration after the schema one, and run it in batches with a commit between them.",
  },
  "LINT-012": {
    level: "amber",
    title: "Column renamed while something still reads it",
    why: "Not backward compatible. Between the migration and the last old instance shutting down, the running application asks for a column that no longer exists, and a rolling deploy guarantees that window. Reports and pipelines that read the old name break too.",
    fix: "Add the new column, write to both, migrate readers, drop the old one.",
  },
  "LINT-013": {
    level: "amber",
    title: "Column dropped while a view still selects it",
    why: "",
    fix: "Change or drop the view first, in its own migration.",
  },
  "LINT-014": {
    level: "red",
    title: "VACUUM FULL, which rewrites the table offline",
    why: "Copies the table into a new file and rebuilds every index, under `ACCESS EXCLUSIVE` for the whole copy. It also needs as much free disk as the table and its indexes already occupy.",
    fix: "Plain `VACUUM` makes the dead space reusable without a rewrite and without blocking anything. Where the file itself has to shrink, `pg_repack` holds the strong lock only at the start and the end.",
  },
  "LINT-015": {
    level: "red",
    title: "CLUSTER, which rewrites the table offline",
    why: "Rewrites the table in index order under `ACCESS EXCLUSIVE`, and the ordering is not maintained afterwards, so the benefit decays and somebody schedules the outage again.",
    fix: "`pg_repack --order-by`, or an index that covers the query, which is usually cheaper than an ordering that has to be re-established.",
  },
  "LINT-016": {
    level: "red",
    title: "Table dropped",
    why: "The rows are gone at commit, and a rolling deploy means old instances are still reading the table until the last one stops.",
    fix: "Stop the application reading it and deploy that first. Rename the table out of the way next, so a rollback is a rename back, and drop it a release later.",
  },
  "LINT-017": {
    level: "red",
    title: "Table truncated",
    why: "`ACCESS EXCLUSIVE`, every row at once, and unlike `DELETE` there is nothing to recover from except rolling back the transaction.",
    fix: "Decide whether the rows are meant to be gone in production, because a migration reaches production too. Where the table is being reloaded, truncate and reload in one transaction.",
  },
};

/* ---------- tokens ---------- */

const isStart = (c) => /[A-Za-z_\u0080-\uffff]/.test(c),
  isPart = (c) => /[A-Za-z0-9_$\u0080-\uffff]/.test(c);

// Returns statements as token lists. Comments vanish. Quotes, dollar quotes and nested comments are one token.
function split(src) {
  const out = [];
  let toks = [],
    i = 0,
    depth = 0,
    broken = null,
    atomic = 0,
    seen = 0, // statements come in order, so each line is counted once
    lines = 1;
  const n = src.length,
    lineOf = (p) => {
      for (; seen < p; seen++) if (src[seen] === "\n") lines++;
      return lines;
    };
  const push = (t, s, e, extra) =>
    toks.push(Object.assign({ t, s, e, v: src.slice(s, e), u: t === "w" ? src.slice(s, e).toUpperCase() : "" }, extra));
  const close = (end) => {
    if (toks.length)
      out.push({
        toks,
        sql: src.slice(toks[0].s, end).trim(),
        line: lineOf(toks[0].s),
        broken: broken || (depth > 0 ? "A parenthesis in it is never closed" : null),
      });
    toks = [];
    depth = 0;
    broken = null;
    atomic = 0;
  };
  while (i < n) {
    const c = src[i],
      d = src[i + 1];
    if (/\s/.test(c)) {
      i++;
      continue;
    }
    if (c === "-" && d === "-") {
      const e = src.indexOf("\n", i);
      i = e < 0 ? n : e;
      continue;
    }
    if (c === "/" && d === "*") {
      const s = i;
      let lvl = 1;
      i += 2;
      while (i < n && lvl) {
        if (src[i] === "/" && src[i + 1] === "*") {
          lvl++;
          i += 2;
        } else if (src[i] === "*" && src[i + 1] === "/") {
          lvl--;
          i += 2;
        } else i++;
      }
      if (lvl) {
        if (!toks.length) push("p", s, n);
        broken = "A comment opened with /* is never closed";
      }
      continue;
    }
    if (c === "\\" && !toks.length) {
      const e = src.indexOf("\n", i),
        end = e < 0 ? n : e;
      push("m", i, end);
      close(end);
      i = end;
      continue;
    }
    if (c === "'") {
      const s = i,
        prev = toks[toks.length - 1],
        esc = prev && prev.e === i && prev.u === "E";
      i++;
      let ok = false;
      while (i < n) {
        if (esc && src[i] === "\\") {
          i += 2;
          continue;
        }
        if (src[i] === "'") {
          if (src[i + 1] === "'") {
            i += 2;
            continue;
          }
          i++;
          ok = true;
          break;
        }
        i++;
      }
      if (!ok) {
        i = n;
        broken = "A quote opened in it is never closed, so everything after it reads as one string";
      }
      if (prev && prev.e === s && /^(E|B|X|N)$/.test(prev.u)) toks.pop();
      push("s", s, i, { text: src.slice(s + 1, ok ? i - 1 : i).replace(/''/g, "'") });
      continue;
    }
    if (c === '"') {
      const s = i;
      i++;
      let ok = false;
      while (i < n) {
        if (src[i] === '"') {
          if (src[i + 1] === '"') {
            i += 2;
            continue;
          }
          i++;
          ok = true;
          break;
        }
        i++;
      }
      if (!ok) {
        i = n;
        broken = "A double quote opened in it is never closed";
      }
      push("q", s, i, { text: src.slice(s + 1, ok ? i - 1 : i).replace(/""/g, '"') });
      continue;
    }
    if (c === "$") {
      const m = /^\$([A-Za-z_\u0080-\uffff][A-Za-z0-9_\u0080-\uffff]*)?\$/.exec(src.slice(i, i + 80));
      if (m) {
        const e = src.indexOf(m[0], i + m[0].length);
        if (e < 0) {
          broken = "The " + m[0] + " quote opened in it is never closed";
          push("s", i, n, { text: "" });
          i = n;
        } else {
          push("s", i, e + m[0].length, { text: src.slice(i + m[0].length, e) });
          i = e + m[0].length;
        }
        continue;
      }
      const p = /^\$\d+/.exec(src.slice(i, i + 12));
      if (p) {
        push("v", i, i + p[0].length);
        i += p[0].length;
        continue;
      }
    }
    if (c === "`") {
      push("b", i, i + 1);
      i++;
      continue;
    }
    if (isStart(c)) {
      const s = i;
      while (i < n && isPart(src[i])) i++;
      push("w", s, i);
      const u = toks[toks.length - 1].u;
      if (u === "ATOMIC" && toks.length > 1 && toks[toks.length - 2].u === "BEGIN") atomic = 1;
      else if (atomic && u === "CASE") atomic++;
      else if (atomic && u === "END") atomic--;
      continue;
    }
    if (/[0-9]/.test(c) || (c === "." && /[0-9]/.test(d || ""))) {
      const s = i;
      while (i < n && /[0-9A-Za-z_.]/.test(src[i])) i++;
      push("n", s, i);
      continue;
    }
    if (c === ":" && d === ":") {
      push("p", i, i + 2);
      i += 2;
      continue;
    }
    if (c === ":" && d && /[A-Za-z_'"]/.test(d)) {
      const m = /^:(['"]?)[A-Za-z_]\w*\1/.exec(src.slice(i, i + 80));
      if (m) {
        push("v", i, i + m[0].length);
        i += m[0].length;
        continue;
      }
    }
    if (c === ";" && depth <= 0 && !atomic) {
      const copy =
        toks.length &&
        toks[0].u === "COPY" &&
        toks.some((t, k) => t.u === "FROM" && toks[k + 1] && toks[k + 1].u === "STDIN");
      close(i);
      i++;
      if (copy) {
        const m = /^\\\.[ \t]*$/m.exec(src.slice(i));
        if (m) i += m.index + m[0].length;
      }
      continue;
    }
    if (c === "(" || c === "[") depth++;
    if (c === ")" || c === "]") depth--;
    push("p", i, i + 1);
    i++;
  }
  close(n);
  return out;
}

/* ---------- small readers over a token list ---------- */

const has = (t, ...w) => findSeq(t, w) >= 0;
// Finds words in a row outside parentheses.
function findSeq(t, words, from) {
  let d = 0;
  for (let i = 0; i < t.length; i++) {
    if (t[i].v === "(") d++;
    else if (t[i].v === ")") d--;
    if (d || i < (from || 0)) continue;
    if (words.every((w, k) => t[i + k] && t[i + k].u === w)) return i;
  }
  return -1;
}
const word = (t, i) => (t[i] ? t[i].u : "");
function skip(t, i, ...seqs) {
  for (let again = true; again;) {
    again = false;
    for (const s of seqs)
      if (s.every((w, k) => word(t, i + k) === w)) {
        i += s.length;
        again = true;
      }
  }
  return i;
}
const IFX = ["IF", "EXISTS"],
  IFNX = ["IF", "NOT", "EXISTS"];
function name(t, i) {
  const parts = [];
  while (t[i] && (t[i].t === "w" || t[i].t === "q")) {
    parts.push(t[i].t === "q" ? t[i].text : t[i].v.toLowerCase());
    i++;
    if (t[i] && t[i].v === ".") i++;
    else break;
  }
  if (t[i] && t[i].v === "*") i++;
  if (!parts.length) return null;
  const key = (parts.length > 1 && parts[0] === "public" ? parts.slice(1) : parts).join(".");
  return { text: key, key, next: i };
}
function names(t, i) {
  const out = [];
  for (;;) {
    i = skip(t, i, ["ONLY"]);
    const a = name(t, i);
    if (!a) break;
    out.push(a);
    i = a.next;
    if (t[i] && t[i].v === ",") i++;
    else break;
  }
  return out;
}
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
const show = (t, max) => {
  let s = "",
    e = null;
  for (const k of t) {
    s += (e !== null && k.s > e ? " " : "") + k.v;
    e = k.e;
  }
  return s.length > (max || 48) ? s.slice(0, (max || 48) - 3).trimEnd() + "..." : s;
};

/* ---------- what each statement does ---------- */

const FROM_TYPE_MATTERS = new Set(
  "TEXT VARCHAR CHARACTER NUMERIC DECIMAL TIMESTAMP TIMESTAMPTZ TIME TIMETZ INTERVAL INET BIT VARBIT CITEXT OID REGCLASS".split(
    " ",
  ),
);
const KNOWN_TYPES = new Set(
  "SMALLINT INT2 INT INTEGER INT4 BIGINT INT8 REAL FLOAT FLOAT4 FLOAT8 DOUBLE BOOLEAN BOOL UUID JSON JSONB BYTEA DATE CHAR BPCHAR XML MONEY CIDR MACADDR POINT TSVECTOR HSTORE".split(
    " ",
  ),
);
const VOLATILE = new Set(
  "random random_normal gen_random_uuid uuid_generate_v1 uuid_generate_v1mc uuid_generate_v4 uuidv4 uuidv7 clock_timestamp timeofday nextval setval gen_salt gen_random_bytes".split(
    " ",
  ),
);
const STEADY = new Set(
  "now statement_timestamp transaction_timestamp current_setting to_char to_timestamp to_date date_trunc date_part lower upper trim btrim md5 sha256 encode decode length abs round floor ceil jsonb_build_object jsonb_build_array json_build_object json_build_array to_jsonb to_json make_interval make_date timezone concat replace left right coalesce nullif greatest least cast array row extract numeric decimal varchar char character bit varbit timestamp timestamptz time interval in and or not any all current_timestamp current_time localtimestamp".split(
    " ",
  ),
);
// Rules about work that takes as long as the table is big. A lock taken for anything else is let go as soon as it is granted.
const SLOW = /^LINT-0(03|04|05|07|08|09|10|14|15)$/;
const SAFE_STORAGE =
  /^(autovacuum_\w+|toast|fillfactor|toast_tuple_target|parallel_workers|vacuum_\w+|log_autovacuum_min_duration)$/;

function addColumn(t, ctx, out) {
  let i = skip(t, 0, ["COLUMN"], IFNX);
  const col = name(t, i);
  if (!col) return false;
  const r = t.slice(col.next);
  if (!r.length) return false;
  const type = word(r, 0),
    serial = /^(BIG|SMALL)?SERIAL\d?$/.test(type),
    gen = findSeq(r, ["GENERATED"]);
  const identity = gen >= 0 && has(r, "AS", "IDENTITY"),
    stored = gen >= 0 && has(r, "STORED"),
    virtual = gen >= 0 && !identity && !stored;
  let expr = null;
  const d = findSeq(r, ["DEFAULT"]);
  if (d >= 0) {
    expr = [];
    let depth = 0;
    for (let k = d + 1; k < r.length; k++) {
      const x = r[k];
      if (
        !depth &&
        expr.length &&
        /^(NOT|NULL|CONSTRAINT|CHECK|UNIQUE|PRIMARY|REFERENCES|GENERATED|COLLATE|DEFERRABLE)$/.test(x.u)
      )
        break;
      if (x.v === "(") depth++;
      if (x.v === ")") depth--;
      expr.push(x);
    }
  }
  const nullDefault = expr && word(expr, 0) === "NULL" && (expr.length === 1 || expr[1].v === "::"),
    filled = (expr && !nullDefault) || serial || gen >= 0;
  const primary = has(r, "PRIMARY", "KEY"),
    refused = (has(r, "NOT", "NULL") || primary) && !filled;
  if (refused) out.find("LINT-002");
  else if (serial || identity) out.note(`Numbering the existing rows rewrites the table, under this lock.`, "red");
  else if (stored)
    out.note(
      "A stored generated column has to be computed for every existing row, so Postgres rewrites the table under this lock.",
      "red",
    );
  else if (expr && !nullDefault) {
    const calls = expr
      .filter(
        (x, k) =>
          x.t === "w" &&
          expr[k + 1] &&
          expr[k + 1].v === "(" &&
          !(expr[k - 1] && expr[k - 1].v === "::") &&
          word(expr, k - 1) !== "AS",
      )
      .map((x) => x.v.toLowerCase());
    const vol = calls.find((f) => VOLATILE.has(f)),
      odd = calls.find((f) => !VOLATILE.has(f) && !STEADY.has(f));
    if (vol)
      out.note(
        `\`${vol}()\` gives each row its own value, so Postgres rewrites the whole table under this lock. Add the column without the default, set the default separately, then backfill in batches.`,
        "red",
      );
    else if (odd) {
      out.long();
      out.note(
        `This box cannot tell whether \`${odd}()\` is volatile. If it is, Postgres rewrites the whole table under this lock.`,
        "unsure",
      );
    } else if (!KNOWN_TYPES.has(type) && !FROM_TYPE_MATTERS.has(type)) {
      out.long();
      out.note(
        "This box does not know the type. If it is a domain with a `CHECK` or `NOT NULL` of its own, Postgres rewrites the whole table under this lock. For other types the default is stored once, from Postgres 11.",
        "unsure",
      );
    } else out.note("From Postgres 11 a default like this one is stored once and does not rewrite the table.");
  }
  const ck = findSeq(r, ["CHECK"]);
  if (ck >= 0 && !virtual) out.find("LINT-009");
  if (has(r, "UNIQUE")) out.find("LINT-010");
  else if (primary && filled) out.note("`PRIMARY KEY` builds its index in place, under this lock.", "red");
  const ref = findSeq(r, ["REFERENCES"]);
  if (ref >= 0) {
    const p = name(r, ref + 1);
    if (p) {
      out.also(p, SRE);
      if (filled) out.find("LINT-008");
      else if (!refused) out.note("The new column is null in every row, so Postgres skips the foreign key scan.");
    }
  }
  return true;
}

function addConstraint(t, ctx, out, cname) {
  const k = word(t, 0),
    later = has(t, "NOT", "VALID"),
    using = has(t, "USING", "INDEX");
  if (k === "FOREIGN") {
    const ref = findSeq(t, ["REFERENCES"]);
    if (ref < 0) return false;
    const p = name(t, ref + 1);
    if (p) out.also(p, SRE);
    out.mode(SRE);
    if (!later) out.find("LINT-008");
    else
      out.note(
        "`NOT VALID` skips the scan. Both tables are locked only while the constraint is recorded. Run `VALIDATE CONSTRAINT` in a later migration.",
      );
    return true;
  }
  if (k === "CHECK") {
    const inner = t.slice(2),
      m =
        inner.length >= 4 &&
        inner[1] &&
        inner[1].u === "IS" &&
        inner[2].u === "NOT" &&
        inner[3].u === "NULL" &&
        inner[4] &&
        inner[4].v === ")"
          ? name(inner, 0)
          : null;
    if (cname && m) ctx.proof[out.table.key + "/" + cname] = { col: m.key, valid: !later };
    if (!later) out.find("LINT-009");
    else
      out.note(
        "`NOT VALID` skips the scan, so the lock is held only while the constraint is recorded. Run `VALIDATE CONSTRAINT` in a later migration.",
      );
    return true;
  }
  if (k === "NOT" && word(t, 1) === "NULL") {
    if (!later) out.find("LINT-003");
    else out.note("`NOT VALID` skips the scan. A `NOT NULL` constraint written this way needs Postgres 18.");
    return true;
  }
  if (k === "UNIQUE") {
    if (!using) out.find("LINT-010");
    else out.note("`USING INDEX` adopts an index that already exists, so nothing is built under this lock.");
    return true;
  }
  if (k === "PRIMARY") {
    out.long();
    out.note(
      using
        ? "`USING INDEX` adopts an index that already exists. If the columns are not already `NOT NULL`, Postgres still scans the table to prove it."
        : "A primary key builds its unique index in place, under this lock. `CREATE UNIQUE INDEX CONCURRENTLY` first, then `ADD CONSTRAINT ... PRIMARY KEY USING INDEX`.",
      using ? "" : "red",
    );
    return true;
  }
  if (k === "EXCLUDE") {
    out.note(
      "An exclusion constraint builds its index in place, under this lock. Postgres has no concurrent way to add one.",
      "red",
    );
    return true;
  }
  return false;
}

function alterColumn(t, ctx, out) {
  const col = name(t, 0);
  if (!col) return false;
  let r = t.slice(col.next);
  if (word(r, 0) === "SET" && word(r, 1) === "DATA") r = r.slice(2);
  const a = word(r, 0),
    b = word(r, 1);
  if (a === "TYPE") {
    if (!r[1]) return false;
    const stop = r.findIndex((x, k) => k > 1 && /^(USING|COLLATE)$/.test(x.u)),
      type = show(stop < 0 ? r.slice(1) : r.slice(1, stop), 40),
      T = r[1].u;
    // The one question that decides it, for the page to put before the long way round.
    const sized = r.some((x, k) => k > 1 && (stop < 0 || k < stop) && x.v === "("),
      char = T === "VARCHAR" || (T === "CHARACTER" && word(r, 2) === "VARYING"),
      was = T === "TEXT" ? "`varchar`" : char ? (sized ? "a shorter `varchar`" : "`text`") : "";
    const unless = was
      ? `If \`${col.text}\` is ${was} now, nothing is copied.`
      : /^(NUMERIC|DECIMAL)$/.test(T)
        ? `If \`${col.text}\` is \`numeric\` now and only its precision grows, nothing is copied.`
        : "If Postgres stores the old type the same way, nothing is copied.";
    if (FROM_TYPE_MATTERS.has(T))
      out.find("LINT-004", {
        unless,
        level: "amber",
        title: "Column type change that may rewrite the table",
        why: `Whether this rewrites depends on the type \`${col.text}\` has now, and the statement does not say. \`varchar\` to \`text\` does not. \`integer\` to \`text\` does, and then every row is copied under an \`ACCESS EXCLUSIVE\` lock.`,
        fix: "If it rewrites: add a new column, backfill, switch reads and writes over, drop the old one. A rehearsal answers it, because Postgres itself reports the rewrite.",
      });
    else if (KNOWN_TYPES.has(T))
      out.find("LINT-004", {
        why: /^(BIGINT|INT8)$/.test(T)
          ? "Copies every row under an `ACCESS EXCLUSIVE` lock, so nothing can read it either. `int` to `bigint` is the common one and looks like a widening."
          : `Copies every row under an \`ACCESS EXCLUSIVE\` lock, so nothing can read it either. The exception is a column that is \`${type}\` already.`,
      });
    else
      out.find("LINT-004", {
        unless,
        level: "amber",
        title: "Column type change that may rewrite the table",
        why: `This box does not know the type \`${type}\`. Most type changes copy every row under an \`ACCESS EXCLUSIVE\` lock, and Postgres skips the copy only when the two types are stored the same way.`,
      });
    return true;
  }
  if (a === "SET" && b === "NOT" && word(r, 2) === "NULL") {
    const proofs = Object.entries(ctx.proof).filter(([k, p]) => k.startsWith(out.table.key + "/") && p.col === col.key);
    if (proofs.some(([, p]) => p.valid))
      out.note(
        `A validated \`CHECK\` earlier in this paste already proves \`${col.text}\` has no nulls, so from Postgres 12 the scan is skipped.`,
      );
    else
      out.find(
        "LINT-003",
        ctx.validated.has(out.table.key)
          ? {
              level: "amber",
              why:
                "`SET NOT NULL` reads every row to prove none is null, unless a validated `CHECK (" +
                col.text +
                " IS NOT NULL)` already proves it. A constraint is validated earlier in this paste, and this box cannot see what that constraint says.",
            }
          : { fix: RULES["LINT-003"].fix.replace("col IS", col.text + " IS") },
      );
    return true;
  }
  if (
    (a === "DROP" && b === "NOT") ||
    ((a === "SET" || a === "DROP") && b === "DEFAULT") ||
    (a === "DROP" && /^(IDENTITY|EXPRESSION)$/.test(b)) ||
    (a === "ADD" && b === "GENERATED") ||
    (a === "SET" && /^(GENERATED|STORAGE|COMPRESSION)$/.test(b)) ||
    a === "RESTART"
  ) {
    out.note("A change to the catalogue only. No rows are read or copied.");
    return true;
  }
  if (a === "SET" && b === "EXPRESSION") {
    out.note(
      "Changing a stored generated expression recomputes every row, so Postgres rewrites the table under this lock.",
      "red",
    );
    return true;
  }
  if ((a === "SET" && b === "STATISTICS") || ((a === "SET" || a === "RESET") && r[1] && r[1].v === "(")) {
    out.mode(SUE);
    return true;
  }
  return false;
}

function alterAction(t, ctx, out) {
  const a = word(t, 0),
    b = word(t, 1),
    c = word(t, 2);
  out.mode(AE, true);
  if (a === "ADD") {
    if (b === "CONSTRAINT") {
      const nm = name(t, 2);
      return !!nm && addConstraint(t.slice(nm.next), ctx, out, nm.key);
    }
    if (/^(CHECK|FOREIGN|UNIQUE|PRIMARY|EXCLUDE)$/.test(b) || (b === "NOT" && c === "NULL"))
      return addConstraint(t.slice(1), ctx, out);
    return addColumn(t.slice(1), ctx, out);
  }
  if (a === "ALTER") {
    if (b === "CONSTRAINT") return true;
    return alterColumn(t.slice(b === "COLUMN" ? 2 : 1), ctx, out);
  }
  if (a === "DROP") {
    if (b === "CONSTRAINT") {
      out.note("A change to the catalogue only. If it is a foreign key, the table it points at is locked too.");
      return true;
    }
    const col = name(t, skip(t, b === "COLUMN" ? 2 : 1, IFX));
    if (!col) return false;
    out.note(
      `The drop does not rewrite the table. This box cannot see your views: if one selects \`${col.text}\`, Postgres refuses without \`CASCADE\`, and with \`CASCADE\` it drops the view too, silently. The rehearsal checks that as \`LINT-013\`.`,
      "unsure",
    );
    out.note(
      `If \`${col.text}\` has a foreign key, the table it points at is locked against reads and writes too, until this commits.`,
      "unsure",
    );
    return true;
  }
  if (a === "RENAME") {
    if (b === "TO") {
      out.note(
        "The table is renamed in an instant, and every old instance still running asks for the old name.",
        "unsure",
      );
      ctx.fresh.delete(out.table.key);
      return true;
    }
    if (b === "CONSTRAINT") return true;
    const col = name(t, b === "COLUMN" ? 2 : 1);
    if (!col || word(t, col.next) !== "TO") return false;
    out.find("LINT-012");
    return true;
  }
  if (a === "VALIDATE" && b === "CONSTRAINT") {
    const nm = name(t, 2);
    out.mode(SUE);
    if (nm) {
      const p = ctx.proof[out.table.key + "/" + nm.key];
      if (p) p.valid = true;
      else ctx.validated.add(out.table.key);
    }
    out.validates(out.table);
    out.note("The scan runs under a lock that reads and writes pass through.");
    return true;
  }
  if (a === "ENABLE" || a === "DISABLE") {
    if (b === "TRIGGER" || c === "TRIGGER") {
      out.mode(SRE);
      return true;
    }
    return b === "ROW" || b === "RULE" || c === "RULE";
  }
  if (a === "FORCE" || (a === "NO" && b === "FORCE")) return true;
  if (a === "CLUSTER" && b === "ON") {
    out.mode(SUE);
    return true;
  }
  if (a === "SET" || a === "RESET") {
    if (t[1] && t[1].v === "(") {
      const p = t[2] ? t[2].v.toLowerCase() : "";
      if (!SAFE_STORAGE.test(p)) return false;
      out.mode(SUE);
      return true;
    }
    if (b === "WITHOUT" && c === "CLUSTER") {
      out.mode(SUE);
      return true;
    }
    if (b === "SCHEMA") {
      out.note(
        "The table moves in an instant, and every old instance still running looks for it in the old schema.",
        "unsure",
      );
      return true;
    }
    if (b === "TABLESPACE") {
      out.note("Copies the whole table to the new tablespace, under this lock.", "red");
      return true;
    }
    if (b === "LOGGED" || b === "UNLOGGED" || b === "ACCESS") {
      out.note("Rewrites the whole table, under this lock.", "red");
      return true;
    }
    return false;
  }
  if (a === "ATTACH" && b === "PARTITION") {
    const p = name(t, 2);
    if (!p) return false;
    out.long();
    out.mode(SUE);
    out.also(p, AE);
    out.note(
      `From Postgres 12 the parent takes this weaker lock. \`${p.text}\` is scanned under \`ACCESS EXCLUSIVE\` unless a validated \`CHECK\` already matches the partition bounds. A default partition, if there is one, is locked and scanned the same way.`,
    );
    return true;
  }
  if (a === "DETACH" && b === "PARTITION") {
    const p = name(t, 2);
    if (!p) return false;
    out.long();
    if (word(t, p.next) === "CONCURRENTLY") {
      out.mode(SUE);
      out.outsideTx("DETACH PARTITION ... CONCURRENTLY");
    } else if (word(t, p.next) !== "FINALIZE")
      out.note(
        "`DETACH PARTITION ... CONCURRENTLY`, from Postgres 14, takes a lock that reads and writes pass through.",
        "unsure",
      );
    else out.mode(SUE);
    return true;
  }
  if (a === "OWNER" || a === "INHERIT" || (a === "NO" && b === "INHERIT") || (a === "REPLICA" && b === "IDENTITY"))
    return true;
  if (a === "MODIFY" || a === "CHANGE") {
    out.unread = `\`${a}\` is MySQL syntax. This box reads Postgres only.`;
    return "unread";
  }
  return false;
}

function read(src) {
  const parts = split(String(src || "")),
    ctx = { fresh: new Set(), proof: {}, validated: new Set(), indexes: {} },
    stmts = [];

  for (const p of parts) {
    const t = p.toks,
      st = {
        sql: p.sql,
        line: p.line,
        locks: [],
        findings: [],
        notes: [],
        unread: null,
        kind: "",
        needsNoTx: null,
        rows: null,
      };
    stmts.push(st);
    st.n = stmts.length; // the number the page shows beside it
    const lock = (nm, m) => {
      if (nm && nm.key && ctx.fresh.has(nm.key)) {
        st.fresh = nm.text;
        return;
      }
      const text = nm ? nm.text : null,
        had = st.locks.find((l) => l.on === text);
      if (had) had.mode = Math.max(had.mode, m);
      else st.locks.push({ on: text, mode: m });
    };
    const find = (id, over) => {
      const f = Object.assign({ id }, RULES[id], over);
      if (!st.findings.some((x) => x.id === id && x.why === f.why)) st.findings.push(f);
    };
    const note = (text, level) => {
      if (!st.notes.some((x) => x.text === text)) st.notes.push({ text, level: level || "" });
    };
    const cannot = (why) => {
      st.unread = why;
      st.locks = [];
      st.findings = [];
      st.notes = [];
    };
    const noTx = (what) => {
      st.needsNoTx = what;
    };
    const a = word(t, 0),
      b = word(t, 1);
    st.kind = a;

    if (p.broken) {
      cannot(p.broken + ".");
      continue;
    }
    if (t[0].t === "m") {
      cannot("This is a `psql` command, and only `psql` runs it.");
      continue;
    }
    if (t.some((k) => k.t === "b")) {
      cannot("It uses backticks, which is MySQL quoting. This box reads Postgres only.");
      continue;
    }

    if (a === "ALTER" && b === "TABLE") {
      const i = skip(t, 2, IFX, ["ONLY"]),
        tb = word(t, i) === "ALL" && word(t, i + 1) === "IN" ? null : name(t, i);
      if (!tb || tb.next >= t.length) {
        cannot(tb ? "It names a table and no change to make." : "This box could not find the table name in it.");
        continue;
      }
      const fresh = ctx.fresh.has(tb.key);
      let top = 0,
        bad = null;
      const held = [];
      st.quick = true;
      const long = () => {
        st.quick = false;
      };
      for (const act of commas(t.slice(tb.next))) {
        let m = AE;
        const out = {
          table: tb,
          unread: null,
          long,
          mode: (x) => {
            m = x;
          },
          find: (id, o) => {
            if (SLOW.test(id)) st.slow = true;
            if (st.slow || id === "LINT-002") long();
            held.push(["f", id, o]);
          },
          note: (x, l) => {
            if (l === "red") {
              st.slow = true;
              long();
            }
            held.push(["n", x, l]);
          },
          also: (nm, x) => held.push(["l", nm, x]),
          outsideTx: noTx,
          validates: (x) => {
            if (!fresh) st.validates = x;
          },
        };
        const ok = act.length ? alterAction(act, ctx, out) : false;
        if (ok === "unread") {
          bad = out.unread;
          break;
        }
        if (!ok) {
          bad = act.length ? `This box could not read \`${show(act)}\`.` : "There is a stray comma in it.";
          break;
        }
        top = Math.max(top, m);
      }
      if (bad) {
        cannot(bad);
        continue;
      }
      lock(tb, top);
      if (fresh) st.slow = false; // nothing to copy or scan in a table this file has just made
      for (const [k, x, y] of held) {
        if (k === "l") lock(x, y);
        else if (!fresh) {
          if (k === "f") find(x, y);
          else note(x, y);
        }
      }
      continue;
    }

    if (a === "CREATE") {
      let i = skip(
        t,
        1,
        ["OR", "REPLACE"],
        ["GLOBAL"],
        ["LOCAL"],
        ["TEMP"],
        ["TEMPORARY"],
        ["UNLOGGED"],
        ["RECURSIVE"],
        ["CONSTRAINT"],
      );
      const what = word(t, i),
        replace = b === "OR";
      if (what === "UNIQUE" || what === "INDEX") {
        if (what === "UNIQUE") i++;
        if (word(t, i) !== "INDEX") {
          cannot("This box could not read it as a `CREATE INDEX`.");
          continue;
        }
        i++;
        const conc = word(t, i) === "CONCURRENTLY";
        if (conc) i++;
        i = skip(t, i, IFNX);
        let ix = null;
        if (word(t, i) !== "ON") {
          ix = name(t, i);
          i = ix ? ix.next : i;
        }
        if (word(t, i) !== "ON") {
          cannot("This box could not find the table the index is on.");
          continue;
        }
        const only = word(t, i + 1) === "ONLY",
          tb = name(t, skip(t, i + 1, ["ONLY"]));
        if (!tb) {
          cannot("This box could not find the table the index is on.");
          continue;
        }
        if (ix) ctx.indexes[ix.key] = tb;
        const fresh = ctx.fresh.has(tb.key);
        lock(tb, conc ? SUE : SHARE);
        if (conc) {
          noTx("CREATE INDEX CONCURRENTLY");
          note(
            "Reads and writes carry on while it builds. It waits for transactions that are already open, and a failed build leaves an invalid index to drop. It cannot run inside a transaction, so tell your migration tool not to wrap this file in one.",
          );
        } else if (!fresh) {
          find("LINT-005");
          if (only)
            note(
              "`ON ONLY` builds nothing when the table is a partitioned parent. This box cannot see whether it is.",
              "unsure",
            );
        }
        continue;
      }
      if (what === "TABLE") {
        const ifn = word(t, i + 1) === "IF";
        i = skip(t, i + 1, IFNX);
        const tb = name(t, i);
        if (!tb) {
          cannot("This box could not find the table name in it.");
          continue;
        }
        if (!ifn) ctx.fresh.add(tb.key);
        else
          note(
            `If \`${tb.text}\` already exists, Postgres skips this and says so in a notice. The table it leaves may not match.`,
            "unsure",
          );
        let k = tb.next;
        if (word(t, k) === "PARTITION" && word(t, k + 1) === "OF") {
          const par = name(t, k + 2);
          if (par) {
            lock(par, AE);
            if (!ctx.fresh.has(par.key))
              note(
                "Creating a partition this way locks the parent table. Creating the table on its own and then `ATTACH PARTITION` takes a weaker lock on it, from Postgres 12. A default partition, if there is one, is locked and scanned either way.",
                "unsure",
              );
          }
        }
        t.forEach((x, q) => {
          if (x.u === "REFERENCES") {
            const r = name(t, q + 1);
            if (r && r.key !== tb.key) lock(r, SRE);
          }
        });
        if (st.locks.length && st.locks.every((l) => l.mode === SRE)) {
          st.quick = true;
          note(
            "The new table is empty, so there is nothing to scan. Each table it references is locked against writes until the transaction commits.",
          );
        }
        st.creates = tb.text;
        continue;
      }
      if (what === "VIEW" || what === "MATERIALIZED") {
        const v = name(t, skip(t, what === "VIEW" ? i + 1 : i + 2, IFNX));
        if (!v) {
          cannot("This box could not find the view name in it.");
          continue;
        }
        if (replace) {
          st.quick = true;
          lock({ text: v.text, key: "\0" + v.key }, AE);
        } else
          st.idle =
            what === "VIEW"
              ? "Creates a view. Nothing already running waits for it."
              : "Reads its source tables under `ACCESS SHARE`. Nothing waits for it.";
        continue;
      }
      if (what === "TRIGGER") {
        const on = findSeq(t, ["ON"]),
          tb = on > 0 ? name(t, on + 1) : null;
        if (!tb) {
          cannot("This box could not find the table the trigger is on.");
          continue;
        }
        st.quick = true;
        lock(tb, SRE);
        continue;
      }
      if (what === "POLICY" || what === "RULE") {
        const on = findSeq(t, [what === "RULE" ? "TO" : "ON"]),
          tb = on > 0 ? name(t, on + 1) : null;
        if (!tb) {
          cannot("This box could not find the table it applies to.");
          continue;
        }
        st.quick = true;
        lock(tb, AE);
        continue;
      }
      if (what === "STATISTICS") {
        const on = findSeq(t, ["FROM"]),
          tb = on > 0 ? name(t, on + 1) : null;
        if (tb) lock(tb, SUE);
        else cannot("This box could not find the table in it.");
        continue;
      }
      if (what === "FUNCTION" || what === "PROCEDURE") {
        st.idle = "Stores the body without running it. This box did not read the body.";
        continue;
      }
      if (/^(TYPE|DOMAIN|SEQUENCE|SCHEMA|ROLE|USER|GROUP|COLLATION)$/.test(what)) {
        st.idle = "Takes no lock on a table.";
        continue;
      }
      if (what === "EXTENSION") {
        cannot("An extension runs its own install script, and this box cannot see that script.");
        continue;
      }
      cannot(what ? `This box does not know \`CREATE ${what}\`.` : "It stops after `CREATE`.");
      continue;
    }

    if (a === "DROP") {
      const mat = b === "MATERIALIZED",
        conc = word(t, 2) === "CONCURRENTLY";
      const i = skip(t, mat ? 3 : conc ? 3 : 2, IFX),
        list = names(t, i),
        cascade = has(t, "CASCADE");
      if (
        /^(TABLE|INDEX|VIEW|MATERIALIZED|TYPE|FUNCTION|PROCEDURE|SEQUENCE|SCHEMA|DOMAIN|ROLE|USER|TRIGGER|POLICY|RULE|EXTENSION)$/.test(
          b,
        ) &&
        !list.length
      ) {
        cannot(`It does not say what to drop.`);
        continue;
      }
      if (b === "TABLE") {
        let old = false;
        for (const x of list) {
          if (!ctx.fresh.has(x.key)) old = true;
          lock(x, AE);
          ctx.fresh.delete(x.key);
        }
        if (old) {
          find("LINT-016");
          note(
            "If it has foreign keys, the tables they point at are locked against reads and writes too, until this commits.",
            "unsure",
          );
          if (cascade)
            note(
              "`CASCADE` also drops the views and foreign keys that depend on it. This box cannot see which.",
              "unsure",
            );
        }
        continue;
      }
      if (b === "INDEX") {
        st.quick = true;
        for (const x of list) {
          const tb = ctx.indexes[x.key];
          if (tb) lock(tb, conc ? SUE : AE);
          else lock({ text: `the table \`${x.text}\` is built on`, key: "\0" + x.key }, conc ? SUE : AE);
        }
        if (conc) {
          noTx("DROP INDEX CONCURRENTLY");
          note(
            "Reads and writes carry on. It cannot run inside a transaction, so tell your migration tool not to wrap this file in one.",
          );
        } else if (!list.every((x) => ctx.indexes[x.key] && ctx.fresh.has(ctx.indexes[x.key].key))) find("LINT-006");
        continue;
      }
      if (b === "VIEW" || mat) {
        st.quick = true;
        for (const x of list) lock({ text: x.text, key: "\0" + x.key }, AE);
        if (cascade) note("`CASCADE` also drops whatever depends on it. This box cannot see what that is.", "unsure");
        continue;
      }
      if (b === "TRIGGER" || b === "POLICY" || b === "RULE") {
        const on = findSeq(t, ["ON"]),
          tb = on > 0 ? name(t, on + 1) : null;
        if (!tb) {
          cannot("This box could not find the table in it.");
          continue;
        }
        st.quick = true;
        lock(tb, AE);
        continue;
      }
      if (/^(TYPE|FUNCTION|PROCEDURE|SEQUENCE|SCHEMA|DOMAIN|EXTENSION)$/.test(b)) {
        if (cascade) {
          cannot(
            "`CASCADE` drops whatever depends on this, tables and columns included, and this box cannot see what does.",
          );
          continue;
        }
        st.idle = "Takes no lock on a table. Postgres refuses it while anything still depends on it.";
        continue;
      }
      if (b === "ROLE" || b === "USER") {
        st.idle = "Takes no lock on a table.";
        continue;
      }
      cannot(b ? `This box does not know \`DROP ${b}\`.` : "It stops after `DROP`.");
      continue;
    }

    if (a === "TRUNCATE") {
      const list = names(t, skip(t, 1, ["TABLE"]));
      if (!list.length) {
        cannot("It does not name a table.");
        continue;
      }
      let old = false;
      for (const x of list) {
        if (!ctx.fresh.has(x.key)) old = true;
        lock(x, AE);
      }
      if (old) {
        find("LINT-017");
        if (has(t, "CASCADE"))
          note("`CASCADE` also empties every table with a foreign key to it. This box cannot see which.", "red");
      }
      continue;
    }

    if (a === "REINDEX") {
      const opts =
        t[1] && t[1].v === "("
          ? t.slice(
              2,
              t.findIndex((x) => x.v === ")"),
            )
          : [];
      let i = opts.length ? opts.length + 3 : 1;
      const kind = word(t, i);
      let conc = opts.some((x) => x.u === "CONCURRENTLY");
      i++;
      if (word(t, i) === "CONCURRENTLY") {
        conc = true;
        i++;
      }
      const x = name(t, i);
      if (!/^(INDEX|TABLE|SCHEMA|DATABASE|SYSTEM)$/.test(kind) || (!x && !/^(DATABASE|SYSTEM)$/.test(kind))) {
        cannot("This box could not read what it rebuilds.");
        continue;
      }
      const on =
        kind === "TABLE"
          ? x
          : kind === "INDEX"
            ? ctx.indexes[x.key] || { text: `the table \`${x.text}\` is built on`, key: "\0" + x.key }
            : { text: "each table in turn", key: "\0all" };
      lock(on, conc ? SUE : SHARE);
      if (conc) {
        noTx("REINDEX CONCURRENTLY");
        note("Reads and writes carry on while it rebuilds. It cannot run inside a transaction.");
      } else {
        find("LINT-007");
        if (!ctx.fresh.has(on.key))
          lock(
            kind === "INDEX"
              ? { text: `the index \`${x.text}\``, key: "\0i" + x.key }
              : { text: kind === "TABLE" ? `the indexes of \`${x.text}\`` : "the indexes of each table", key: "\0i" },
            AE,
          );
      }
      continue;
    }

    if (a === "VACUUM") {
      let i = 1,
        full = false;
      if (t[1] && t[1].v === "(") {
        const e = t.findIndex((x) => x.v === ")");
        const opts = commas(t.slice(2, e));
        full = opts.some(
          (o) => word(o, 0) === "FULL" && !/^(FALSE|OFF)$/.test(word(o, 1)) && !(o[1] && o[1].v === "0"),
        );
        i = e + 1;
      }
      while (/^(FULL|FREEZE|VERBOSE|ANALYZE|ANALYSE)$/.test(word(t, i))) {
        if (word(t, i) === "FULL") full = true;
        i++;
      }
      const list = names(t, i);
      for (const x of list.length ? list : [{ text: "every table, one at a time", key: "\0all" }])
        lock(x, full ? AE : SUE);
      noTx("VACUUM");
      if (full) find("LINT-014");
      else note("Reads and writes carry on while it runs.");
      continue;
    }
    if (a === "CLUSTER") {
      let i = t[1] && t[1].v === "(" ? t.findIndex((x) => x.v === ")") + 1 : skip(t, 1, ["VERBOSE"]);
      const x = name(t, i);
      lock(x || { text: "every table that was clustered before", key: "\0all" }, AE);
      find("LINT-015");
      continue;
    }
    if (a === "ANALYZE" || a === "ANALYSE") {
      const x = name(t, t[1] && t[1].v === "(" ? t.findIndex((q) => q.v === ")") + 1 : skip(t, 1, ["VERBOSE"]));
      lock(x || { text: "every table, one at a time", key: "\0all" }, SUE);
      continue;
    }
    if (a === "REFRESH") {
      const i = skip(t, 1, ["MATERIALIZED", "VIEW"]),
        conc = word(t, i) === "CONCURRENTLY",
        v = name(t, conc ? i + 1 : i);
      if (!v || i === 1) {
        cannot("This box could not find the view name in it.");
        continue;
      }
      lock({ text: v.text, key: "\0" + v.key }, conc ? EXCL : AE);
      note(
        conc
          ? "The view can be read while it refreshes."
          : "Nothing can read the view until it finishes. `REFRESH MATERIALIZED VIEW CONCURRENTLY` lets reads through, and needs a unique index on the view.",
        conc ? "" : "unsure",
      );
      continue;
    }

    if (/^(UPDATE|DELETE|INSERT|MERGE|WITH)$/.test(a)) {
      let i = 0,
        verb = a;
      if (a === "WITH") {
        const k = ["UPDATE", "DELETE", "INSERT", "MERGE", "SELECT"]
          .map((w) => [findSeq(t, [w]), w])
          .filter((x) => x[0] > 0)
          .sort((x, y) => x[0] - y[0])[0];
        if (!k) {
          cannot("This box could not find the statement after `WITH`.");
          continue;
        }
        i = k[0];
        verb = k[1];
        if (verb === "SELECT" && t.some((x) => /^(UPDATE|DELETE|INSERT)$/.test(x.u))) {
          cannot("It changes rows inside a `WITH` clause, and this box does not read that deep.");
          continue;
        }
      }
      if (verb === "SELECT") {
        st.idle = "Reads its tables under `ACCESS SHARE`. Nothing waits for it.";
        continue;
      }
      const j = skip(t, i + 1, ["FROM"], ["INTO"], ["ONLY"]),
        tb = name(t, j);
      if (!tb || (verb === "UPDATE" && !has(t, "SET")) || (verb !== "UPDATE" && j === i + 1)) {
        cannot(`This box could not read it as \`${verb}\`.`);
        continue;
      }
      lock(tb, WRITE);
      st.rows = verb === "UPDATE" || verb === "DELETE" ? tb.text : null;
      if (st.rows && findSeq(t, ["WHERE"], j) < 0 && !ctx.fresh.has(tb.key))
        note(
          `There is no \`WHERE\`, so it touches every row, and each row stays locked against other writers until it commits. Run it in batches.`,
          "unsure",
        );
      continue;
    }
    if (a === "SELECT") {
      const cfg = t.findIndex((x) => x.v.toLowerCase() === "set_config");
      if (cfg > 0) {
        const args = commas(t.slice(cfg + 2, t.length - (t[t.length - 1].v === ")" ? 1 : 0)));
        st.config = {
          name: args[0] && args[0][0] && args[0][0].text,
          value: args[1] && args[1][0],
          local: args[2] && word(args[2], 0) === "TRUE",
          odd: !args[2] || !/^(TRUE|FALSE)$/.test(word(args[2], 0)),
        };
        st.idle = "Changes a setting. Takes no lock on a table.";
        continue;
      }
      const lk = findSeq(t, ["FOR", "UPDATE"]) > 0;
      const calls = t.some(
        (x, k) =>
          x.t === "w" &&
          t[k + 1] &&
          t[k + 1].v === "(" &&
          !/^(COUNT|SUM|MIN|MAX|AVG|COALESCE|IN|EXISTS|LOWER|UPPER|NOW|SETVAL|NEXTVAL|VALUES|AND|OR|WHERE|ON|OVER|FILTER|ANY|ALL|SELECT|FROM|AS|NOT)$/.test(
            x.u,
          ),
      );
      st.idle = lk
        ? "Locks the rows it reads against other writers until commit."
        : "Reads its tables under `ACCESS SHARE`. Nothing waits for it.";
      if (calls) note("It calls a function, and this box cannot see what that function does.", "unsure");
      continue;
    }
    if (a === "COPY") {
      const x = name(t, 1);
      if (!x) {
        st.idle = "Reads its tables under `ACCESS SHARE`. Nothing waits for it.";
        continue;
      }
      lock(x, has(t, "FROM") ? WRITE : READ);
      continue;
    }
    if (a === "LOCK") {
      const list = names(t, skip(t, 1, ["TABLE"]));
      if (!list.length) {
        cannot("It does not name a table.");
        continue;
      }
      const k = findSeq(t, ["IN"]);
      let m = AE;
      if (k > 0) {
        const e = t.findIndex((x, q) => q > k && x.u === "MODE");
        m = MODES.indexOf(
          t
            .slice(k + 1, e < 0 ? t.length : e)
            .map((x) => x.u)
            .join(" "),
        );
        if (m < 1) {
          cannot("This box does not know that lock mode.");
          continue;
        }
      }
      for (const x of list) lock(x, m);
      note("Held until the transaction commits.");
      continue;
    }
    if (a === "COMMENT") {
      const x = b === "ON" && /^(TABLE|COLUMN)$/.test(word(t, 2)) ? name(t, 3) : null;
      if (x) {
        if (word(t, 2) === "COLUMN") {
          const cut = x.text.split(".");
          cut.pop();
          x.text = x.key = cut.join(".");
        }
        lock(x, SUE);
      } else st.idle = "Takes no lock on a table.";
      continue;
    }
    if (a === "GRANT" || a === "REVOKE") {
      st.idle = "Changes privileges. Nothing already running waits for it.";
      continue;
    }

    if (a === "ALTER") {
      if (b === "INDEX") {
        const x = name(t, skip(t, 2, IFX)),
          r = x ? word(t, x.next) : "";
        const on = x && { text: x.text, key: "\0" + x.key };
        if (r === "RENAME") {
          lock(on, SUE);
          note("From Postgres 12. Before that it takes `ACCESS EXCLUSIVE` on the index.");
        } else if (r === "SET" && t[x.next + 1] && t[x.next + 1].v === "(") lock(on, SUE);
        else if (r === "SET" && word(t, x.next + 1) === "TABLESPACE") {
          lock(on, AE);
          note("Copies the whole index under this lock.", "red");
        } else cannot("This box does not know this change to an index.");
        continue;
      }
      if (b === "TYPE") {
        const x = name(t, 2),
          r = x ? [word(t, x.next), word(t, x.next + 1)] : [];
        if (r[0] === "ADD" && r[1] === "VALUE") {
          st.idle =
            "Adds a value to the enum. Takes no lock on a table. Nothing can use the value before this commits, so use it in the next migration. Before Postgres 12 it cannot run inside a transaction.";
        } else if (/^(RENAME|OWNER|SET)$/.test(r[0])) st.idle = "Takes no lock on a table.";
        else cannot("Changing a composite type can touch every table that uses it, and this box cannot see which do.");
        continue;
      }
      if (b === "POLICY") {
        const on = findSeq(t, ["ON"]),
          tb = on > 0 ? name(t, on + 1) : null;
        if (tb) {
          st.quick = true;
          lock(tb, AE);
        } else cannot("This box could not find the table in it.");
        continue;
      }
      if (/^(ROLE|USER|DATABASE)$/.test(b)) {
        st.idle = "Takes no lock on a table.";
        if (t.some((x) => x.v.toLowerCase() === "lock_timeout"))
          note("This reaches only sessions that start later, so it does not cover the statements below it.");
        continue;
      }
      if (/^(FUNCTION|PROCEDURE|SCHEMA|DEFAULT|SEQUENCE)$/.test(b)) {
        st.idle = b === "SEQUENCE" ? "Locks the sequence for a moment, and no table." : "Takes no lock on a table.";
        continue;
      }
      cannot(b ? `This box does not know \`ALTER ${b}\`.` : "It stops after `ALTER`.");
      continue;
    }
    if (a === "DO") {
      cannot("A `DO` block runs code, and this box does not read inside it. A rehearsal runs it.");
      continue;
    }
    if (a === "CALL" || a === "EXECUTE") {
      cannot("It runs something defined elsewhere, and this box cannot see what that does.");
      continue;
    }
    if (a === "EXPLAIN") {
      cannot("`EXPLAIN` was not read. With `ANALYZE` it runs the statement for real.");
      continue;
    }
    if (
      /^(SET|RESET|BEGIN|START|COMMIT|END|ROLLBACK|ABORT|SAVEPOINT|RELEASE|SHOW|NOTIFY|LISTEN|DISCARD|DEALLOCATE)$/.test(
        a,
      )
    ) {
      if (a === "SET" && t.length < 3) {
        cannot("It does not say what to set.");
        continue;
      }
      st.control = true;
      st.idle = /^(BEGIN|START)$/.test(a)
        ? "Opens a transaction. Every lock below is held until it commits."
        : /^(COMMIT|END)$/.test(a)
          ? "Commits, and lets go of every lock taken above."
          : /^(ROLLBACK|ABORT)$/.test(a)
            ? "Undoes the transaction, settings included."
            : /^(SET|RESET)$/.test(a)
              ? "Changes a setting. Takes no lock on a table."
              : "Takes no lock on a table.";
      continue;
    }
    cannot(
      t[0].t === "w"
        ? `\`${t[0].v.slice(0, 24)}\` is not a command this box knows.`
        : "It does not start with an SQL command.",
    );
  }

  /* ---------- rules about the file: transactions and lock_timeout ---------- */

  const begins = stmts.some((s) => /^(BEGIN|START)$/.test(s.kind) && !s.unread),
    loose = stmts.some((s) => s.needsNoTx);
  const base = { on: false, why: "" };
  let session = { ...base },
    local = null,
    saved = null,
    tx = begins || loose ? 0 : 1,
    ids = 1,
    open = null;
  const told = { timeout: false },
    txs = {};
  const literal = (v) => {
    if (!v || v.t === "v" || (v.t === "w" && !/^\d/.test(v.v) && v.u !== "DEFAULT"))
      return {
        on: false,
        why: "The `lock_timeout` value is not written out in the file, so this box does not count it.",
      };
    if (v.u === "DEFAULT") return { on: false, why: "" };
    const s = (v.t === "s" ? v.text : v.v).trim(),
      m = /^(\d+(?:\.\d+)?)\s*(us|ms|s|min|h|d)?$/.exec(s);
    if (!m) return { on: false, why: "This box could not read the `lock_timeout` value." };
    return +m[1] === 0
      ? { on: false, why: "`lock_timeout` is set to `0`, which turns it off." }
      : { on: true, why: "" };
  };
  for (const [at, s] of stmts.entries()) {
    const t = parts[at].toks;
    if (s.unread) {
      s.tx = tx;
      continue;
    }
    const a = s.kind;
    if (/^(BEGIN|START)$/.test(a)) {
      tx = ++ids;
      open = s;
      saved = { ...session };
      local = null;
    } else if (/^(COMMIT|END)$/.test(a)) {
      tx = 0;
      open = null;
      local = null;
      saved = null;
    } else if (/^(ROLLBACK|ABORT)$/.test(a)) {
      if (has(t, "TO")) {
        session = {
          on: false,
          why: "A `ROLLBACK TO SAVEPOINT` may have undone the `lock_timeout`, so this box does not count it.",
        };
        local = null;
      } else {
        if (saved) session = saved;
        tx = 0;
        open = null;
        local = null;
        saved = null;
      }
    } else if (a === "SET" || a === "RESET") {
      const isLocal = word(t, 1) === "LOCAL",
        i = skip(t, 1, ["LOCAL"], ["SESSION"]),
        nm = t[i] ? t[i].v.toLowerCase() : "";
      if (a === "RESET" && (nm === "lock_timeout" || nm === "all")) {
        session = { on: false, why: "A `RESET` before it turned `lock_timeout` back off." };
        local = null;
      } else if (nm === "lock_timeout") {
        const v = literal(t[i + 2]);
        if (isLocal) {
          if (tx) local = v;
          else {
            local = null;
            s.notes.push({ text: "`SET LOCAL` does nothing outside a transaction.", level: "unsure" });
          }
        } else {
          session = v;
          local = null;
        }
      }
    } else if (s.config && s.config.name === "lock_timeout") {
      const v = s.config.odd
        ? {
            on: false,
            why: "The `set_config` call does not spell out whether it is local, so this box does not count it.",
          }
        : literal(s.config.value);
      if (s.config.local) {
        if (tx) local = v;
      } else {
        session = v;
        local = null;
      }
    }
    s.tx = tx;
    s.open = open;
    if (s.needsNoTx && tx && open)
      s.findings.unshift({
        id: "",
        level: "red",
        title: "Postgres refuses this inside a transaction",
        why: `\`${s.needsNoTx}\` cannot run inside a transaction block, and the \`BEGIN\` in statement ${open.n} is still open here.`,
        fix: "Move it to a migration of its own, and tell the tool not to wrap that file in a transaction.",
      });
    const hard = s.locks.filter((l) => l.mode >= SHARE).sort((x, y) => y.mode - x.mode)[0];
    if (hard && !told.timeout) {
      const now = local || session;
      if (!now.on) {
        told.timeout = true;
        s.findings.push(
          Object.assign(
            { id: "LINT-001" },
            RULES["LINT-001"],
            now.why ? { why: now.why + " " + RULES["LINT-001"].why } : {},
          ),
        );
      }
    }
    if (tx && s.validates) {
      const add = stmts
        .slice(0, at)
        .find((x) => x.tx === tx && x.locks.some((l) => l.on === s.validates.text && l.mode >= SHARE));
      if (add)
        s.notes = [
          {
            level: "red",
            text: `This runs in the same transaction as statement ${add.n}, so the \`${MODES[add.locks.find((l) => l.on === s.validates.text).mode]}\` lock taken there is still held for the whole scan. Put \`VALIDATE CONSTRAINT\` in a second migration.`,
          },
        ];
    }
    if (tx) {
      const g = (txs[tx] = txs[tx] || {});
      if (hard && a !== "LOCK") (g.ddls = g.ddls || []).push({ s, hard });
      if (s.rows) (g.rows = g.rows || []).push(s);
    }
  }
  for (const g of Object.values(txs))
    if (g.ddls && g.rows)
      for (const r of g.rows) {
        const before = g.ddls.filter((d) => d.s.n < r.n),
          first = !before.length,
          ddl = (first ? g.ddls : before).slice().sort((x, y) => y.hard.mode - x.hard.mode)[0];
        const where = `the \`${MODES[ddl.hard.mode]}\` lock on ${ddl.hard.on && !/`/.test(ddl.hard.on) ? "`" + ddl.hard.on + "`" : ddl.hard.on || "the table"} from statement ${ddl.s.n}`;
        r.findings.unshift(
          Object.assign(
            { id: "LINT-011" },
            RULES["LINT-011"],
            first
              ? {
                  level: "amber",
                  why: `Both run in one transaction. The rows change first here, so ${where} is taken at the end. If that lock is not granted in time, the whole row change rolls back with it.`,
                }
              : {
                  why: `${r.open ? "Both run between the same `BEGIN` and `COMMIT`, so the lock the schema change took is held for the length of the backfill, not the length of the schema change." : RULES["LINT-011"].why} Here that is ${where}.`,
                },
          ),
        );
      }

  for (const s of stmts) {
    s.locks.sort((x, y) => y.mode - x.mode);
    s.top = s.locks.length ? s.locks[0].mode : 0;
  }

  // A short lock is not short when slow work follows it in the same transaction: Postgres lets go of it at the commit.
  const said = (x) =>
    x.findings.some((f) => f.id === "LINT-011") || (x.validates && x.notes.some((n) => n.level === "red")); // already said on that statement
  const slow = (x) => !x.unread && (said(x) || !!x.validates || x.slow || x.findings.some((f) => SLOW.test(f.id)));
  stmts.forEach((s, i) => {
    if (!s.quick || s.unread || s.top < SHARE || !s.tx) return;
    const later = stmts.slice(i + 1).filter((x) => x.tx === s.tx && slow(x)),
      last = later[later.length - 1];
    if (!last) return;
    s.until = last.n;
    if (!said(last))
      s.notes.push({
        level: "red",
        text: `${s.open ? "The transaction is still open" : "Most migration tools run a file in one transaction"}, so this lock is held until statement ${last.n} is done. Give each its own migration.`,
      });
  });
  return {
    statements: stmts,
    findings: stmts.reduce((n, s) => n + s.findings.length, 0),
    warnings: stmts.reduce((n, s) => n + s.notes.filter((x) => x.level === "red").length, 0),
    unread: stmts.filter((s) => s.unread).length,
    wrapped: !begins && !loose,
  };
}

export { read, split, MODES };

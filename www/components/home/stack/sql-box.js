/* The box that reads a Postgres migration in the browser and says what it would lock.
   It makes no request. What somebody types comes back as text on the page, so the box carries `ph-no-capture`:
   without it a session recording would send that text to PostHog, and "Nothing is sent" would be false. */
import { read, MODES } from "./sql-lint.js";
import { rewrite } from "./sql-rewrite.js";
import { AGENT_PROMPT, INSTALL, MAILTO, RUN } from "./run.js";

const $ = (s, r = document) => r.querySelector(s),
  $$ = (s, r = document) => [...r.querySelectorAll(s)];
const esc = (s) => String(s).replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c]);
const md = (s) => esc(s).replace(/`([^`]+)`/g, "<code>$1</code>");
let calm, narrow; // set when the box is mounted, so that this file can also be read on the server
const T = "SET lock_timeout = '3s';\n",
  SCRIPT = "https://antifailure.dev/install.sh",
  RULES = "https://antifailure.dev/docs/reference/lint-findings",
  LONGEST = 50000; // reading more than this holds up the page while somebody types

/* ---------- samples ---------- */
const SAMPLES = [
  ["Widen a column (the recorded run)", RUN.sql],
  ["Index a busy table", "CREATE INDEX orders_status_idx ON orders (status);"],
  [
    "Add a column and fill it in one file",
    T + "ALTER TABLE orders ADD COLUMN currency text;\nUPDATE orders SET currency = 'usd' WHERE currency IS NULL;",
  ],
  [
    "Add a foreign key",
    T +
      "ALTER TABLE orders\n  ADD CONSTRAINT orders_customer_fk\n  FOREIGN KEY (customer_id) REFERENCES customers (id);",
  ],
  [
    "Build an index inside a transaction",
    "BEGIN;\nCREATE INDEX CONCURRENTLY orders_status_idx ON orders (status);\nCOMMIT;",
  ],
  ["Run code this box cannot read", "DO $$\nBEGIN\n  EXECUTE 'ALTER TABLE orders ADD COLUMN note text';\nEND $$;"],
  ["A change with nothing to report", T + "ALTER TABLE orders ADD COLUMN total_cents_wide bigint;"],
];

/* ---------- the answer ---------- */

const isSample = (sql) =>
  /^alter table (only )?(public\.)?orders alter (column )?total_cents (set data )?type (bigint|int8)$/i.test(
    sql.replace(/\s+/g, " ").trim(),
  );
const effect = (m) => (m >= 8 ? 2 : m >= 5 ? 1 : 0),
  WAIT = ["reads and writes carry on", "reads carry on, writes wait", "reads and writes wait"],
  BRIEF = ["", "writes wait for a moment", "reads and writes wait for a moment"];
const momentary = (s) => !!s.quick && !s.until;
const meter = (m, short) =>
  `<span class="bx-meter" data-e="${short ? Math.min(1, effect(m)) : effect(m)}" aria-hidden="true">${MODES.slice(1)
    .map((_, i) => `<i class="${i < m ? "on" : ""}" style="height:${2 + (i + 1) * 1.75}px"></i>`)
    .join("")}</span>`;
const list = (a) => (a.length < 2 ? a.join("") : a.slice(0, -1).join(", ") + " and " + a[a.length - 1]);
const plural = (n, w) => `${n} ${w}${n === 1 ? "" : "s"}`;
const target = (on) => (on ? (/`|every|each/.test(on) ? md(on) : `<code>${esc(on)}</code>`) : "a table");
const worst = (r) => Math.max(...r.statements.map((s) => s.top));

const refuses = (s) => s.findings.some((f) => f.id === "LINT-002"); // the statement does not run at all on a table with rows
function headline(r) {
  const s = r.statements,
    readable = s.length - r.unread;
  if (!readable) return ["This box could not read that.", "So it cannot say whether it is safe."];
  // The locks that last decide the sentence. The ones held for a moment only do when there is nothing worse.
  const lasting = s.filter((x) => x.top >= 5 && !momentary(x)),
    short = !lasting.length,
    pool = short ? s : lasting,
    top = Math.max(...pool.map((x) => x.top)),
    bad = r.findings + r.warnings,
    tables = [...new Set(pool.flatMap((x) => x.locks.filter((l) => l.mode === top).map((l) => target(l.on))))],
    on = tables.length > 3 ? plural(tables.length, "table") : list(tables);
  const could = r.unread ? ` ${plural(r.unread, "statement")} could not be read.` : "",
    count =
      s.length === 1 && bad
        ? ""
        : `${[r.findings && plural(r.findings, "finding"), r.warnings && plural(r.warnings, "warning")].filter(Boolean).join(" and ") || "No findings"} in ${plural(readable, "statement")}.${could}`;
  if (!bad)
    return [
      r.unread ? "Nothing found in the part it could read." : "No lock problem found.",
      top >= 5
        ? `${count} It still takes <code>${MODES[top]}</code> on ${on}, ${short ? "for a moment" : "for as long as the statement runs"}.`
        : `${count} Nothing already running has to wait for it.`,
    ];
  const refused = s.find(refuses);
  if (refused)
    return [
      `This fails if ${target(refused.locks[0] && refused.locks[0].on)} has rows.`,
      `${count && count + " "}The old rows have no value for the new column, so Postgres refuses it. On an empty test table it passes.`,
    ];
  if (top < 5)
    return [
      "This needs a change before it ships.",
      count || "No lock here blocks reads or writes. What it does to the rows is the problem.",
    ];
  const maybe = !short && lasting.every((x) => x.findings.some((f) => f.unless)),
    wordy = /^the /.test(on),
    who = top >= 8 ? "Reads and writes" : "Writes",
    wait = wordy
      ? `${who} wait${short ? " for a moment" : ""} on ${on}`
      : `${who} ${top >= 8 ? "on" : "to"} ${on} wait${short ? " for a moment" : ""}`;
  if (maybe)
    return [
      wordy ? `${who} may wait a long time on ${on}.` : `${who} ${top >= 8 ? "on" : "to"} ${on} may wait a long time.`,
      `${count && count + " "}If the old type means copying the table, they wait until the copy is done. This page cannot see the old type or your rows.`,
    ];
  return [
    wait + ".",
    `${count && count + " "}${short ? "Nothing is copied or scanned, so the size of the table does not matter. Getting the lock is the risk." : "How long depends on your rows, and this page cannot see them."}`,
  ];
}
// The box reads locks and rewrites. A statement that changes who may read or write says that nobody checked that part.
const access = (sql) =>
  /^(grant|revoke|alter default privileges|(create|alter|drop) (role|user|group|policy))\b|^alter table .* row level security\b/i.test(
    sql
      .replace(/--.*$/gm, " ")
      .replace(/\/\*[\s\S]*?\*\//g, " ")
      .replace(/\s+/g, " ")
      .trim(),
  );
// One line for what is wrong. The reason and the rule behind it open underneath. The advice in words shows only where this page has no SQL to offer.
const finding = (f, answered) =>
  `<div class="bx-f ${f.level === "amber" ? "amber" : ""}">${f.why || f.id ? `<details><summary><span>${esc(f.title)}</span><u>Why</u></summary><p>${md(f.why)}${answered ? " " + md(f.fix) : ""}${f.id ? ` <a href="${RULES}">Rule ${f.id}</a>` : ""}</p></details>` : `<b>${esc(f.title)}</b>`}${answered ? "" : `<p class="bx-fix"><b>Instead:</b> ${md(f.fix)}</p>`}</div>`;
const FOOT = {
  points:
    "<code>:value</code> stands for what each old row points at, and <code>id</code> for your primary key. Run each step as its own migration, so a short lock never waits behind a long scan.",
  timeout: "If it cannot get the lock in three seconds it stops, and nothing has changed. Have the deploy try again.",
  batch:
    "<code>id</code> stands for your primary key. Carry over the old column’s default, indexes and constraints, which this page cannot see.",
  fill: "<code>:value</code> stands for what the old rows should hold. Postgres stores a constant default once, so nothing is rewritten. If each row needs its own value, add the column without <code>NOT NULL</code>, fill it in batches, then require it.",
  alone: "It cannot run inside a transaction, so tell your migration tool not to wrap this one.",
};
// The most useful one in an answer is open. The others fold, so a long migration still reads as a list of problems.
function safer(s, folded) {
  const steps = rewrite(s);
  if (!steps) return "";
  const maybe = s.findings.find((f) => f.unless),
    name = maybe ? "If it is copied, write this instead" : "Write this instead";
  const foot = steps[0].timeout
    ? FOOT.timeout
    : steps.some((x) => x.points)
      ? FOOT.points
      : steps.some((x) => x.value)
        ? FOOT.fill
        : steps.some((x) => x.batch)
          ? FOOT.batch
          : steps.some((x) => x.alone)
            ? FOOT.alone + (steps[0].but || "")
            : "Run them as separate migrations, so the second one does not wait behind the lock the first one takes.";
  const copy = `<button class="bx-cp" type="button" data-copy="${esc(steps.map((x) => `-- ${x.say}\n${x.sql}`).join("\n\n"))}" aria-label="Copy the safer SQL"><span data-label>Copy</span></button>`;
  // On a phone the first step shows and the others wait behind one button. Copy always takes them all.
  const rest = steps.length - 1,
    body = `<ol>${steps.map((x, i) => `<li${i ? ' class="bx-later" tabindex="-1"' : ""}>${rest ? `<p>${esc(x.say)}</p>` : ""}<pre>${esc(x.sql)}</pre></li>`).join("")}</ol>${rest ? `<button class="bx-rest" type="button">Show the other ${plural(rest, "step")}</button>` : ""}<p class="bx-cap">An example made from your SQL. ${foot}</p>`;
  const first = maybe
    ? `<p class="bx-unless">${md(maybe.unless)} In that case ${s.findings.some((f) => f.id === "LINT-001") ? "keep your line and give it a <code>lock_timeout</code>" : "your line is fine as it is"}.</p>`
    : "";
  return folded
    ? `<details class="bx-safe"><summary><h3>${name}</h3></summary>${first}${body}${copy}</details>`
    : `<div class="bx-safe">${first}<div class="bx-safe-head"><h3>${name}</h3>${copy}</div>${body}</div>`;
}
function statement(s, i, firstFix, solo) {
  const plain = !s.unread && !s.locks.length && !s.findings.length && !s.notes.length; // nothing to see, so it takes less room
  let h = `<div class="bx-st${plain ? " bx-calm" : ""}${solo ? " bx-solo" : ""}"><span class="bx-ln" title="Statement ${i + 1}, on line ${s.line}">${i + 1}</span><div><pre>${esc(s.sql.length > 1400 ? s.sql.slice(0, 1400) + " ..." : s.sql)}</pre>`;
  if (s.unread)
    return h + `<div class="bx-n unsure"><span class="bx-tag quiet">not read</span>${md(s.unread)}</div></div></div>`;
  for (const l of s.locks)
    h += `<div class="bx-lock">${meter(l.mode, momentary(s))}<b>${MODES[l.mode]}</b><span>on ${target(l.on)}</span><span class="bx-eff">${effect(l.mode) && momentary(s) ? BRIEF[effect(l.mode)] : WAIT[effect(l.mode)]}${effect(l.mode) && s.until ? ` until statement ${s.until} is done` : ""}</span></div>`;
  if (!s.locks.length)
    h += `<div class="bx-idle">${s.creates ? `Creates <code>${esc(s.creates)}</code>. Nothing else is using it yet.` : s.fresh ? `<code>${esc(s.fresh)}</code> is created above, so nothing else is using it yet.` : md(s.idle || "")}</div>`;
  const safe = safer(s, i !== firstFix);
  h += s.findings.map((f) => finding(f, !!safe)).join("");
  for (const n of s.notes)
    h += `<p class="bx-n ${n.level}">${n.level === "red" ? `<span class="bx-tag">warning</span>` : n.level === "unsure" ? `<span class="bx-tag quiet">check</span>` : ""}${md(n.text)}</p>`;
  if (access(s.sql))
    h += `<p class="bx-n unsure"><span class="bx-tag quiet">not checked</span>This box looks at locks. It does not look at who may see or change your data.</p>`;
  return h + safe + "</div></div>";
}

const bars = (n = 3) =>
  `<div class="bx-durs">${RUN.locks
    .slice(0, n)
    .map(
      ([t, v]) =>
        `<div class="bx-dur"><code>${t}</code><b>at least ${v}s</b><i style="width:${(v / 9.5) * 100}%"></i></div>`,
    )
    .join("")}</div>`;
const yours = () =>
  `<div class="bx-yours"><h3>Run yours on a copy. It is free.</h3><p>On your own machine and in your CI, with no account.</p><a class="bx-btn bx-btn-main" data-send href="mailto:">Send the command to yourself</a><pre class="bx-get">curl -fsSL <wbr>https://antifailure.dev/<wbr>install.sh | sh</pre><button class="bx-btn bx-btn-main" type="button" data-copy="${esc(INSTALL)}"><span data-label>Copy install command</span></button><button class="bx-btn bx-agent" type="button" data-copy="${esc(AGENT_PROMPT)}"><span data-label>Copy prompt for a coding agent</span></button><p class="bx-fine"><span class="bx-touch">Share or email it, then run it on your computer. </span><span class="bx-desk">The prompt tells your agent to install it and test this branch. </span>The installer checks its checksum and never uses sudo. <a class="bx-link" href="${SCRIPT}">Read the script</a></p></div>`;
function beside(r) {
  const all = r.statements.length > r.unread,
    waits = r.statements.some((s) => s.top >= 5 && !momentary(s));
  if (r.statements.some((s) => isSample(s.sql)))
    return `<aside class="bx-gap"><h3>On a copy, it held for at least 9.5 seconds</h3><p>A recorded run on our demo app, with about 6 million orders. The line had passed every test on 5.</p>${bars()}<p>The limit is 2 seconds, so the check failed before the merge.</p>${yours()}</aside>`;
  if (!all && r.statements.some((s) => /MySQL/.test(s.unread)))
    return `<aside class="bx-gap"><h3>Antifailure is for Postgres</h3><p>It does not test MySQL or MongoDB changes. If you also use Postgres, paste a Postgres change or try an example.</p></aside>`;
  const title = !all
    ? "This page only reads SQL. A copy runs it."
    : r.statements.some(refuses)
      ? "On a copy, it fails before the merge"
      : waits
        ? "How long? Only a copy can say"
        : "Does the app still work? Only a copy can say";
  return `<aside class="bx-gap"><h3>${title}</h3><p>Antifailure runs your change on a copy of your real database with made-up names. It times every lock, then agents use your app.</p><div class="bx-eg"><p>A different line, timed on our demo app:</p><code>${esc(RUN.sql)}</code>${bars(1)}<p>It has about 6 million orders. The limit is 2 seconds, so the check failed.</p></div>${yours()}</aside>`;
}

/* ---------- the box itself ---------- */
const plainText = (h) => {
  const d = document.createElement("div");
  d.innerHTML = h;
  return d.textContent.replace(/\s+/g, " ").trim();
};
function verdict(sql) {
  const r = read(sql);
  if (!r.statements.length)
    return {
      headline: sql.trim() ? "There are only comments in the box." : "The box is empty.",
      detail: "",
      top: 0,
      bad: 0,
      sample: false,
      tables: [],
      statements: [],
    };
  const [h, sub] = headline(r);
  return {
    headline: plainText(h),
    detail: plainText(sub || ""),
    top: worst(r),
    blocks: worst(r) >= 8 ? "reads and writes" : worst(r) >= 5 ? "writes" : "nothing",
    bad: r.findings + r.warnings,
    sample: r.statements.some((s) => isSample(s.sql)),
    tables: [...new Set(r.statements.flatMap((s) => s.locks.map((l) => l.on)))],
    statements: r.statements.map((s) => ({
      sql: s.sql,
      top: s.top,
      mode: MODES[s.top] || "",
      findings: s.findings.map((f) => f.title),
    })),
  };
}
let seq = 0;
function mount(el, signal, o = {}) {
  calm = matchMedia("(prefers-reduced-motion: reduce)");
  narrow = matchMedia("(max-width: 860px)");
  const id = `bx-sql-${++seq}`,
    d = el.dataset,
    opt = {
      label: d.label || "Paste yours, or edit this one",
      sql: d.sql || RUN.sql,
      side: d.side !== "no",
      scroll: d.scroll !== "no",
      ...o,
    };
  el.classList.add("bx");
  el.innerHTML = `<form class="bx-form"><label class="bx-label" for="${id}">${esc(opt.label)}</label><textarea class="bx-sql" id="${id}" spellcheck="false" autocapitalize="off" autocomplete="off" placeholder="Paste a Postgres database change">${esc(opt.sql)}</textarea><div class="bx-bar"><div class="bx-pick"><button type="button" aria-haspopup="menu" aria-expanded="false">More examples <svg width="9" height="6" viewBox="0 0 9 6" fill="none" stroke="currentColor" aria-hidden="true"><path d="m.5.8 4 4 4-4"/></svg></button><div class="bx-menu" role="menu" aria-label="Sample migrations" hidden></div></div><span class="bx-sent">Read in your browser. Nothing is sent.</span><button class="bx-go" type="submit"><span>Check it</span><svg width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" aria-hidden="true"><path d="M1 8h14M9 2l6 6-6 6"/></svg></button></div></form><p class="bx-say" role="status"></p><div class="bx-answer" hidden></div>`;
  const form = $(".bx-form", el),
    ta = $(".bx-sql", el),
    out = $(".bx-answer", el),
    say = $(".bx-say", el),
    btn = $(".bx-pick > button", el),
    menu = $(".bx-menu", el),
    first = ta.value;
  let tall = 336,
    later = 0,
    touched = false;
  const fit = () => {
    ta.style.height = "auto";
    ta.style.height = Math.min(ta.scrollHeight, tall) + "px";
    ta.style.overflowY = ta.scrollHeight > tall ? "auto" : "hidden";
  };
  const fire = (name, detail) => el.dispatchEvent(new CustomEvent(name, { bubbles: true, detail }));
  function answer(src, quiet) {
    if (src.length > LONGEST) {
      out.hidden = false;
      const t = "That is too long for this box.";
      say.textContent = t;
      out.innerHTML = `<div class="bx-found"><div class="bx-found-head"><p class="bx-big">${t}</p><p>It reads up to ${LONGEST.toLocaleString("en-US")} characters. Paste one change at a time.</p></div></div>`;
      return false;
    }
    const r = read(src),
      cap = 40;
    out.hidden = false;
    if (!quiet) {
      out.classList.remove("bx-open");
      void out.offsetWidth;
      out.classList.add("bx-open");
    }
    if (!r.statements.length) {
      const t = src.trim() ? "There are only comments in the box." : "The box is empty.";
      say.textContent = t;
      out.innerHTML = `<div class="bx-found"><div class="bx-found-head"><p class="bx-big">${t}</p><p>Paste a Postgres database change, or try an example.</p></div></div>`;
      fire("box:answer", verdict(src));
      return false;
    }
    const [h, sub] = headline(r),
      fixes = r.statements.map((s) => rewrite(s)),
      bigger = fixes.findIndex((x) => x && !x[0].timeout),
      firstFix = bigger < 0 ? fixes.findIndex(Boolean) : bigger;
    out.innerHTML = `<div class="bx-found"><div class="bx-found-head"><h2>${h}</h2>${sub ? `<p>${sub}</p>` : ""}</div>${r.statements
      .slice(0, cap)
      .map((s, i) => statement(s, i, firstFix, r.statements.length === 1))
      .join(
        "",
      )}${r.statements.length > cap ? `<button class="bx-more" type="button">Show the other ${r.statements.length - cap}</button>` : ""}${r.statements.length > r.unread ? `<p class="bx-rules">Checked against 17 rules. This box cannot see your rows, views, column types or access rules. <a class="bx-link" href="${RULES}">See the rules</a></p>` : ""}</div>${opt.side ? beside(r) : ""}`;
    out.classList.toggle("bx-one", !opt.side);
    $$("pre", out).forEach((p) => {
      if (p.scrollHeight > p.clientHeight + 1 || p.scrollWidth > p.clientWidth + 1) p.tabIndex = 0;
    });
    $$("a[data-send]", out).forEach((a) => {
      a.href = MAILTO;
    });
    const line = $(".bx-found-head", out).textContent.replace(/\s+/g, " ").trim();
    if (say.textContent !== line) say.textContent = line;
    const more = $(".bx-more", out);
    if (more)
      more.onclick = () => {
        more.insertAdjacentHTML(
          "beforebegin",
          r.statements
            .slice(cap)
            .map((s, i) => statement(s, i + cap, firstFix))
            .join(""),
        );
        more.remove();
      };
    fire("box:answer", verdict(src));
    return true;
  }
  const run = (sql) => {
    if (typeof sql === "string") ta.value = sql;
    clearTimeout(later);
    const ok = answer(ta.value);
    el.classList.toggle("bx-has", ok);
    tall = ok ? (narrow.matches ? 120 : 144) : 336;
    fit();
    if (!ok) return ta.focus({ preventScroll: true });
    ta.scrollTop = 0;
    if (matchMedia("(pointer: coarse)").matches) ta.blur();
    if (!opt.scroll) return;
    const r = form.getBoundingClientRect(),
      a = out.getBoundingClientRect();
    if (a.top > innerHeight * 0.55 || r.top < 0) {
      const top = scrollY + r.top - (opt.offset ?? 92);
      scrollTo({ top, behavior: calm.matches ? "auto" : "smooth" });
    }
  };
  form.addEventListener("submit", (e) => {
    e.preventDefault();
    run();
  });
  out.addEventListener("click", async (e) => {
    const b = e.target.closest("[data-copy]");
    if (!b) return;
    try {
      await navigator.clipboard.writeText(b.dataset.copy);
    } catch {
      return;
    } // the text stays selectable above the button
    const l = $("[data-label]", b);
    if (!l || b.dataset.copied) return;
    const was = l.textContent;
    l.textContent = "Copied";
    b.dataset.copied = "true";
    setTimeout(() => {
      l.textContent = was;
      delete b.dataset.copied;
    }, 1800);
  });
  out.addEventListener("click", (e) => {
    const b = e.target.closest(".bx-rest");
    if (!b) return;
    const list = b.previousElementSibling;
    list.classList.add("bx-all");
    b.remove();
    $(".bx-later", list).focus({ preventScroll: true });
  });
  ta.addEventListener("input", (e) => {
    fire("box:edit", { sql: ta.value });
    if (e.inputType === "insertFromPaste") return run();
    if (el.classList.contains("bx-has")) {
      tall = narrow.matches ? 192 : 240;
      clearTimeout(later);
      later = setTimeout(() => answer(ta.value, true), 260);
    } else tall = 336;
    fit();
  });
  ta.addEventListener("focus", () => {
    if (!touched && ta.value === first) setTimeout(() => ta.select());
    touched = true;
  });
  ta.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && !e.isComposing && (e.metaKey || e.ctrlKey)) {
      e.preventDefault();
      run();
    }
  });
  menu.innerHTML = SAMPLES.map(
    ([t], i) => `<button type="button" role="menuitem" tabindex="-1" data-i="${i}">${esc(t)}</button>`,
  ).join("");
  const items = $$("[role=menuitem]", menu),
    open = (on, at = 0) => {
      menu.hidden = !on;
      btn.setAttribute("aria-expanded", on);
      if (on) items[at].focus({ preventScroll: true });
    };
  btn.addEventListener("click", () => open(menu.hidden));
  btn.addEventListener("keydown", (e) => {
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      open(true, e.key === "ArrowUp" ? items.length - 1 : 0);
    }
  });
  menu.addEventListener("keydown", (e) => {
    const i = items.indexOf(document.activeElement),
      to = {
        ArrowDown: (i + 1) % items.length,
        ArrowUp: (i - 1 + items.length) % items.length,
        Home: 0,
        End: items.length - 1,
      }[e.key];
    if (to !== undefined) {
      e.preventDefault();
      items[to].focus();
    } else if (e.key === "Escape") {
      open(false);
      btn.focus();
    } else if (e.key === "Tab") open(false);
  });
  menu.addEventListener("click", (e) => {
    const b = e.target.closest("[data-i]");
    if (!b) return;
    open(false);
    btn.focus({ preventScroll: true });
    run(SAMPLES[b.dataset.i][1]);
  });
  document.addEventListener(
    "click",
    (e) => {
      if (!menu.hidden && !e.target.closest(".bx-pick")) open(false);
    },
    { signal },
  );
  document.fonts.ready.then(fit);
  addEventListener("resize", fit, { signal });
  fit();
  return { el, run, textarea: ta };
}

export { mount, verdict };

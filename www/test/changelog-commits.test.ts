import test from "node:test";
import assert from "node:assert/strict";
import { groupByDay, parseCommitMessage, type Entry, type Span } from "../lib/changelog";
import {
  chipIdentifiers,
  endHeadline,
  isProcessSentence,
  splitLongParagraph,
  splitSentences,
  withoutProcessSentences,
} from "../lib/changelogText";
import { commitIsPublishable, isUserVisiblePath } from "../lib/changelogSurface";

/** Every span kind in a tree, depth first. */
function kinds(spans: Span[]): string[] {
  return spans.flatMap((span) =>
    span.kind === "strong" || span.kind === "em" ? [span.kind, ...kinds(span.spans)] : [span.kind],
  );
}

/** Every link in a tree. */
function links(spans: Span[]): Extract<Span, { kind: "link" }>[] {
  return spans.flatMap((span) => {
    if (span.kind === "link") return [span];
    if (span.kind === "strong" || span.kind === "em") return links(span.spans);
    return [];
  });
}

/** The words of a tree with its markup taken off. */
function words(spans: Span[]): string {
  return spans
    .map((span) => (span.kind === "strong" || span.kind === "em" ? words(span.spans) : span.text))
    .join("");
}

/** The spans of the one paragraph a body is expected to produce. */
function paragraph(body: string): Span[] {
  const { blocks } = parseCommitMessage("Subject line", body);
  assert.equal(blocks.length, 1);
  const [block] = blocks;
  if (block.kind !== "p") throw new Error("expected a paragraph");
  return block.spans;
}

test("parseCommitMessage: subject only yields the headline and no blocks", () => {
  const { headline, blocks } = parseCommitMessage("Add the sign-in route", "");
  assert.equal(blocks.length, 0);
  assert.deepEqual(headline, [{ kind: "text", text: "Add the sign-in route." }]);
});

test("parseCommitMessage: subject plus paragraphs", () => {
  const { headline, blocks } = parseCommitMessage(
    "Add the sign-in route",
    "First paragraph.\n\nSecond paragraph.",
  );
  assert.deepEqual(headline, [{ kind: "text", text: "Add the sign-in route." }]);
  assert.equal(blocks.length, 2);
  assert.equal(blocks[0].kind, "p");
  assert.deepEqual(blocks[0].spans, [{ kind: "text", text: "First paragraph." }]);
  assert.equal(blocks[1].kind, "p");
  assert.deepEqual(blocks[1].spans, [{ kind: "text", text: "Second paragraph." }]);
});

test("parseCommitMessage: a bullet-list paragraph becomes a ul with items", () => {
  const { blocks } = parseCommitMessage("Add the sign-in route", "- one\n- two");
  assert.equal(blocks.length, 1);
  assert.equal(blocks[0].kind, "ul");
  assert.deepEqual(blocks[0].items, [
    [{ kind: "text", text: "one" }],
    [{ kind: "text", text: "two" }],
  ]);
});

test("parseCommitMessage: the final trailer block is removed and the prose above kept", () => {
  const { blocks } = parseCommitMessage(
    "Add the sign-in route",
    "The body.\n\nSigned-off-by: Vir Sanghavi\nCo-Authored-By: someone <some@example.com>\nReviewed-by: Vir\nChangelog-None: true\nOther: kept",
  );
  assert.deepEqual(blocks, [{ kind: "p", spans: [{ kind: "text", text: "The body." }] }]);
});

test("parseCommitMessage: an unknown trailer is dropped, a Fixes line too", () => {
  const { blocks } = parseCommitMessage(
    "Fix the export",
    "The export now keeps the header row.\n\nReported-by: Ada <ada@example.com>\nFixes: #12",
  );
  assert.deepEqual(blocks, [
    { kind: "p", spans: [{ kind: "text", text: "The export now keeps the header row." }] },
  ]);
});

test("parseCommitMessage: a trailer with a wrapped continuation line is dropped", () => {
  const { blocks } = parseCommitMessage(
    "Fix the export",
    "The export keeps the header row.\n\nReported-by: Ada\n  for the bug report",
  );
  assert.deepEqual(blocks, [
    { kind: "p", spans: [{ kind: "text", text: "The export keeps the header row." }] },
  ]);
});

test("parseCommitMessage: trailer-shaped lines at the very end are stripped without a blank line", () => {
  const { blocks } = parseCommitMessage("Fix the export", "The export keeps the header row.\nFixes: #12");
  assert.deepEqual(blocks, [
    { kind: "p", spans: [{ kind: "text", text: "The export keeps the header row." }] },
  ]);
});

test("parseCommitMessage: a trailer-looking paragraph in the middle of the body is kept", () => {
  const { blocks } = parseCommitMessage(
    "Fix the export",
    "Before the note.\n\nReported-by: Ada\n\nAfter the note.",
  );
  assert.deepEqual(blocks, [
    { kind: "p", spans: [{ kind: "text", text: "Before the note." }] },
    { kind: "p", spans: [{ kind: "text", text: "Reported-by: Ada" }] },
    { kind: "p", spans: [{ kind: "text", text: "After the note." }] },
  ]);
});

test("parseCommitMessage: an indented block with no trailer in it is kept", () => {
  const { blocks } = parseCommitMessage("Fix the export", "The export keeps the header row.\n\n  indented detail");
  assert.equal(blocks.length, 2);
  assert.deepEqual(blocks[1], { kind: "p", spans: [{ kind: "text", text: "  indented detail" }] });
});

test("parseCommitMessage: inline code in subject becomes a code span", () => {
  const { headline } = parseCommitMessage("Fix the `widget` bug", "");
  assert.deepEqual(headline, [
    { kind: "text", text: "Fix the " },
    { kind: "code", text: "widget" },
    { kind: "text", text: " bug." },
  ]);
});

test("parseCommitMessage: empty or whitespace-only body gives no blocks", () => {
  const { blocks } = parseCommitMessage("Add the sign-in route", "\n\n   ");
  assert.equal(blocks.length, 0);
});

test("parseCommitMessage: an email address is removed from the body", () => {
  assert.deepEqual(paragraph("Thanks to Ada <ada@example.com> for it"), [
    { kind: "text", text: "Thanks to Ada for it" },
  ]);
  assert.deepEqual(paragraph("Mail ada@example.com now"), [{ kind: "text", text: "Mail now" }]);
});

test("parseCommitMessage: an email address is removed from the headline", () => {
  const { headline } = parseCommitMessage("Thanks to Ada <ada@example.com> for the fix", "");
  assert.deepEqual(headline, [{ kind: "text", text: "Thanks to Ada for the fix." }]);
});

const HOSTILE_LINKS = [
  "[x](javascript:alert(1))",
  "[x](JaVaScRiPt:alert(1))",
  "[x](data:text/html,<script>alert(1)</script>)",
  "[x](//evil.example/a)",
  "[x]( javascript:alert(1))",
  "[x](\tjavascript:alert(1))",
  "[x](java\tscript:alert(1))",
  "[x](vbscript:msgbox(1))",
  "[x](file:///etc/passwd)",
  "[x](/\\evil.example)",
  "[x](ftp://example.com/a)",
  "[x](docs/relative)",
];

for (const hostile of HOSTILE_LINKS) {
  test(`hostile link is never rendered as a link: ${hostile}`, () => {
    const spans = paragraph(`Read ${hostile} for more`);
    assert.deepEqual(links(spans), []);
    assert.ok(words(spans).includes("x"), "the link text survives as plain text");
  });
}

test("a safe https link is kept as a link", () => {
  const spans = paragraph("See [the docs](https://example.com/docs/a) for more");
  assert.deepEqual(links(spans), [{ kind: "link", text: "the docs", href: "https://example.com/docs/a" }]);
});

test("a same-site absolute path link is kept", () => {
  const spans = paragraph("See [the page](/docs/x) for more");
  assert.deepEqual(links(spans), [{ kind: "link", text: "the page", href: "/docs/x" }]);
});

test("a safe link inside bold is kept, and an unsafe one inside bold is text", () => {
  const spans = paragraph("**[ok](https://example.com) and [no](javascript:alert(1))**");
  assert.deepEqual(links(spans), [{ kind: "link", text: "ok", href: "https://example.com" }]);
  assert.ok(words(spans).includes("no"));
});

test("a subject link is sanitized too", () => {
  const { headline } = parseCommitMessage("Fix [x](javascript:alert(1)) handling", "");
  assert.deepEqual(links(headline), []);
});

const HTML_TEXT = ["<script>alert(1)</script>", "<img src=x onerror=1>"];
for (const markup of HTML_TEXT) {
  test(`HTML in a commit message stays text: ${markup}`, () => {
    const spans = paragraph(`Handles ${markup} safely`);
    for (const kind of kinds(spans)) {
      assert.ok(["text", "code", "strong", "em", "link"].includes(kind), `unexpected kind ${kind}`);
    }
    assert.deepEqual(links(spans), []);
    assert.ok(words(spans).includes(markup));
  });
}

test("an unclosed backtick stays text", () => {
  const spans = paragraph("Use the `flag here");
  assert.deepEqual(spans, [{ kind: "text", text: "Use the `flag here" }]);
});

test("isUserVisiblePath: the classifier's decisions", () => {
  const cases: [string, boolean][] = [
    ["engine/internal/cli/ci.go", true],
    ["www/app/changelog/page.tsx", true],
    [".github/workflows/ci.yml", false],
    ["docs/src/content/docs/a.md", false],
    ["tools/changecheck/x.go", false],
    ["engine/internal/foo_test.go", false],
    ["engine/internal/x/testdata/a.json", false],
    ["www/package.json", false],
    ["engine/internal/docs/pages.gen.go", false],
    ["install.sh", true],
    ["infra/main.tf", false],
  ];
  for (const [path, visible] of cases) {
    assert.equal(isUserVisiblePath(path), visible, path);
  }
});

test("isUserVisiblePath: exact surfaces, leading ./, and excluded names", () => {
  assert.equal(isUserVisiblePath("install.ps1"), true);
  assert.equal(isUserVisiblePath("action.yml"), true);
  assert.equal(isUserVisiblePath("./engine/internal/cli/ci.go"), true);
  assert.equal(isUserVisiblePath("engine/web/x.spec.ts"), false);
  assert.equal(isUserVisiblePath("web/src/a.test.tsx"), false);
  assert.equal(isUserVisiblePath("web/scripts/build.ts"), false);
  assert.equal(isUserVisiblePath("sdk/go.sum"), false);
  assert.equal(isUserVisiblePath("deploy/docker/Dockerfile"), true);
  assert.equal(isUserVisiblePath("deploy/other/Dockerfile"), false);
  assert.equal(isUserVisiblePath("README.md"), false);
});

test("commitIsPublishable: one visible file is enough", () => {
  assert.equal(commitIsPublishable(["docs/a.md", "engine/internal/cli/ci.go"]), true);
  assert.equal(commitIsPublishable(["docs/a.md", ".github/workflows/ci.yml"]), false);
  assert.equal(commitIsPublishable([]), false);
});

/* -------------------------------------------------------------------------
 * Shared helpers and real commit text for the tests below
 * ---------------------------------------------------------------------- */

/** The code spans of a tree, depth first. */
function codeTexts(spans: Span[]): string[] {
  return spans.flatMap((span) => {
    if (span.kind === "code") return [span.text];
    if (span.kind === "strong" || span.kind === "em") return codeTexts(span.spans);
    return [];
  });
}

/** The identifiers chipped in one plain string. */
function chips(text: string): string[] {
  return codeTexts(chipIdentifiers([{ kind: "text", text }]));
}

/** Chipping never adds or loses a character. */
function chipsKeepText(text: string): void {
  assert.equal(words(chipIdentifiers([{ kind: "text", text }])), text);
}

const A0F_P1 =
  "The audit found the promise in the docs was not kept: run() awaited one workflow at a time, and the engine never sent independent to the runner at all (workflowDoc had no such field). Now the engine sends independent and --concurrency, and the runner schedules: a run of consecutive independent workflows is one parallel segment, every other workflow is its own serial segment in declared order, at most min(4, cpus) at once (job concurrency, then AF_CONCURRENCY, capped at 16; a bad value is refused naming where it came from). Two workflows that name the same persona never overlap, because sign in codes are routed by the persona's address. Results come back in declared order. Per workflow state (attempts, usage meter, observation, session) is created inside runOne; the module level session seam is replaced by job.open. Evidence file names carry the diversity assignment, which fixes agents of one workflow overwriting each other's screenshot and trace. A cassette coalesces identical in flight prompts so concurrent recording cannot file two answers under one key (the waiter reports zero usage). Egress attribution by time window already attributes a decision inside overlapping windows to every workflow holding it, which fails safe; comment fixed and two tests added.";

const A0F_P2 =
  "Written by Haiku (OpenCode on NVIDIA returned 429); reviewed by hand, cassette waiter usage fixed by hand (one line, plus its assertion). Mutation checks on the scheduler, locks, limit, ordering, artifact name and cassette coalescing each went red.";

const A0F_TRAILER =
  "Signed-off-by: Vir Sanghavi <67278851+VirSanghavi@users.noreply.github.com>";

const TEN_SENTENCES = [
  "The loader reads each fragment once at build time and keeps the parsed result.",
  "Every commit after the cutoff is read from git history in the same pass.",
  "Entries are grouped by category and sorted newest first inside each group.",
  "A release with no public entries says why it is empty in plain words.",
  "Dates come from the first parent of the merge that landed each change.",
  "Shallow clones are refused in CI so that no entry lands under a false date.",
  "Links are kept only when they point to https, http or this same site.",
  "Email addresses are removed from the headline and from the body alike.",
  "Trailer lines such as sign-offs and review notes never reach the page.",
  "The page renders from the parsed tree, so no markup is ever trusted as HTML.",
];

/* -------------------------------------------------------------------------
 * splitSentences
 * ---------------------------------------------------------------------- */

test("splitSentences: splits on a full stop followed by a capital", () => {
  assert.deepEqual(splitSentences("Add it. Then test it."), ["Add it.", "Then test it."]);
});

test("splitSentences: e.g. followed by a capital does not split", () => {
  assert.deepEqual(splitSentences("Use tools, e.g. Claude Code and Cursor. Then stop."), [
    "Use tools, e.g. Claude Code and Cursor.",
    "Then stop.",
  ]);
});

test("splitSentences: a version number does not split", () => {
  assert.deepEqual(splitSentences("Ships 1.0.5 Now works. Done."), ["Ships 1.0.5 Now works.", "Done."]);
});

test("splitSentences: a full stop inside a code span does not split", () => {
  assert.deepEqual(splitSentences("Run `a. B` now. Then stop."), ["Run `a. B` now.", "Then stop."]);
});

test("splitSentences: two code spans in one sentence are both restored", () => {
  assert.deepEqual(splitSentences("Set `AF_A` and `AF_B` first. Go."), [
    "Set `AF_A` and `AF_B` first.",
    "Go.",
  ]);
});

test("splitSentences: a code span holding $& and $1 is restored as written", () => {
  assert.deepEqual(splitSentences("Use `$&` and `$1` here. Done."), ["Use `$&` and `$1` here.", "Done."]);
});

test("splitSentences: a sentence that starts with a code span still splits before it", () => {
  assert.deepEqual(splitSentences("Run it. `af up` runs now."), ["Run it.", "`af up` runs now."]);
});

test("splitSentences: joined with one space it equals the whitespace-normalized input", () => {
  assert.deepEqual(splitSentences("One.  Two?\nThree!"), ["One.", "Two?", "Three!"]);
  assert.equal(splitSentences("One.  Two?\nThree!").join(" "), "One. Two? Three!");
  assert.deepEqual(splitSentences("   "), []);
});

/* -------------------------------------------------------------------------
 * Process sentences
 * ---------------------------------------------------------------------- */

test("isProcessSentence: unconditional authorship patterns always match", () => {
  for (const s of [
    "Written by Ada for the release.",
    "Typed by the build agent.",
    "Reviewed by the maintainer.",
    "Verified by a second run.",
    "Authored by a contractor.",
    "The notes were hand-typed.",
    "The notes were hand typed.",
  ]) {
    assert.equal(isProcessSentence(s), true, s);
  }
});

test("isProcessSentence: unconditional tooling and test-tally patterns always match", () => {
  for (const s of [
    "Mutation checks on the parser went red.",
    "Each mutation-checked path went red.",
    "A subagent wrote the test.",
    "Run it through OpenCode first.",
    "Routed through Nemotron for the draft.",
    "Passes on the build box.",
    "Suite 2695 passed.",
    "Suite of 2695 tests passed.",
    "2695 passed.",
    "2695 tests passed.",
  ]) {
    assert.equal(isProcessSentence(s), true, s);
  }
});

test("isProcessSentence: by hand is process only with a verb of work done that way", () => {
  assert.equal(isProcessSentence("Lookup rewritten by hand after two failed rounds."), true);
  assert.equal(isProcessSentence("reviewed by hand, one line fixed by hand"), true);
  assert.equal(isProcessSentence("You can edit the file by hand."), false);
});

test("isProcessSentence: 429 and rate limit are process only next to a tool or a cue", () => {
  assert.equal(isProcessSentence("OpenCode on NVIDIA returned 429."), true);
  assert.equal(isProcessSentence("Haiku returned 429 on the second try."), true);
  assert.equal(isProcessSentence("The mock returns 429 after the limit."), false);
  assert.equal(isProcessSentence("Rate limiting is per sandbox."), false);
});

test("isProcessSentence: vendor names need a process cue", () => {
  assert.equal(isProcessSentence("Sonnet wrote the migration."), true);
  assert.equal(isProcessSentence("Opus reviewed the diff."), true);
  assert.equal(isProcessSentence("NVIDIA endpoint is slow."), true);
  assert.equal(isProcessSentence("Sonnet is the default model."), false);
  assert.equal(isProcessSentence("Claude Code reads CLAUDE.md on start."), false);
  assert.equal(isProcessSentence("af init writes a CLAUDE.md that Claude Code reads."), false);
});

test("isProcessSentence: product sentences that look close stay", () => {
  for (const s of [
    "The export now keeps the header row.",
    "Two tests added.",
    "Test only.",
    "Evidence file names carry the diversity assignment, which fixes agents of one workflow overwriting each other's screenshot and trace.",
  ]) {
    assert.equal(isProcessSentence(s), false, s);
  }
});

test("withoutProcessSentences: real example 1 keeps nothing", () => {
  assert.equal(
    withoutProcessSentences(
      "Written by Haiku (OpenCode on NVIDIA returned 429); reviewed by hand, cassette waiter usage fixed by hand (one line, plus its assertion). Mutation checks on the scheduler, locks, limit, ordering, artifact name and cassette coalescing each went red.",
    ),
    "",
  );
});

test("withoutProcessSentences: real example 2 keeps nothing", () => {
  assert.equal(
    withoutProcessSentences(
      "Code written by OpenCode (finding 3) and Haiku (findings 1, 2, N9-3), verified and mutation-checked by hand; gendrift strict, lint, vet and the touched packages pass on the build box.",
    ),
    "",
  );
});

test("withoutProcessSentences: real example 3 keeps nothing, both sentences", () => {
  assert.equal(withoutProcessSentences("Tests rewritten to the real shape by OpenCode; suite 2695 passed."), "");
  assert.equal(withoutProcessSentences("Lookup rewritten by hand after two failed rounds."), "");
});

test("withoutProcessSentences: real example 4 keeps nothing", () => {
  assert.equal(
    withoutProcessSentences(
      "Written by Haiku (OpenCode on NVIDIA returned 429), reviewed with three mutations (no redaction, no visited cap, no request cap, no dedupe) each red.",
    ),
    "",
  );
});

test("withoutProcessSentences: real example 5 keeps every product sentence", () => {
  const product = [
    "The export now keeps the header row.",
    "af init writes a CLAUDE.md that Claude Code reads.",
    "Two tests added.",
    "Test only.",
    "Evidence file names carry the diversity assignment, which fixes agents of one workflow overwriting each other's screenshot and trace.",
  ];
  assert.equal(withoutProcessSentences(product.join(" ")), product.join(" "));
});

test("withoutProcessSentences: drops only the process sentence in a mixed paragraph", () => {
  assert.equal(
    withoutProcessSentences("The export now keeps the header row. Written by Haiku, reviewed by hand."),
    "The export now keeps the header row.",
  );
});

test("the real a0f23680 body: every product sentence survives, both process paragraphs go", () => {
  const body = `${A0F_P1}\n\n${A0F_P2}\n\n${A0F_TRAILER}`;
  const { headline, blocks } = parseCommitMessage("Run independent workflows in parallel", body);

  assert.deepEqual(headline, [{ kind: "text", text: "Run independent workflows in parallel." }]);
  assert.ok(blocks.every((block) => block.kind === "p"));

  // Three paragraphs of 3, 3 and 2 whole sentences, joined back into the product text.
  const paragraphs = blocks.map((block) => (block.kind === "p" ? words(block.spans) : ""));
  assert.deepEqual(
    paragraphs.map((text) => splitSentences(text).length),
    [3, 3, 2],
  );
  assert.equal(paragraphs.join(" "), A0F_P1);

  const everything = JSON.stringify(blocks);
  for (const banned of ["Haiku", "OpenCode", "NVIDIA", "build box", "Mutation", "Signed-off-by", "Vir Sanghavi"]) {
    assert.ok(!everything.includes(banned), `${banned} must not reach the page`);
  }

  // The identifiers become code, and nothing else does.
  const code = blocks.flatMap((block) => (block.kind === "p" ? codeTexts(block.spans) : []));
  assert.deepEqual(code, ["--concurrency", "AF_CONCURRENCY", "job.open"]);
});

test("a ul item that is a process sentence is dropped, and an empty list is skipped", () => {
  const { blocks } = parseCommitMessage(
    "Fix the export header",
    "- The export keeps the header row.\n- Written by Haiku, reviewed by hand.",
  );
  assert.deepEqual(blocks, [
    { kind: "ul", items: [[{ kind: "text", text: "The export keeps the header row." }]] },
  ]);

  const onlyProcess = parseCommitMessage("Fix the export header", "- Written by Haiku, reviewed by hand.");
  assert.equal(onlyProcess.blocks.length, 0);
});

/* -------------------------------------------------------------------------
 * splitLongParagraph
 * ---------------------------------------------------------------------- */

function groupSizes(text: string, max: number): number[] {
  return splitLongParagraph(text, max).map((paragraph) => splitSentences(paragraph).length);
}

test("splitLongParagraph: a short paragraph is returned whole", () => {
  assert.deepEqual(splitLongParagraph("Short one."), ["Short one."]);
});

test("splitLongParagraph: 7 sentences group as 3, 2, 2", () => {
  assert.deepEqual(groupSizes(TEN_SENTENCES.slice(0, 7).join(" "), 10), [3, 2, 2]);
});

test("splitLongParagraph: 10 sentences group as 3, 3, 2, 2 and rejoin to the original", () => {
  const text = TEN_SENTENCES.join(" ");
  const paragraphs = splitLongParagraph(text);
  assert.deepEqual(
    paragraphs.map((paragraph) => splitSentences(paragraph).length),
    [3, 3, 2, 2],
  );
  assert.deepEqual(paragraphs.map((paragraph) => splitSentences(paragraph)).flat(), TEN_SENTENCES);
  assert.equal(paragraphs.join(" "), text);
});

test("splitLongParagraph: 2 sentences stay 2, 3 stay 3 even over the limit", () => {
  assert.deepEqual(groupSizes(TEN_SENTENCES.slice(0, 2).join(" "), 10), [2]);
  assert.deepEqual(groupSizes(TEN_SENTENCES.slice(0, 3).join(" "), 10), [3]);
});

test("splitLongParagraph: a single long sentence is never cut", () => {
  const sentence = `${"word ".repeat(80).trim()}.`;
  assert.deepEqual(splitLongParagraph(sentence), [sentence]);
});

test("splitLongParagraph: the real a0f23680 paragraph groups as 3, 3, 2", () => {
  assert.deepEqual(groupSizes(A0F_P1, 320), [3, 3, 2]);
});

/* -------------------------------------------------------------------------
 * chipIdentifiers
 * ---------------------------------------------------------------------- */

test("chip: an af command chips only the command, not the words after it", () => {
  assert.deepEqual(chips("af up removes the environment."), ["af up"]);
  assert.deepEqual(chips("af init drafts the file."), ["af init"]);
  assert.deepEqual(chips("af mask plan with the new policy"), ["af mask plan"]);
});

test("chip: a subcommand pair chips whole, and its flags follow directly", () => {
  assert.deepEqual(chips("Run af test --concurrency to parallelize."), ["af test --concurrency"]);
  assert.deepEqual(chips("Run af mask init --force now."), ["af mask init --force"]);
});

test("chip: a flag after af test and later in the sentence is its own chip, not part of af test", () => {
  assert.deepEqual(chips("af test and later --foo"), ["af test", "--foo"]);
});

test("chip: af command spacing is kept exactly as written", () => {
  assert.deepEqual(chips("af up  removes the cache"), ["af up"]);
  chipsKeepText("af up  removes the cache");
  chipsKeepText("af test and later --foo");
});

test("chip: af with no known command, or a longer word, is never chipped", () => {
  assert.deepEqual(chips("the AF is fine"), []);
  assert.deepEqual(chips("af is a tool"), []);
  assert.deepEqual(chips("af upgrades the cache"), []);
  assert.deepEqual(chips("A bare af without a command"), []);
});

test("chip: domains, file names and versions are not chipped", () => {
  assert.deepEqual(chips("see antifailure.dev/docs and README.md"), []);
  assert.deepEqual(chips("Open README.md and go.mod"), []);
  assert.deepEqual(chips("Visit antifailure.dev"), []);
  assert.deepEqual(chips("v1.0.5"), []);
  assert.deepEqual(chips("Version v1.0 ships"), []);
  assert.deepEqual(chips("Node.js 24"), []);
});

test("chip: acronyms without an underscore are never chipped", () => {
  assert.deepEqual(chips("HTTP and TLS"), []);
  assert.deepEqual(chips("HTTP, API and TLS"), []);
});

test("chip: abbreviations and hyphenated words are not chipped", () => {
  assert.deepEqual(chips("e.g. this"), []);
  assert.deepEqual(chips("a very-long-name"), []);
  assert.deepEqual(chips("text \u002D\u002D more"), []);
  assert.deepEqual(chips("pre--fix"), []);
});

test("chip: --flags chip, a bare one on its own and one with a value", () => {
  assert.deepEqual(chips("Pass --reveal to print it."), ["--reveal"]);
  assert.deepEqual(chips("Pass --out=report.txt now."), ["--out=report.txt"]);
});

test("chip: SCREAMING_SNAKE env names chip without their value", () => {
  assert.deepEqual(chips("Set AF_ENGINE_SHARD=I/N to shard."), ["AF_ENGINE_SHARD"]);
});

test("chip: snake_case config keys chip", () => {
  assert.deepEqual(chips("Set rate_limit_email_sent and smtp_user."), ["rate_limit_email_sent", "smtp_user"]);
});

test("chip: a trailing full stop stays as text after a snake_case key", () => {
  assert.deepEqual(chipIdentifiers([{ kind: "text", text: "Add depends_on." }]), [
    { kind: "text", text: "Add " },
    { kind: "code", text: "depends_on" },
    { kind: "text", text: "." },
  ]);
});

test("chip: dotted config keys chip, including underscores in their segments", () => {
  assert.deepEqual(chips("Configure auth.site_url first."), ["auth.site_url"]);
  assert.deepEqual(chips("Use smtp.host_name here"), ["smtp.host_name"]);
  assert.deepEqual(chips("Read process.env in the loader."), ["process.env"]);
});

test("chip: an identifier inside another chip never makes a second chip", () => {
  assert.deepEqual(chips("Set auth.site_url to a value"), ["auth.site_url"]);
  assert.deepEqual(chips("af test --concurrency=4 runs"), ["af test --concurrency=4"]);
});

test("chip: code and link spans are never touched", () => {
  const code: Span = { kind: "code", text: "af up --reveal" };
  assert.deepEqual(chipIdentifiers([code]), [code]);
  const link: Span = { kind: "link", text: "af up", href: "https://example.com/docs" };
  assert.deepEqual(chipIdentifiers([link]), [link]);
});

test("chip: text inside strong and em is chipped", () => {
  assert.deepEqual(chipIdentifiers([{ kind: "strong", spans: [{ kind: "text", text: "Run af up now" }] }]), [
    {
      kind: "strong",
      spans: [
        { kind: "text", text: "Run " },
        { kind: "code", text: "af up" },
        { kind: "text", text: " now" },
      ],
    },
  ]);
  assert.deepEqual(chipIdentifiers([{ kind: "em", spans: [{ kind: "text", text: "set AF_A_B" }] }]), [
    {
      kind: "em",
      spans: [
        { kind: "text", text: "set " },
        { kind: "code", text: "AF_A_B" },
      ],
    },
  ]);
});

/* -------------------------------------------------------------------------
 * endHeadline
 * ---------------------------------------------------------------------- */

test("endHeadline: a full stop is added when missing", () => {
  assert.deepEqual(endHeadline([{ kind: "text", text: "Add the sign-in route" }]), [
    { kind: "text", text: "Add the sign-in route." },
  ]);
});

test("endHeadline: a full stop is not doubled", () => {
  assert.deepEqual(endHeadline([{ kind: "text", text: "Add it." }]), [{ kind: "text", text: "Add it." }]);
});

test("endHeadline: a question mark, an exclamation mark and a colon are left alone", () => {
  assert.deepEqual(endHeadline([{ kind: "text", text: "Does it keep the row?" }]), [
    { kind: "text", text: "Does it keep the row?" },
  ]);
  assert.deepEqual(endHeadline([{ kind: "text", text: "Keep it simple!" }]), [
    { kind: "text", text: "Keep it simple!" },
  ]);
  assert.deepEqual(endHeadline([{ kind: "text", text: "Export format:" }]), [
    { kind: "text", text: "Export format:" },
  ]);
});

test("endHeadline: a closing quote after a full stop counts as ended", () => {
  assert.deepEqual(endHeadline([{ kind: "text", text: 'Ships "fast."' }]), [
    { kind: "text", text: 'Ships "fast."' },
  ]);
});

test("endHeadline: a headline ending in a code span gets the full stop as its own span", () => {
  assert.deepEqual(endHeadline([{ kind: "text", text: "Fix the " }, { kind: "code", text: "widget" }]), [
    { kind: "text", text: "Fix the " },
    { kind: "code", text: "widget" },
    { kind: "text", text: "." },
  ]);
});

test("endHeadline: a headline ending in bold reads the plain words, and a bold full stop is not doubled", () => {
  assert.deepEqual(endHeadline([{ kind: "strong", spans: [{ kind: "text", text: "Done." }] }]), [
    { kind: "strong", spans: [{ kind: "text", text: "Done." }] },
  ]);
  assert.deepEqual(endHeadline([{ kind: "strong", spans: [{ kind: "text", text: "Breaking" }] }, { kind: "text", text: " change" }]), [
    { kind: "strong", spans: [{ kind: "text", text: "Breaking" }] },
    { kind: "text", text: " change." },
  ]);
});

test("endHeadline: a headline ending in a link gets its full stop after the link", () => {
  assert.deepEqual(
    endHeadline([
      { kind: "text", text: "See " },
      { kind: "link", text: "the docs", href: "https://example.com/docs" },
    ]),
    [
      { kind: "text", text: "See " },
      { kind: "link", text: "the docs", href: "https://example.com/docs" },
      { kind: "text", text: "." },
    ],
  );
});

test("endHeadline: an empty headline stays empty", () => {
  assert.deepEqual(endHeadline([]), []);
  assert.deepEqual(parseCommitMessage("", "").headline, []);
});

test("parseCommitMessage: the headline gets its full stop and its identifiers chipped", () => {
  assert.deepEqual(parseCommitMessage("af up removes the environment", "").headline, [
    { kind: "code", text: "af up" },
    { kind: "text", text: " removes the environment." },
  ]);
  assert.deepEqual(parseCommitMessage("Fix the export.", "").headline, [{ kind: "text", text: "Fix the export." }]);
  assert.deepEqual(parseCommitMessage("Keep it?", "").headline, [{ kind: "text", text: "Keep it?" }]);
});

/* -------------------------------------------------------------------------
 * Security regression: the new pipeline keeps the old guarantees
 * ---------------------------------------------------------------------- */

test("security: a body with a trailer, an email and a javascript link still comes out clean", () => {
  const body =
    "Fixed the export. Read [the notes](javascript:alert(1)) and mail ada@example.com.\n\nSigned-off-by: Ada <ada@example.com>\nReported-by: Bob <bob@example.com>";
  const { headline, blocks } = parseCommitMessage("Fix the export", body);
  const spans = blocks.flatMap((block) => (block.kind === "p" ? block.spans : block.items.flat()));
  const serialized = JSON.stringify({ headline, blocks });

  assert.deepEqual(links(spans), []);
  assert.ok(!serialized.includes("@"), "no email address survives");
  assert.ok(!serialized.includes("Signed-off-by"), "no sign-off survives");
  assert.ok(!serialized.includes("Reported-by"), "no review trailer survives");
  assert.ok(!serialized.includes("javascript:"), "no javascript URL survives");
  assert.ok(words(spans).includes("Fixed the export."), "the product sentence survives");
});

/* -------------------------------------------------------------------------
 * groupByDay
 * ---------------------------------------------------------------------- */

/** A minimal entry: only the fields groupByDay reads are meaningful. */
function dayEntry(slug: string, landed: string | null): Entry {
  return { slug, headline: [{ kind: "text", text: slug }], categories: ["added"], sections: [], landed };
}

test("groupByDay: no entries gives no groups", () => {
  assert.deepEqual(groupByDay([]), []);
});

test("groupByDay: consecutive entries on one day share a group, and order is kept", () => {
  const a = dayEntry("a", "2026-12-10T12:00:00Z");
  const b = dayEntry("b", "2026-12-10T09:00:00Z");
  const c = dayEntry("c", "2026-12-09T18:00:00Z");
  assert.deepEqual(groupByDay([a, b, c]), [
    { day: "2026-12-10", entries: [a, b] },
    { day: "2026-12-09", entries: [c] },
  ]);
});

test("groupByDay: two entries a day apart give two groups", () => {
  const a = dayEntry("a", "2026-12-10T12:00:00Z");
  const b = dayEntry("b", "2026-12-09T12:00:00Z");
  assert.deepEqual(groupByDay([a, b]), [
    { day: "2026-12-10", entries: [a] },
    { day: "2026-12-09", entries: [b] },
  ]);
});

test("groupByDay: an entry at 23:59 and one at 00:01 UTC the next day split into two days", () => {
  const late = dayEntry("late", "2026-12-10T23:59:00Z");
  const early = dayEntry("early", "2026-12-11T00:01:00Z");
  assert.deepEqual(groupByDay([early, late]), [
    { day: "2026-12-11", entries: [early] },
    { day: "2026-12-10", entries: [late] },
  ]);
  const offset = dayEntry("offset", "2026-12-10T23:59:00+00:00");
  assert.deepEqual(groupByDay([dayEntry("next", "2026-12-11T00:01:00+00:00"), offset]).map((g) => g.day), [
    "2026-12-11",
    "2026-12-10",
  ]);
});

test("groupByDay: an undated entry goes in a final day-null group, wherever it sits", () => {
  const a = dayEntry("a", "2026-12-10T12:00:00Z");
  const undated = dayEntry("undated", null);
  const b = dayEntry("b", "2026-12-09T12:00:00Z");
  assert.deepEqual(groupByDay([a, undated, b]), [
    { day: "2026-12-10", entries: [a] },
    { day: "2026-12-09", entries: [b] },
    { day: null, entries: [undated] },
  ]);
});

test("groupByDay: every undated entry shares one final group", () => {
  const one = dayEntry("one", null);
  const two = dayEntry("two", null);
  assert.deepEqual(groupByDay([one, two]), [{ day: null, entries: [one, two] }]);
});

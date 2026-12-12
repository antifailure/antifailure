import test from "node:test";
import assert from "node:assert/strict";
import { parseCommitMessage, type Span } from "../lib/changelog";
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
  assert.deepEqual(headline, [{ kind: "text", text: "Add the sign-in route" }]);
});

test("parseCommitMessage: subject plus paragraphs", () => {
  const { headline, blocks } = parseCommitMessage(
    "Add the sign-in route",
    "First paragraph.\n\nSecond paragraph.",
  );
  assert.deepEqual(headline, [{ kind: "text", text: "Add the sign-in route" }]);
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
    { kind: "text", text: " bug" },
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
  assert.deepEqual(headline, [{ kind: "text", text: "Thanks to Ada for the fix" }]);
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

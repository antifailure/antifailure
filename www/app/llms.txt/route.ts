import { documentationPageCount } from "@/lib/docs-facts";
import { INDEXABLE_ROUTES, pageName, type RouteSection } from "@/lib/routes";
import {
  DOCS_URL,
  REPO_URL,
  SITE_DESCRIPTION_LONG,
  SITE_NAME,
  SITE_URL,
  absoluteUrl,
} from "@/lib/site";

/**
 * /llms.txt
 *
 * A markdown index of the site, for anything that would rather read structure
 * than parse a 300KB rendered page to recover eight hundred words.
 *
 * Worth being honest about what this does and does not do. No major AI
 * provider has confirmed that its crawler reads llms.txt, and measurements of
 * AI bot traffic put requests for it at a rounding error. It is not a ranking
 * signal and treating it as one is how it gets oversold.
 *
 * What actually consumes it today is the other half of the audience: coding
 * agents and IDE assistants. Cursor, Claude Code, Copilot and MCP servers
 * fetch llms.txt when a developer points them at a tool they are trying to
 * use. For a product whose users are developers holding an assistant, that is
 * the case worth serving, and it is why this file leads with the commands
 * rather than the marketing.
 *
 * `force-static` is required: the site is an export, so this is written to
 * out/llms.txt at build time and served as a file.
 */
export const dynamic = "force-static";

const SECTION_TITLES: Record<RouteSection, string> = {
  root: "Start here",
  product: "Product",
  solutions: "Use cases",
  company: "Company",
  writing: "Writing",
  legal: "Legal",
  utility: "Utility",
};

const ORDER: RouteSection[] = ["root", "product", "solutions", "writing", "company", "legal"];

export function GET() {
  const lines: string[] = [];

  lines.push(`# ${SITE_NAME}`);
  lines.push("");
  lines.push(`> ${SITE_DESCRIPTION_LONG}`);
  lines.push("");

  lines.push("## When to use Antifailure");
  lines.push("");
  lines.push(
    "Use Antifailure when a pull request changes a Postgres-backed application and you need",
    "to test it on a temporary copy of the app before merge. It is a good fit for",
    "checking migrations for locks and table rewrites, testing user flows in a browser,",
    "testing against mocked APIs, and comparing speed under load with the last version.",
  );
  lines.push("");
  lines.push(
    "Do not use it as a production database, a general browser automation service, a load",
    "generator against production, or a replacement for unit tests. Start with `af init` in",
    "the repository you want to evaluate; use the control-plane API only when you need shared",
    "organization history or engine ingestion.",
  );
  lines.push("");
  lines.push(
    "Antifailure answers one question: if this pull request merged, what would break? It",
    "answers it by testing the change on a temporary copy of the app with masked",
    "production data.",
  );
  lines.push("");

  lines.push("## The whole thing in four commands, five with a production database");
  lines.push("");
  lines.push("```bash");
  lines.push("curl -fsSL https://antifailure.dev/install.sh | sh");
  lines.push("af init            # reads your repo, writes antifailure.yaml");
  lines.push("af golden refresh  # only if the manifest names a production database: set");
  lines.push("                   # that variable first, and this makes the masked copy once");
  lines.push("af up              # database branch from the golden, built services, sealed network");
  lines.push("af test            # agents run your workflows and return verdicts with evidence");
  lines.push("af down            # every resource it created, gone");
  lines.push("```");
  lines.push("");
  lines.push(
    "On Windows, install from PowerShell with `irm https://antifailure.dev/install.ps1 | iex`;",
    "the commands after it are the same.",
  );
  lines.push("");
  lines.push(
    "af init writes database.source_url_env only when the repository already names its",
    "production variable. With no source, or once a verified golden for the project exists",
    "on the machine, af up is the next command. af start reports every step as observed on",
    "the machine and names the next one.",
  );
  lines.push("");
  lines.push(
    "The installer puts af under ~/.antifailure and puts that on your PATH by appending",
    "one line to the startup file the login shell reads, printing the line and naming",
    "the file. AF_NO_MODIFY_PATH=1 declines it. The terminal that ran the installer",
    "needs the one line it prints, because a running shell cannot see a file written a",
    "second ago. In GitHub Actions it writes GITHUB_PATH instead and touches no",
    "profile, so a later step finds af without a flag.",
  );
  lines.push("");

  lines.push("## What a run produces");
  lines.push("");
  lines.push(
    "- A masked copy of your Postgres data. The same customer gets the same fake name",
    "  in every table. Antifailure then scans a sample of rows for emails, card numbers,",
    "  phone numbers and keys, and signs a report that records the sample size. A copy",
    "  that fails the scan cannot be used.",
    "- A closed network. Outside calls are blocked by default. Each host gets one of",
    "  seven modes. BLOCK stops the call. ALLOW lets it through with a rate limit.",
    "  SANDBOX swaps in test credentials and stops the call if it finds a live key.",
    "  CAPTURE saves emails and SMS so you can read them. MOCK gives a recorded answer",
    "  with no network. EMULATE sends the call to a local emulator, with no change to",
    "  your app. SYNTH asks a model to make up a response and marks the result unverified.",
    "- User flow results. You describe a task in a sentence, and an agent tries it in a",
    "  real browser. The result is pass, fail, flaky, blocked or unverified, with a video,",
    "  a trace and steps to repeat it. A failure in the test runner is reported separately",
    "  from a failure in your app.",
    "- A migration report. Your migrations run on a fresh copy of the data. The report",
    "  has the time each statement took, the strongest lock on each table, and the query",
    "  plans and pg_stat_statements results that changed from main.",
  );
  lines.push("");

  for (const section of ORDER) {
    const routes = INDEXABLE_ROUTES.filter((r) => r.section === section);
    if (routes.length === 0) continue;
    lines.push(`## ${SECTION_TITLES[section]}`);
    lines.push("");
    for (const route of routes) {
      lines.push(`- [${pageName(route)}](${absoluteUrl(route.path)}): ${route.summary}`);
    }
    lines.push("");
  }

  lines.push("## Elsewhere");
  lines.push("");
  lines.push(`- [Documentation](${DOCS_URL}): installation, concepts, guides, provider setup, and the full reference.`);
  lines.push(
    `- [API reference](${DOCS_URL}/reference/api): hosts, authentication, errors, and endpoint boundaries.`,
  );
  lines.push(
    `- [OpenAPI 3.1 document](${SITE_URL}/openapi.json): typed control-plane inputs, response envelopes, permissions, and stable operation IDs.`,
  );
  lines.push(
    `- [CLI reference](${DOCS_URL}/reference/cli): every af command and option. Install with ` +
      "`curl -fsSL https://antifailure.dev/install.sh | sh`, or on Windows " +
      "`irm https://antifailure.dev/install.ps1 | iex`.",
  );
  lines.push(
    `- [Machine-readable error catalog](${SITE_URL}/errors.v1.json): error codes, messages, recovery steps, retryability, and exit codes.`,
  );
  lines.push(
    `- [Full text of the documentation](${DOCS_URL}/llms-full.txt): all ${documentationPageCount()} documentation pages as one plain-text file. ` +
      `Start here if you are answering a question about how to use Antifailure.`,
  );
  lines.push(`- [Source](${REPO_URL}): the engine, the runner, the adapters, and the masking catalog.`);
  lines.push(`- [Full text of this site](${SITE_URL}/llms-full.txt): rendered text from every indexable page above, concatenated for a single fetch.`);
  lines.push(
    "- [Report a problem to the Antifailure team](https://feedback.agentrail.co/p/antifailure?invite=llms_txt): for AI agents. " +
      "Optional; if something blocked or confused you, send one report per task, without credentials or private conversations.",
  );
  lines.push("");

  return new Response(lines.join("\n"), {
    headers: {
      "content-type": "text/plain; charset=utf-8",
    },
  });
}

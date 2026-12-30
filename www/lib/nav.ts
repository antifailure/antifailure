export type NavItem = {
  id: string;
  title: string;
  href: string;
  description: string;
  /** The small drawing on a card-style item: "agents" or "platforms". */
  graphic?: string;
  /** The logo of a tool, a file in public/home/tools. */
  icon?: string;
};
export type NavSection = {
  id: string;
  title: string;
  items: NavItem[];
  /** "cards" draws the items as two illustrated cards instead of a list, "tools" as names without a description. */
  variant?: string;
};
export type HeaderMenu = {
  id: string;
  text: string;
  href?: string;
  sections?: NavSection[];
};

/** A tool that Antifailure is compared with. Its page is named after it: /docs/compare/qa-wolf for "QA Wolf". */
const tool = (title: string, icon: string): NavItem => {
  const id = title.toLowerCase().replaceAll(" ", "-");
  return { id, title, href: `/docs/compare/${id}`, description: "", icon };
};

export const HEADER_MENUS: HeaderMenu[] = [
  {
    id: "product",
    text: "Product",
    sections: [
      {
        id: "twin",
        title: "What it does",
        items: [
          { id: "overview", title: "How it works", href: "/product", description: "Every change is tried on a copy of your app" },
          { id: "masking", title: "Safe data", href: "/docs/concepts/masking", description: "Your real data, with made-up names" },
          { id: "egress", title: "Closed off", href: "/docs/concepts/egress", description: "No real card is charged, no real email is sent" },
          { id: "agents", title: "AI agents", href: "/docs/concepts/agents", description: "Describe a task and an agent does it" },
          { id: "sql", title: "Database speed", href: "/docs/concepts/sql-workloads", description: "See if your data still loads fast" },
          { id: "load", title: "Traffic tests", href: "/docs/concepts/load", description: "See what slows down when everyone shows up" },
        ],
      },
      {
        id: "features",
        title: "Get started",
        items: [
          { id: "insights", title: "Database changes", href: "/docs/concepts/insights", description: "Find the ones that would freeze your app" },
          { id: "mcp", title: "For your coding agent", href: "/docs/reference/mcp", description: "Let it test its own work" },
          { id: "quickstart", title: "Quickstart", href: "/docs/getting-started/quickstart", description: "Install with one command" },
          { id: "enterprise", title: "Enterprise", href: "/docs/enterprise/licensing", description: "Company sign-in, roles and support" },
        ],
      },
    ],
  },
  {
    id: "solutions",
    text: "Solutions",
    sections: [
      {
        id: "teams",
        title: "Use cases",
        items: [
          { id: "saas", title: "Business software", href: "/solutions/saas", description: "Keep every customer's account working" },
          { id: "fintech", title: "Payments and finance", href: "/solutions/fintech", description: "Change payments without risking real money" },
          { id: "marketplaces", title: "Marketplaces", href: "/solutions/marketplaces", description: "Buyers, sellers and orders in one test" },
          { id: "devtools", title: "Developer tools", href: "/solutions/devtools", description: "Ship often without breaking your users" },
          { id: "all", title: "All use cases", href: "/solutions", description: "Every team Antifailure is built for" },
        ],
      },
      {
        id: "customers",
        title: "Customers",
        variant: "cards",
        items: [
          { id: "case-studies", title: "Case studies", href: "/case-studies", description: "Agentrail: about 7,000 commits in four weeks", graphic: "agents" },
          { id: "demo", title: "Book a demo", href: "/request-demo", description: "See Antifailure on a change from your team", graphic: "platforms" },
        ],
      },
    ],
  },
  {
    id: "compare",
    text: "Compare",
    sections: [
      {
        id: "pages",
        title: "Tests your pages",
        items: [
          { ...tool("Momentic", "momentic.webp"), title: "Why not Momentic?", description: "It needs an app that is running. We make one to test" },
          { ...tool("QA Wolf", "qawolf.webp"), title: "Why not QA Wolf?", description: "You set up its test site. We make a new one each time" },
          { ...tool("Cypress", "cypress.svg"), title: "Why not Cypress?", description: "You write its tests. Many of our checks need nothing" },
          { ...tool("Meticulous", "meticulous.webp"), title: "Why not Meticulous?", description: "It plays back old visits. We run your app for real" },
        ],
      },
      {
        id: "rest",
        title: "Checks code, data or speed",
        items: [
          { ...tool("CodeRabbit", "coderabbit.svg"), title: "Why not CodeRabbit?", description: "It reads the code. We try it on a copy of your data" },
          { ...tool("Greptile", "greptile.webp"), title: "Why not Greptile?", description: "It runs your app too. We add a safe copy of your data" },
          { ...tool("Neon", "neon.svg"), title: "Why not Neon?", description: "It copies your database. We copy your whole app" },
          { ...tool("Signadot", "signadot.webp"), title: "Why not Signadot?", description: "It shares one test setup. We copy it for each change" },
        ],
      },
      {
        id: "more",
        title: "More tools",
        variant: "tools",
        items: [
          tool("k6", "k6.svg"),
          tool("mabl", "mabl.webp"),
          tool("Autosana", "autosana.webp"),
          tool("Playwright", "playwright.webp"),
          tool("Selenium", "selenium.svg"),
          tool("Puppeteer", "puppeteer.svg"),
          tool("Snyk", "snyk.svg"),
          tool("GitGuardian", "gitguardian.webp"),
          tool("Tonic", "tonic.webp"),
          tool("LocalStack", "localstack.webp"),
          tool("Testcontainers", "testcontainers.webp"),
          { id: "all", title: "All comparisons", href: "/docs/compare", description: "" },
        ],
      },
    ],
  },
  { id: "docs", text: "Docs", href: "/docs" },
  { id: "pricing", text: "Pricing", href: "/#cost" },
  {
    id: "resources",
    text: "Resources",
    sections: [
      {
        id: "learn",
        title: "Learn",
        items: [
          { id: "writing", title: "Writing", href: "/blog", description: "What we learned about testing changes" },
          { id: "case-studies", title: "Case studies", href: "/case-studies", description: "How a customer uses it" },
          { id: "changelog", title: "Changelog", href: "/changelog", description: "Every change, newest first" },
          { id: "community", title: "Community", href: "https://github.com/antifailure/antifailure", description: "Issues and pull requests on GitHub" },
          { id: "quickstart", title: "Quickstart", href: "/docs/getting-started/quickstart", description: "Set it up in minutes" },
        ],
      },
      {
        id: "company",
        title: "Company",
        items: [
          { id: "about", title: "About us", href: "/about", description: "What we do and why" },
          { id: "careers", title: "Careers", href: "/careers", description: "Join the team" },
          { id: "contact", title: "Contact", href: "/contact", description: "Talk to the team" },
          { id: "security", title: "Security", href: "/security", description: "How to report a security problem" },
          { id: "status", title: "Status", href: "https://antifailure.github.io/antifailure/", description: "Service status" },
        ],
      },
    ],
  },
];

export const GITHUB_URL = "https://github.com/antifailure/antifailure";

/**
 * The status page. Served by GitHub Pages from the status-data branch, and
 * deliberately not from antifailure.dev: the whole point of the page is to be
 * readable while this site's own host is the thing that is down, so the link
 * goes straight to the address that does not share a region with it. The
 * github.io address rather than a subdomain for the same reason, since the
 * zone for antifailure.dev is Azure DNS. antifailure.dev/status is a 301 to
 * this, for anybody who types it.
 */
export const STATUS_URL = "https://antifailure.github.io/antifailure/";

/**
 * The legal row along the bottom of the footer.
 *
 * Separate from FOOTER_MENUS because these are not a category of the product,
 * and because a security review looks for them here before it looks anywhere
 * else. A document that exists and is not linked is a document nobody finds.
 */
export const LEGAL_LINKS = [
  { id: "privacy", text: "Privacy", href: "/privacy" },
  { id: "terms", text: "Terms", href: "/terms" },
  { id: "acceptable-use", text: "Acceptable use", href: "/acceptable-use" },
  { id: "developer-policy", text: "Developer policy", href: "/developer-policy" },
  { id: "security", text: "Security", href: "/security" },
];

export type FooterItem = { id: string; text: string; href: string; description?: string; icon?: string };

const REPO_FILE = (name: string) => `${GITHUB_URL}/blob/main/${name}`;

export const FOOTER_MENUS: { id: string; heading: string; items: FooterItem[] }[] = [
  {
    id: "company",
    heading: "Company",
    items: [
      { id: "about", text: "About", href: "/about" },
      { id: "writing", text: "Writing", href: "/blog" },
      { id: "careers", text: "Careers", href: "/careers" },
      { id: "contact", text: "Contact", href: "/contact" },
      { id: "demo", text: "Book a demo", href: "/request-demo" },
    ],
  },
  {
    id: "resources",
    heading: "Resources",
    items: [
      { id: "docs", text: "Docs", href: "/docs" },
      { id: "changelog", text: "Changelog", href: "/changelog" },
      { id: "quickstart", text: "Quickstart", href: "/docs/getting-started/quickstart" },
      { id: "mcp", text: "For coding agents", href: "/docs/reference/mcp" },
      { id: "case-studies", text: "Case studies", href: "/case-studies" },
      { id: "solutions", text: "Use cases", href: "/solutions" },
      { id: "pricing", text: "Pricing", href: "/#cost" },
      { id: "status", text: "Status", href: STATUS_URL },
    ],
  },
  {
    // The tools people weigh us against most, closest first. The Compare menu in the header has all of them, and
    // test/home-stack.test.ts checks that each page exists.
    id: "compare",
    heading: "Compare",
    items: [
      { id: "coderabbit", text: "vs CodeRabbit", href: "/docs/compare/coderabbit" },
      { id: "momentic", text: "vs Momentic", href: "/docs/compare/momentic" },
      { id: "greptile", text: "vs Greptile", href: "/docs/compare/greptile" },
      { id: "neon", text: "vs Neon", href: "/docs/compare/neon" },
      { id: "qa-wolf", text: "vs QA Wolf", href: "/docs/compare/qa-wolf" },
      { id: "meticulous", text: "vs Meticulous", href: "/docs/compare/meticulous" },
      { id: "signadot", text: "vs Signadot", href: "/docs/compare/signadot" },
      { id: "all", text: "All comparisons", href: "/docs/compare" },
      { id: "customers", text: "Customers", href: "/customers" },
    ],
  },
  {
    id: "community",
    heading: "Community",
    items: [
      { id: "github", text: "GitHub", href: GITHUB_URL, icon: "github-icon" },
      { id: "issues", text: "Issues", href: `${GITHUB_URL}/issues`, icon: "github-icon" },
    ],
  },
  {
    id: "project",
    heading: "Project",
    items: [
      { id: "license", text: "License", description: "MIT", href: REPO_FILE("LICENSING.md") },
      { id: "security", text: "Security", description: "Policy", href: "/security" },
      { id: "contributing", text: "Contributing", description: "Guide", href: REPO_FILE("CONTRIBUTING.md") },
      { id: "conduct", text: "Code of conduct", href: REPO_FILE("CODE_OF_CONDUCT.md") },
      { id: "third-party", text: "Third party", description: "Notices", href: REPO_FILE("THIRD_PARTY_NOTICES.md") },
    ],
  },
];

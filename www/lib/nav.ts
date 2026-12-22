export type NavItem = {
  id: string;
  title: string;
  href: string;
  description: string;
  /** The small drawing on a card-style item: "agents" or "platforms". */
  graphic?: string;
};
export type NavSection = {
  id: string;
  title: string;
  items: NavItem[];
  /** "cards" draws the items as two illustrated cards instead of a list. */
  variant?: string;
};
export type HeaderMenu = {
  id: string;
  text: string;
  href?: string;
  sections?: NavSection[];
};

export const HEADER_MENUS: HeaderMenu[] = [
  {
    id: "product",
    text: "Product",
    sections: [
      {
        id: "twin",
        title: "The twin",
        items: [
          { id: "overview", title: "Production twins", href: "/product", description: "A temporary copy of your app for each PR" },
          { id: "masking", title: "Masking", href: "/docs/concepts/masking", description: "Remove personal data, then check it is gone" },
          { id: "egress", title: "Network rules", href: "/docs/concepts/egress", description: "Choose which outside APIs a test can call" },
          { id: "agents", title: "User flow tests", href: "/docs/concepts/agents", description: "Describe a task and an agent tries it" },
          { id: "sql", title: "Database tests", href: "/docs/concepts/sql-workloads", description: "Run real queries against your change" },
          { id: "load", title: "Load testing", href: "/docs/concepts/load", description: "Send realistic traffic to your change" },
        ],
      },
      {
        id: "features",
        title: "Features",
        items: [
          { id: "insights", title: "Migration checks", href: "/docs/concepts/insights", description: "Find locks, rewrites and slower queries" },
          { id: "mcp", title: "MCP server", href: "/docs/reference/mcp", description: "Let your coding agent run the tests" },
          { id: "quickstart", title: "Quickstart", href: "/docs/getting-started/quickstart", description: "Install with one command" },
          { id: "enterprise", title: "Enterprise", href: "/docs/enterprise/licensing", description: "Single sign-on, roles and data location" },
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
          { id: "saas", title: "B2B SaaS", href: "/solutions/saas", description: "Subscriptions, tenants, schema changes" },
          { id: "fintech", title: "Fintech", href: "/solutions/fintech", description: "Payment and billing changes" },
          { id: "marketplaces", title: "Marketplaces", href: "/solutions/marketplaces", description: "Orders, queues and background jobs" },
          { id: "devtools", title: "Developer tools", href: "/solutions/devtools", description: "Schema changes on large tables" },
          { id: "all", title: "All use cases", href: "/solutions", description: "Every team Antifailure is built for" },
        ],
      },
      {
        id: "customers",
        title: "Customers",
        variant: "cards",
        items: [
          { id: "case-studies", title: "Case studies", href: "/case-studies", description: "Agentrail: about 7,000 commits in four weeks", graphic: "agents" },
          { id: "demo", title: "Request a demo", href: "/request-demo", description: "See Antifailure on a change from your team", graphic: "platforms" },
        ],
      },
    ],
  },
  { id: "docs", text: "Docs", href: "/docs" },
  { id: "pricing", text: "Pricing", href: "/pricing" },
  {
    id: "resources",
    text: "Resources",
    sections: [
      {
        id: "learn",
        title: "Learn",
        items: [
          { id: "writing", title: "Writing", href: "/blog", description: "Technical posts and product updates" },
          { id: "case-studies", title: "Case studies", href: "/case-studies", description: "Explore customer stories" },
          { id: "changelog", title: "Changelog", href: "/changelog", description: "Every change, newest first" },
          { id: "community", title: "Community", href: "https://github.com/antifailure/antifailure", description: "Issues and pull requests on GitHub" },
          { id: "quickstart", title: "Quickstart", href: "/docs/getting-started/quickstart", description: "Your first twin in minutes" },
        ],
      },
      {
        id: "company",
        title: "Company",
        items: [
          { id: "about", title: "About us", href: "/about", description: "The company and the mission" },
          { id: "careers", title: "Careers", href: "/careers", description: "Join the team" },
          { id: "contact", title: "Contact", href: "/contact", description: "Talk to the team" },
          { id: "security", title: "Security", href: "/security", description: "How to report a vulnerability" },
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
      { id: "demo", text: "Request a demo", href: "/request-demo" },
    ],
  },
  {
    id: "resources",
    heading: "Resources",
    items: [
      { id: "docs", text: "Docs", href: "/docs" },
      { id: "changelog", text: "Changelog", href: "/changelog" },
      { id: "quickstart", text: "Quickstart", href: "/docs/getting-started/quickstart" },
      { id: "mcp", text: "MCP reference", href: "/docs/reference/mcp" },
      { id: "case-studies", text: "Case studies", href: "/case-studies" },
      { id: "solutions", text: "Use cases", href: "/solutions" },
      { id: "pricing", text: "Pricing", href: "/pricing" },
      { id: "status", text: "Status", href: STATUS_URL },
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

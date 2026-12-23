import { POSTS_BY_DATE } from "./blog";
import { builtAuthoredPage, builtAuthoredPages } from "./authored-pages";
import { SITE_TITLE, pageTitle, titleName } from "./site";

/**
 * Every page this site publishes, declared once.
 *
 * The sitemap, llms.txt, llms-full.txt, the breadcrumb trail, the footer's long
 * tail and the crawl-depth test all read this array. Before it existed the
 * sitemap did not exist either, and each page carried its own title and
 * description with no way to tell whether a route had been left out of
 * anything. Adding a route here is what makes it discoverable; a route that is
 * reachable in the app but missing from this list fails `npm run check:seo`.
 *
 * `title` is the full <title>, site name and all, so the layout's template must
 * not append it a second time. `pageTitle` writes one and `pageName` takes the
 * suffix back off, which is the whole of what a caller needs to know about how
 * the two halves are joined. `summary` is a machine-facing one-liner: it is
 * what an assistant reads in llms.txt, so it says what the page answers rather
 * than selling it.
 */

export type RouteSection = "root" | "product" | "solutions" | "company" | "writing" | "legal" | "utility";

export type Route = {
  /** Site-relative path, no trailing slash. "/" for the home page. */
  path: string;
  title: string;
  description: string;
  /** One line for llms.txt. What a reader gets from this page. */
  summary: string;
  section: RouteSection;
  /** Left out of the sitemap and marked noindex when false. */
  indexable: boolean;
  /** Sitemap priority. Relative weight only; engines treat it as a hint. */
  priority: number;
  /** Parent path, for the breadcrumb trail. Undefined at the root. */
  parent?: string;
  /** A more specific Schema.org page type when WebPage is too broad. */
  schemaType?: "AboutPage" | "ContactPage";
};

export const ROUTES: readonly Route[] = [
  {
    path: "/",
    title: SITE_TITLE,
    description:
      "Catch what breaks before your customers do. AI agents, your own tests, speed, data and security checks run on a private copy of your app for every code change.",
    summary:
      "What Antifailure is, the four things a run produces, and the commands that produce them.",
    section: "root",
    indexable: true,
    priority: 1.0,
  },

  // Product
  {
    path: "/product",
    title: pageTitle("Product"),
    description:
      "How Antifailure copies your app for a pull request, tests your change safely, and reports what broke.",
    summary: "How a run works, from the copy of your app to the result on the pull request. Start here.",
    section: "product",
    indexable: true,
    priority: 0.9,
    parent: "/",
  },

  // Use cases
  {
    path: "/solutions",
    title: pageTitle("Use cases"),
    description:
      "How SaaS, fintech, marketplace and developer tool teams test changes with Antifailure before they deploy.",
    summary: "Index of the vertical and role pages.",
    section: "solutions",
    indexable: true,
    priority: 0.8,
    parent: "/",
  },
  {
    path: "/solutions/saas",
    title: pageTitle("B2B SaaS"),
    description:
      "Test migrations, subscriptions and account changes on a masked copy of your customer data.",
    summary: "What a twin looks like for multi-tenant B2B SaaS.",
    section: "solutions",
    indexable: true,
    priority: 0.7,
    parent: "/solutions",
  },
  {
    path: "/solutions/fintech",
    title: pageTitle("Fintech"),
    description: "Test payment and billing changes against a local Stripe simulator. No real money moves.",
    summary: "How ledger and billing flows are exercised without touching a real payment network.",
    section: "solutions",
    indexable: true,
    priority: 0.7,
    parent: "/solutions",
  },
  {
    path: "/solutions/marketplaces",
    title: pageTitle("Marketplaces"),
    description: "Queues, workers and dual-writes, exercised where the ordering actually varies.",
    summary: "Testing the orderings a marketplace hits: queues, workers, dual-writes.",
    section: "solutions",
    indexable: true,
    priority: 0.7,
    parent: "/solutions",
  },
  {
    path: "/solutions/devtools",
    title: pageTitle("Developer tools"),
    description: "Run schema changes on tables as large as the ones in production, and see the locks before your users do.",
    summary: "Why a migration that is instant on a fixture is not instant on a real table.",
    section: "solutions",
    indexable: true,
    priority: 0.7,
    parent: "/solutions",
  },

  // Company
  {
    path: "/pricing",
    title: pageTitle("Pricing"),
    description: "Antifailure pricing. Run the open-source engine for free, or pay for hosted reports and team features.",
    summary: "What each tier includes and what it costs.",
    section: "company",
    indexable: true,
    priority: 0.9,
    parent: "/",
  },

  {
    path: "/changelog",
    title: pageTitle("Changelog"),
    description:
      "Every change to the engine, the control plane and the site, written when it was made and dated by the commit that landed it.",
    summary:
      "What has changed and when, newest first, built from the repository's commits and the earlier changelog fragments.",
    section: "company",
    indexable: true,
    priority: 0.6,
    parent: "/",
  },

  // Writing
  {
    path: "/blog",
    title: pageTitle("Writing"),
    description:
      "Notes on shipping schema changes without taking production down: what staging cannot measure, and what a test environment should do with an outbound call.",
    summary: "Index of the writing.",
    section: "writing",
    indexable: true,
    priority: 0.7,
    parent: "/",
  },

  // Legal
  {
    path: "/privacy",
    title: pageTitle("Privacy Notice"),
    description: "What is collected, what is never taken, and why production data stays in the customer boundary.",
    summary: "The privacy notice.",
    section: "legal",
    indexable: true,
    priority: 0.3,
    parent: "/",
  },
  {
    path: "/terms",
    title: pageTitle("Terms of Use"),
    description: "Terms for using Antifailure, including responsibilities, warranties, and limitations.",
    summary: "The terms of use.",
    section: "legal",
    indexable: true,
    priority: 0.3,
    parent: "/",
  },
  {
    path: "/acceptable-use",
    title: pageTitle("Acceptable Use"),
    description:
      "Where the product may and may not be pointed, and what we will not do to a customer.",
    summary: "Acceptable use of Antifailure and its hosted services.",
    section: "legal",
    indexable: true,
    priority: 0.3,
    parent: "/terms",
  },
  {
    path: "/developer-policy",
    title: pageTitle("Developer Policy"),
    description:
      "The rules for the control plane API and for the engine's Model Context Protocol surface.",
    summary: "What a token may reach, what a model driving the engine is responsible for, and what may change without notice.",
    section: "legal",
    indexable: true,
    priority: 0.3,
    parent: "/terms",
  },
  {
    // SECURITY.md at the repository root, as a page. The header and footer
    // link here, and a researcher looking for where to report lands here
    // before they find the repository.
    path: "/security",
    title: pageTitle("Security policy"),
    description:
      "How to report a vulnerability in Antifailure, what we commit to, what is in scope, and the controls you can check for yourself.",
    summary: "Where to report a vulnerability, the response targets, the scope, and each control with the file that implements it.",
    section: "legal",
    indexable: true,
    priority: 0.3,
    parent: "/",
  },

  // Case studies
  {
    path: "/case-studies",
    title: pageTitle("Case studies"),
    description:
      "How engineering teams use Antifailure on their own repositories, with the numbers they gave us and the problems they ran into.",
    summary: "Customer case studies. Currently one: Agentrail.",
    section: "company",
    indexable: true,
    priority: 0.7,
    parent: "/",
  },
  {
    path: "/case-studies/agentrail",
    title: pageTitle("Agentrail case study"),
    description:
      "Agentrail ran Antifailure across about 7,000 commits in four weeks and caught migration errors between its open source package and closed source product before they shipped.",
    summary:
      "What Agentrail used Antifailure for, what it caught, the four problems found in rollout, and what Agentrail asked for next.",
    section: "company",
    indexable: true,
    priority: 0.6,
    parent: "/case-studies",
  },

  // Trust and contact. Kept as real pages rather than footer-only labels so a
  // person or agent can verify what the project is and which channels work.
  {
    path: "/about",
    title: pageTitle("About"),
    description:
      "What Antifailure builds, how a run produces evidence, where the project stands, and the limits it states plainly.",
    summary:
      "What Antifailure is, how it works, its public status record, and what it does not promise.",
    section: "company",
    indexable: true,
    priority: 0.7,
    parent: "/",
    schemaType: "AboutPage",
  },
  {
    path: "/contact",
    title: pageTitle("Contact"),
    description:
      "Verified routes for private security reports, public product work, community discussion, documentation, and hosted-product interest.",
    summary:
      "Working routes for private security reports, product issues, questions, documentation, and hosted-product interest.",
    section: "company",
    indexable: true,
    priority: 0.6,
    parent: "/",
    schemaType: "ContactPage",
  },

  {
    path: "/careers",
    title: pageTitle("Careers"),
    description: "Two founding roles. Founding engineer: 0.5% to 2% equity. Founding growth: 0.25% to 2% equity. No salary for either currently. Read the terms and apply on the page.",
    summary: "Two founding roles, the current compensation stated before the work, and a private application form.",
    section: "company",
    indexable: true,
    priority: 0.6,
    parent: "/",
  },

  // Book a demo, and sign-in.
  //
  // /request-demo replaced /signup as the site's front door to the hosted
  // plane, as a decision about the funnel rather than because the door is shut.
  // `AF_SELF_SERVE_SIGNUP` is ON, and the value lives in `self_serve_signup` in
  // `infra/terraform/stacks/control-plane/staging.tfvars` and
  // `production.tfvars`, both `true` since 61f8578c6 on 2026-09-02; the
  // `variables.tf` default of `false` is what made three comments here claim
  // otherwise, because a default is not a value. Every self-serve call to
  // action across the site leads here. /signup is kept only as a 301 to this
  // route, in public/staticwebapp.config.json and as a MovedPage, so a bookmark
  // or an inbound link still lands somewhere true.
  //
  // /request-demo IS INDEXABLE, and it is the page a person searching for the
  // product by name is looking for: it says what the demo is and puts a real
  // calendar in front of them. Being indexable is also what gives it a
  // markdown twin, which is what an assistant reads. The title is the one
  // piece of copy a person reads before the page renders and the only piece
  // that survives being sent to somebody else, so it names the action plainly.
  //
  // /signin stays out. It is a button for people who already have an account,
  // it says nothing a stranger wants, and indexing it spends crawl budget that
  // belongs to the product pages.
  {
    path: "/request-demo",
    title: pageTitle("Book a demo"),
    description:
      "Book thirty minutes with the person building Antifailure. Bring a deployment your team is nervous about and see what a disposable production twin catches before it ships. The engine is open source and runs on your own machine without an account at all.",
    summary: "Book a demo of the hosted control plane with the person building it.",
    section: "utility",
    indexable: true,
    priority: 0.8,
    parent: "/",
  },
  {
    path: "/signin",
    title: pageTitle("Sign in"),
    description:
      "Sign in to the hosted control plane with the GitHub account you signed up with.",
    summary: "Sign in to the hosted control plane.",
    section: "utility",
    indexable: false,
    priority: 0.1,
    parent: "/",
  },
];

/**
 * Blog posts, derived from the post registry rather than typed out again.
 *
 * Appending them here is what makes the sitemap, llms.txt, llms-full.txt, the
 * breadcrumb trail and the SEO check all cover the blog without any of them
 * being taught what a blog is. A post added to lib/blog.ts appears in every
 * one of those on the next build.
 */
const POST_ROUTES: Route[] = POSTS_BY_DATE.map((post) => ({
  path: `/blog/${post.slug}`,
  title: pageTitle(post.title),
  description: post.dek,
  summary: post.summary,
  section: "writing" as const,
  indexable: true,
  priority: 0.6,
  parent: "/blog",
}));

const AUTHORED_ROUTES: Route[] = builtAuthoredPages().filter((page) => page.kind === "page").flatMap((page) => {
  const entry = builtAuthoredPage(page.path);
  if (!entry) return [];
  return [{ path: page.path, title: pageTitle(entry.content.title), description: entry.content.description,
    summary: entry.content.summary, section: "company" as const, indexable: true, priority: 0.6,
    parent: "/" }];
});

const PAGE_DIRECTORY: Route[] = AUTHORED_ROUTES.length ? [{ path: "/pages", title: pageTitle("Pages"),
  description: "Pages published by the Antifailure team.", summary: "Index of the team's authored pages.",
  section: "company", indexable: true, priority: 0.4, parent: "/" }] : [];
const ALL_ROUTES: readonly Route[] = [...ROUTES, ...POST_ROUTES, ...PAGE_DIRECTORY, ...AUTHORED_ROUTES];
if (new Set(ALL_ROUTES.map((route) => route.path)).size !== ALL_ROUTES.length) throw new Error("A CMS page path conflicts with an existing site route.");

/** Routes that belong in the sitemap and may be indexed. */
export const INDEXABLE_ROUTES = ALL_ROUTES.filter((r) => r.indexable);

const BY_PATH = new Map(ALL_ROUTES.map((r) => [r.path, r]));

export function getRoute(path: string): Route | undefined {
  return BY_PATH.get(path);
}

/**
 * What to call a route in a list of routes: a breadcrumb, a JSON-LD trail, a
 * line in llms.txt.
 *
 * The breadcrumb trail, the structured data, llms.txt and llms-full.txt each
 * carried their own regular expression that cut the site name off a title. Four
 * copies of one rule is four places to edit when the separator changes and four
 * chances to miss one, and missing one leaves a page called "Pricing" sitting
 * beside a page called "Pricing · Antifailure".
 *
 * `home` is what the root gets called. A breadcrumb wants "Home"; a heading in
 * llms.txt wants the real title, because there the line is the page rather than
 * a step on the way to one.
 */
export function pageName(route: Route, home: "label" | "title" = "title"): string {
  if (route.path === "/" && home === "label") return "Home";
  return titleName(route.title);
}

/**
 * The breadcrumb trail for a path, root first, including the page itself.
 * Returns a single entry for the home page, which renders no visible trail.
 */
export function breadcrumbTrail(path: string): Route[] {
  const trail: Route[] = [
];
  let current = BY_PATH.get(path);
  const seen = new Set<string>();
  while (current && !seen.has(current.path)) {
    seen.add(current.path);
    trail.unshift(current);
    current = current.parent ? BY_PATH.get(current.parent) : undefined;
  }
  return trail;
}

/** Routes in a section, for the related-pages module and llms.txt grouping. */
export function routesInSection(section: RouteSection): Route[] {
  return INDEXABLE_ROUTES.filter((r) => r.section === section);
}

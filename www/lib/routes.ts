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

export type RouteSection = "root" | "product" | "solutions" | "compare" | "company" | "writing" | "legal" | "utility";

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
      "What Antifailure does, what it costs, and the command that installs it.",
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
      "How business software, payment, marketplace and developer tool teams try each change on a copy of their app before customers see it.",
    summary: "What Antifailure does for each kind of team.",
    section: "solutions",
    indexable: true,
    priority: 0.8,
    parent: "/",
  },
  {
    path: "/solutions/saas",
    title: pageTitle("Business software"),
    description:
      "Try plan, seat and account changes on a copy of your app with real accounts and fake names, before a customer is locked out.",
    summary: "How a business software team changes its app without breaking an account.",
    section: "solutions",
    indexable: true,
    priority: 0.7,
    parent: "/solutions",
  },
  {
    path: "/solutions/fintech",
    title: pageTitle("Payments and finance"),
    description: "Test payment and billing changes on a closed-off copy of your app, with a stand-in for Stripe. No real money moves.",
    summary: "How payment and billing changes are tested without a real charge.",
    section: "solutions",
    indexable: true,
    priority: 0.7,
    parent: "/solutions",
  },
  {
    path: "/solutions/marketplaces",
    title: pageTitle("Marketplaces"),
    description: "Test buyers, sellers, orders and background work together on a copy of your marketplace, before an order goes wrong.",
    summary: "How a marketplace tests orders placed twice, stuck orders and busy days.",
    section: "solutions",
    indexable: true,
    priority: 0.7,
    parent: "/solutions",
  },
  {
    path: "/solutions/devtools",
    title: pageTitle("Developer tools"),
    description: "Find slow pages and database changes that block everyone, on a copy with realistic data, before your users do.",
    summary: "How a developer tools team finds what slowed down before its users do.",
    section: "solutions",
    indexable: true,
    priority: 0.7,
    parent: "/solutions",
  },

  // Comparisons
  {
    path: "/compare",
    title: pageTitle("Compare"),
    description:
      "How Antifailure differs from 19 other tools, such as CodeRabbit, Momentic and Neon. Each page says what both do and when each one fits.",
    summary: "The list of all comparisons with other tools, sorted by what the tools do.",
    section: "compare",
    indexable: true,
    priority: 0.8,
    parent: "/",
  },
  {
    path: "/compare/coderabbit",
    title: pageTitle("Antifailure vs CodeRabbit"),
    description:
      "CodeRabbit reviews your code and can also run your app. Antifailure runs your app on a safe copy of your real data and times database changes.",
    summary: "What CodeRabbit and Antifailure each do, side by side, and when to choose which.",
    section: "compare",
    indexable: true,
    priority: 0.7,
    parent: "/compare",
  },
  {
    path: "/compare/greptile",
    title: pageTitle("Antifailure vs Greptile"),
    description:
      "Greptile reviews your code and can also run your app. Antifailure runs your app on a safe copy of your real data and times database changes.",
    summary: "What Greptile and Antifailure each do, side by side, and when to choose which.",
    section: "compare",
    indexable: true,
    priority: 0.7,
    parent: "/compare",
  },
  {
    path: "/compare/momentic",
    title: pageTitle("Antifailure vs Momentic"),
    description:
      "Momentic tests web, phone and Mac apps with AI. Antifailure also builds the copy of your app, with safe data, that the tests run on.",
    summary: "What Momentic and Antifailure each do, side by side, and when to choose which.",
    section: "compare",
    indexable: true,
    priority: 0.7,
    parent: "/compare",
  },
  {
    path: "/compare/qa-wolf",
    title: pageTitle("Antifailure vs QA Wolf"),
    description:
      "QA Wolf writes and runs tests for your app, with a team if you want one. Antifailure also builds the copy of your app that the tests run on.",
    summary: "What QA Wolf and Antifailure each do, side by side, and when to choose which.",
    section: "compare",
    indexable: true,
    priority: 0.7,
    parent: "/compare",
  },
  {
    path: "/compare/meticulous",
    title: pageTitle("Antifailure vs Meticulous"),
    description:
      "Meticulous plays recorded visits back and shows what changed on the page. Antifailure tests your pages, server and database on a safe copy.",
    summary: "What Meticulous and Antifailure each do, side by side, and when to choose which.",
    section: "compare",
    indexable: true,
    priority: 0.7,
    parent: "/compare",
  },
  {
    path: "/compare/mabl",
    title: pageTitle("Antifailure vs mabl"),
    description:
      "mabl tests web pages, phone apps and APIs that are already running. Antifailure also builds the copy of your app, with safe data, to test on.",
    summary: "What mabl and Antifailure each do, side by side, and when to choose which.",
    section: "compare",
    indexable: true,
    priority: 0.7,
    parent: "/compare",
  },
  {
    path: "/compare/autosana",
    title: pageTitle("Antifailure vs Autosana"),
    description:
      "Autosana tests phone apps and websites in plain English. Antifailure also builds the copy of your app, with safe data, that the tests run on.",
    summary: "What Autosana and Antifailure each do, side by side, and when to choose which.",
    section: "compare",
    indexable: true,
    priority: 0.7,
    parent: "/compare",
  },
  {
    path: "/compare/playwright",
    title: pageTitle("Antifailure vs Playwright"),
    description:
      "Playwright runs browser tests that you write in code. Antifailure also builds a safe copy of your app and data, and can run those tests there.",
    summary: "What Playwright and Antifailure each do, side by side, and when to choose which.",
    section: "compare",
    indexable: true,
    priority: 0.7,
    parent: "/compare",
  },
  {
    path: "/compare/cypress",
    title: pageTitle("Antifailure vs Cypress"),
    description:
      "Cypress runs browser tests against an app that you start. Antifailure also builds the copy of your app and data, and can run your Cypress tests there.",
    summary: "What Cypress and Antifailure each do, side by side, and when to choose which.",
    section: "compare",
    indexable: true,
    priority: 0.7,
    parent: "/compare",
  },
  {
    path: "/compare/selenium",
    title: pageTitle("Antifailure vs Selenium"),
    description:
      "Selenium controls real browsers from code that you write. Antifailure builds a copy of your app with safe data, and can run your Selenium tests on it.",
    summary: "What Selenium and Antifailure each do, side by side, and when to choose which.",
    section: "compare",
    indexable: true,
    priority: 0.7,
    parent: "/compare",
  },
  {
    path: "/compare/puppeteer",
    title: pageTitle("Antifailure vs Puppeteer"),
    description:
      "Puppeteer is a code library that controls a browser. Antifailure makes a copy of your app, with safe data, and tests each change on it for you.",
    summary: "What Puppeteer and Antifailure each do, side by side, and when to choose which.",
    section: "compare",
    indexable: true,
    priority: 0.7,
    parent: "/compare",
  },
  {
    path: "/compare/k6",
    title: pageTitle("Antifailure vs k6"),
    description:
      "k6 sends as much traffic as you want to an app and measures it. Antifailure makes a copy of your app first, then checks speed, pages and data.",
    summary: "What k6 and Antifailure each do, side by side, and when to choose which.",
    section: "compare",
    indexable: true,
    priority: 0.7,
    parent: "/compare",
  },
  {
    path: "/compare/neon",
    title: pageTitle("Antifailure vs Neon"),
    description:
      "Neon hosts Postgres databases and copies one in seconds. Antifailure also runs your app on a copy, and shows what a change breaks.",
    summary: "What Neon and Antifailure each do, side by side, and when to choose which.",
    section: "compare",
    indexable: true,
    priority: 0.7,
    parent: "/compare",
  },
  {
    path: "/compare/signadot",
    title: pageTitle("Antifailure vs Signadot"),
    description:
      "Signadot tests the services you changed inside your Kubernetes cluster. Antifailure tests a separate copy of your app and its data for each change.",
    summary: "What Signadot and Antifailure each do, side by side, and when to choose which.",
    section: "compare",
    indexable: true,
    priority: 0.7,
    parent: "/compare",
  },
  {
    path: "/compare/tonic",
    title: pageTitle("Antifailure vs Tonic"),
    description:
      "Tonic makes safe test data for many kinds of database. Antifailure makes a safe copy of your Postgres data, then tests your whole app on it.",
    summary: "What Tonic and Antifailure each do, side by side, and when to choose which.",
    section: "compare",
    indexable: true,
    priority: 0.7,
    parent: "/compare",
  },
  {
    path: "/compare/localstack",
    title: pageTitle("Antifailure vs LocalStack"),
    description:
      "LocalStack imitates cloud services such as Amazon S3 on your machine. Antifailure copies your whole app to test it, and can run LocalStack inside.",
    summary: "What LocalStack and Antifailure each do, side by side, and when to choose which.",
    section: "compare",
    indexable: true,
    priority: 0.7,
    parent: "/compare",
  },
  {
    path: "/compare/testcontainers",
    title: pageTitle("Antifailure vs Testcontainers"),
    description:
      "Testcontainers starts real databases and other tools for the tests you write in code. Antifailure tests a copy of your whole app, with safe data.",
    summary: "What Testcontainers and Antifailure each do, side by side, and when to choose which.",
    section: "compare",
    indexable: true,
    priority: 0.7,
    parent: "/compare",
  },
  {
    path: "/compare/snyk",
    title: pageTitle("Antifailure vs Snyk"),
    description:
      "Snyk looks for security problems in your code and packages. Antifailure tests each change on a temporary copy of your app, with safe data.",
    summary: "What Snyk and Antifailure each do, side by side, and when to choose which.",
    section: "compare",
    indexable: true,
    priority: 0.7,
    parent: "/compare",
  },
  {
    path: "/compare/gitguardian",
    title: pageTitle("Antifailure vs GitGuardian"),
    description:
      "GitGuardian finds leaked keys and passwords in your code and its history. Antifailure tests each change on a temporary copy of your app.",
    summary: "What GitGuardian and Antifailure each do, side by side, and when to choose which.",
    section: "compare",
    indexable: true,
    priority: 0.7,
    parent: "/compare",
  },

  // Company
  {
    path: "/changelog",
    title: pageTitle("Changelog"),
    description:
      "Every change to Antifailure and to this website, with the newest first and the date it was made.",
    summary:
      "What has changed and when, newest first.",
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
      "How to change an app without breaking it: what a small test database misses, and what a test should do when your app calls another company.",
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
      "Read how Agentrail found database mistakes before shipping, or run a local checkout example that saves two orders after one click.",
    summary: "Agentrail’s experience and a separate checkout demo you can run locally.",
    section: "company",
    indexable: true,
    priority: 0.7,
    parent: "/",
  },
  {
    path: "/case-studies/agentrail",
    title: pageTitle("Agentrail case study"),
    description:
      "Agentrail ran Antifailure across about 7,000 commits in four weeks and caught database mistakes between its open source and closed source versions before they shipped.",
    summary:
      "What Agentrail used Antifailure for, what it caught, the four problems found in rollout, and what Agentrail asked for next.",
    section: "company",
    indexable: true,
    priority: 0.6,
    parent: "/case-studies",
  },

  {
    path: "/case-studies/checkout",
    title: pageTitle("One click, two orders"),
    description:
      "A checkout page says Order confirmed even when it saves two orders. Run the local demo to see how Antifailure caught the extra order.",
    summary: "Compare the same checkout with one and two saved orders, then run both versions locally.",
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
      "What Antifailure does, who uses it, and how you can check it yourself.",
    summary:
      "What Antifailure is, who uses it, and where to see what works today.",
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
      "Ask a question, report a bug or a security problem, or book a call with the person who builds Antifailure.",
    summary:
      "Where to ask a question, report a bug or a security problem, and book a call.",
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
  // Two ways into the hosted plane: /request-demo to see it with somebody, and
  // /signup to start alone. The demo is the first button and sign-up the second.
  // `AF_SELF_SERVE_SIGNUP` is ON, and the value lives in `self_serve_signup` in
  // `infra/terraform/stacks/control-plane/staging.tfvars` and
  // `production.tfvars`, both `true` since 61f8578c6 on 2026-09-02; the
  // `variables.tf` default of `false` is what made three comments here claim
  // otherwise, because a default is not a value.
  //
  // /request-demo IS INDEXABLE, and it is the page a person searching for the
  // product by name is looking for: it says what the demo is and puts a real
  // calendar in front of them. Being indexable is also what gives it a
  // markdown twin, which is what an assistant reads. The title is the one
  // piece of copy a person reads before the page renders and the only piece
  // that survives being sent to somebody else, so it names the action plainly.
  //
  // /signin and /signup stay out. Each is one button,
  // it says nothing a stranger wants, and indexing it spends crawl budget that
  // belongs to the product pages.
  {
    path: "/request-demo",
    title: pageTitle("Book a demo"),
    description:
      "Book thirty minutes with the person who builds Antifailure. Bring a change your team is nervous about and see what a copy of your app catches before it ships. Antifailure is open source and runs on your own machine without an account.",
    summary: "Book a demo with the person who builds Antifailure.",
    section: "utility",
    indexable: true,
    priority: 0.8,
    parent: "/",
  },
  {
    path: "/signup",
    title: pageTitle("Sign up"),
    description:
      "Sign up for Antifailure with your GitHub account. Start on the free plan, with no card, and choose which repositories it checks.",
    summary: "Sign up for Antifailure with GitHub.",
    section: "utility",
    indexable: false,
    priority: 0.1,
    parent: "/",
  },
  {
    path: "/signin",
    title: pageTitle("Sign in"),
    description:
      "Sign in to Antifailure with the GitHub account you signed up with.",
    summary: "Sign in to Antifailure.",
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

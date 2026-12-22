import LINKS from '@/constants/links';

/*
 * Antifailure's use-case content (www/components/pages/solutions/*.tsx and
 * www/lib/routes.ts), arranged for Neon's use-case template: an illustrated
 * hero, an intro, a summary table, then one h2 per Antifailure feature row.
 */

export const HUB = {
  label: 'Use cases',
  heading: 'Test the changes your business depends on',
  lead: 'From subscription upgrades to background workers, Antifailure tests each change on its own copy of your app and tells you what broke.',
  fits: [
    { title: 'Your stack', body: 'Services, workers, and integrations tested together.' },
    { title: 'Postgres', body: 'Realistic row counts, relationships, and masked customer data.' },
    { title: 'Your workflow', body: 'Results in your pull request, before the deployment.' },
  ],
  fitsNote: 'Run locally or in CI, with data and test environments in your infrastructure.',
};

const ALL_USE_CASES = {
  href: '/solutions',
  title: 'All use cases',
  description: 'B2B SaaS, fintech, marketplaces, and developer tools.',
};

export const VERTICALS = [
  {
    slug: 'saas',
    name: 'B2B SaaS',
    icon: 'saas',
    card: 'Test migrations, subscriptions, and account changes with masked tenant data.',
    tags: ['Seats', 'Billing', 'Rare rows'],
    cardPlate: 'twin-run',
    title: 'Keep shipping as your database grows',
    subtitle:
      'Test schema and account changes on a masked copy of your data, including the unusual billing cases.',
    heroPlate: 'subset-notebook',
    heroAlt:
      'A subscriptions subset: two orgs masked, one dropped with its children, a past-due subscription and an open invoice kept, with the masking results below',
    intro:
      'Run migrations, checkout and seat changes on masked copies of real accounts.',
    tableHead: ['B2B SaaS', 'How Antifailure handles it'],
    sections: [
      {
        id: 'sanitized-accounts',
        title: 'Test checkout and seat changes on masked accounts',
        plate: 'deploy-cadence',
        layout: 'table',
        items: [
          {
            title: 'Realistic accounts',
            body: 'Accounts, seats and billing records that still match each other, with personal details replaced.',
          },
          {
            title: 'Checkout and upgrades',
            body: 'Your most important flows, with many users at once.',
          },
          {
            title: 'Old and new versions together',
            body: 'Check that the old version of your app still works after the schema changes.',
          },
        ],
      },
      {
        id: 'release-conditions',
        title: 'Test the conditions your next release will meet',
        plate: 'twin-rings',
        items: [
          {
            title: 'Unit, integration, and a manual staging check',
            body: 'A change can pass all three and still fail in production.',
          },
          {
            title: 'Data, traffic, and release compatibility',
            body: 'Test all three in one place and see the result on your pull request.',
          },
          {
            title: 'Old + new',
            body: 'Run your last release on the new schema to find what would break during a deploy.',
          },
        ],
      },
      {
        id: 'the-run',
        title: 'See the result on your pull request',
        plate: 'twin-run',
        items: [
          {
            title: 'Copy',
            body: 'Antifailure copies the part of your database you choose. Related rows stay together.',
          },
          {
            title: 'Mask',
            body: "Personal details are replaced before any test runs. The original data stays in your cloud.",
          },
          {
            title: 'Test',
            body: 'Checkout, upgrades and seat changes run with many users at once.',
          },
        ],
      },
    ],
    related: [
      {
        href: LINKS.sqlWorkloads,
        title: 'Database tests',
        description: 'How to test database changes before you deploy.',
      },
      {
        href: LINKS.requestDemo,
        title: 'Request a demo',
        description: 'See how Antifailure would test it in a demo with the founder.',
      },
      ALL_USE_CASES,
    ],
  },
  {
    slug: 'fintech',
    name: 'Fintech',
    icon: 'fintech',
    card: 'Test payment flows and check your ledger with a local Stripe simulator.',
    tags: ['Stripe offline', 'Blocked by default'],
    cardPlate: 'receipt-tape',
    title: 'Test billing changes before money moves',
    subtitle:
      'Test payment flows with masked account data and a local Stripe simulator. Check that every ledger entry is what you expect.',
    heroPlate: 'packet-path',
    heroAlt:
      'A POST /checkout request passes the copied app and the network gateway, lands in the local Stripe simulator, and is refused at api.stripe.com',
    intro:
      'Find duplicate charges, missed events, and inconsistent balances before you deploy. No real money moves.',
    tableHead: ['Fintech', 'How Antifailure handles it'],
    sections: [
      {
        id: 'payment-integrations',
        title: 'Run the payment flow inside your test environment',
        plate: 'host-mode-matrix',
        layout: 'table',
        items: [
          {
            title: 'You set a rule for each API',
            body: 'Block it, allow it, or replace it with a mock. The rules are in antifailure.yaml.',
          },
          {
            title: 'Everything else is blocked',
            body: 'If your code calls a payment API you have not listed, the call is stopped.',
          },
          {
            title: 'Every call is logged',
            body: 'You can see each call your app made and why it was allowed or blocked.',
          },
        ],
      },
      {
        id: 'containment',
        title: 'Check the result across your services',
        plate: 'twin-live-split',
        items: [
          {
            title: 'Compare with your last version',
            body: 'Antifailure runs both versions on the same data and shows what changed in the responses and the database.',
          },
          {
            title: 'Safe rollbacks',
            body: 'Check that your last release can still read the new schema.',
          },
          {
            title: 'Your billing workflows',
            body: 'Describe the payment and subscription flows that matter to you.',
          },
        ],
      },
      {
        id: 'request-evidence',
        title: 'See what happened to every outside call',
        plate: 'receipt-tape',
        items: [
          {
            title: 'Check each call',
            body: 'See whether it was blocked, mocked or allowed.',
          },
          {
            title: 'Read the messages',
            body: 'Open the emails and webhooks your app tried to send.',
          },
          {
            title: 'Block unknown hosts',
            body: 'A new API stays blocked until you add a rule for it.',
          },
        ],
      },
    ],
    related: [
      {
        href: LINKS.egress,
        title: 'Network rules',
        description: 'How to block, mock or allow outside calls.',
      },
      {
        href: '/product',
        title: 'Product overview',
        description: 'How a run works from start to finish.',
      },
      ALL_USE_CASES,
    ],
  },
  {
    slug: 'marketplaces',
    name: 'Marketplaces',
    icon: 'marketplaces',
    card: 'Test matching, notifications, and settlement with services and workers running together.',
    tags: ['Workers', 'Webhooks caught'],
    cardPlate: 'dual-write-board',
    title: 'Test the whole order flow, including the workers',
    subtitle:
      'Run your services, workers and queues together in a copy of your app. Test retries and repeat orders.',
    heroPlate: 'sequence-diagram',
    heroAlt:
      'A sequence across web, queue, worker and partner lanes: listings.created and matching.worker pass, the call to api.partners.test is denied',
    intro: 'Check matching, notifications, and settlement before releasing a change.',
    tableHead: ['Marketplaces', 'How Antifailure handles it'],
    sections: [
      {
        id: 'background-jobs',
        title: 'Test background jobs before you deploy',
        lead: 'Many order bugs depend on timing.',
        plate: 'queue-waterfall',
        layout: 'table',
        items: [
          {
            title: 'A real queue',
            body: 'Your queue runs inside the copy. No production messages are copied.',
          },
          {
            title: 'Webhooks stay inside',
            body: 'Webhooks to real partners are blocked and logged.',
          },
          {
            title: 'Impatient users',
            body: 'Test what happens when someone submits the same order twice.',
          },
        ],
      },
      {
        id: 'both-sides',
        title: 'Copy buyers, sellers and orders together',
        plate: 'two-sided-market',
        items: [
          {
            title: 'Both sides of the market',
            body: 'Buyers and sellers are copied together, so matching has something to work with.',
          },
          {
            title: 'Run the workers',
            body: 'Matching, notifications and settlement run on queues inside the copy.',
          },
          {
            title: 'Partner APIs',
            body: 'Choose which partner APIs to mock and which to block.',
          },
        ],
      },
      {
        id: 'compare',
        title: 'Catch missed matches and inconsistent order state',
        plate: 'dual-write-board',
        items: [
          {
            title: 'Rolling deploys',
            body: 'Test your last release on the new schema.',
          },
          {
            title: 'Duplicate events',
            body: 'Check outcomes after background jobs finish.',
          },
          {
            title: 'Compare',
            body: "See how the database differs from your last version.",
          },
        ],
      },
    ],
    related: [
      {
        href: LINKS.load,
        title: 'Load testing',
        description: "Send traffic based on your real access logs.",
      },
      {
        href: LINKS.egress,
        title: 'Network rules',
        description: 'How to block or mock partner APIs.',
      },
      ALL_USE_CASES,
    ],
  },
  {
    slug: 'devtools',
    name: 'Developer tools',
    icon: 'devtools',
    card: 'Inspect locks, rewrites, and query plans before a schema change reaches users.',
    tags: ['Locks', 'Rewrites', 'Plans'],
    cardPlate: 'query-plan-tree',
    title: 'Test schema changes at the scale your users depend on',
    subtitle:
      'See how a migration behaves on realistic Postgres data. Measure locks, blocked sessions, table rewrites, and query plan changes.',
    heroPlate: 'query-plan-tree',
    heroAlt:
      'The same query planned twice: an Index Scan at 12ms on the baseline, a Seq Scan over 12.4M rows at 410ms on the candidate',
    intro:
      'Run schema changes on tables as large as the ones in production, and see the results before you merge.',
    tableHead: ['Developer tools', 'How Antifailure handles it'],
    sections: [
      {
        id: 'large-tables',
        title: 'Change large tables safely',
        lead: 'Your users notice slow queries right away.',
        plate: 'lock-wait-chain',
        layout: 'table',
        items: [
          {
            title: 'Large tables',
            body: 'Find locks and table rewrites that a small test database never shows.',
          },
          {
            title: 'Query plans',
            body: 'Find queries that get slower with real data sizes.',
          },
        ],
      },
      {
        id: 'postgres-testing',
        title: 'Inspect the database behind your application',
        plate: 'expand-contract',
        items: [
          {
            title: 'Measure the migration',
            body: 'Run each statement on a masked copy and see what it locks and how long it takes.',
          },
          {
            title: 'Built for Postgres',
            body: 'Check query plans and locks with realistic row counts.',
          },
          {
            title: 'Review test coverage',
            body: 'See which parts of your stack ran and which checks need more setup.',
          },
        ],
      },
      {
        id: 'before-deployment',
        title: 'Know the effect before you deploy',
        plate: 'lock-hold-strip',
        items: [
          {
            title: 'Lock duration',
            body: 'See how long each table was locked and whether other queries waited.',
          },
          {
            title: 'Old and new versions together',
            body: 'Check that the old version of your app still works after the schema changes.',
          },
        ],
      },
    ],
    related: [
      {
        href: LINKS.sqlWorkloads,
        title: 'Database tests',
        description: 'How to test locks, rewrites and query plans.',
      },
      {
        href: LINKS.load,
        title: 'Load testing',
        description: "Send realistic traffic to your change.",
      },
      ALL_USE_CASES,
    ],
  },
];

export const getVertical = (slug) => VERTICALS.find((v) => v.slug === slug);

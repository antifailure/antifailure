import LINKS from '@/constants/links';

/*
 * Antifailure's use-case content (www/components/pages/solutions/*.tsx and
 * www/lib/routes.ts), arranged for Neon's use-case template: an illustrated
 * hero, an intro, a summary table, then one h2 per Antifailure feature row.
 */

export const HUB = {
  label: 'Use cases',
  heading: 'Test the changes your business depends on',
  lead: 'From subscription upgrades to background workers, Antifailure gives each change an isolated environment and a result your team can inspect.',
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
      'Rehearse schema changes and account workflows on a masked copy of your data. Keep tenant relationships and unusual billing states in your tests.',
    heroPlate: 'subset-notebook',
    heroAlt:
      'A subscriptions subset: two orgs masked, one dropped with its children, a past-due subscription and an open invoice kept, with the sanitization evidence below',
    intro:
      'Test migrations, subscriptions, and account changes with masked tenant data. Checkout and seat changes run against sanitized accounts.',
    tableHead: ['B2B SaaS', 'How Antifailure handles it'],
    sections: [
      {
        id: 'sanitized-accounts',
        title: 'Checkout and seat changes against sanitized accounts',
        plate: 'deploy-cadence',
        layout: 'table',
        items: [
          {
            title: 'Tenant-shaped state',
            body: 'Referential subsets of accounts, seats, and billing without production identities.',
          },
          {
            title: 'Checkout and upgrades',
            body: 'Critical workflows under production-shaped concurrency.',
          },
          {
            title: 'Schema coexistence',
            body: 'Old application instances still running while the new column lands.',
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
            body: 'Bring those checks into one environment and review the result on your pull request.',
          },
          {
            title: 'Old + new',
            body: 'Run the previous release against the new schema to catch incompatible reads before deployment.',
          },
        ],
      },
      {
        id: 'the-run',
        title: 'Pass, warning, or block on the pull request, then destroy the twin',
        plate: 'twin-run',
        items: [
          {
            title: 'Restore',
            body: 'The subset comes back first, so every step after it runs against rows that still join.',
          },
          {
            title: 'Mask',
            body: "Identifiers are replaced before anything reads them, and the raw snapshot never leaves the customer's cloud.",
          },
          {
            title: 'Exercise',
            body: 'Checkout, upgrades, and seat changes at production-shaped concurrency.',
          },
        ],
      },
    ],
    related: [
      {
        href: LINKS.sqlWorkloads,
        title: 'SQL workloads',
        description: 'How database changes are exercised before deployment.',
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
    card: 'Rehearse payment flows and inspect ledger results with a local Stripe simulator.',
    tags: ['Stripe offline', 'Fail closed'],
    cardPlate: 'receipt-tape',
    title: 'Rehearse billing changes before money moves',
    subtitle:
      'Test payment flows with masked account data and a local Stripe simulator. Check the resulting ledger entries against your expected outcomes.',
    heroPlate: 'packet-path',
    heroAlt:
      'A POST /checkout request passes the twin app and the egress proxy, lands in the local Stripe simulator, and is refused at api.stripe.com',
    intro:
      'Find duplicate charges, missed events, and inconsistent balances in an isolated run, with no live money movement.',
    tableHead: ['Fintech', 'How Antifailure handles it'],
    sections: [
      {
        id: 'payment-integrations',
        title: 'Run the payment flow inside your test environment',
        plate: 'host-mode-matrix',
        layout: 'table',
        items: [
          {
            title: 'The mode is set per host',
            body: 'block, allow, capture, mock, emulate, sandbox or synth, written against the host in antifailure.yaml.',
          },
          {
            title: 'Nothing leaves without a rule',
            body: 'Egress defaults to block, so a processor nobody configured is refused on its first run rather than passed through.',
          },
          {
            title: 'The ledger records the decision',
            body: 'Each attempt is stored with the mode that decided it, so the reason a request never left is readable afterwards.',
          },
        ],
      },
      {
        id: 'containment',
        title: 'Check the result across your services',
        plate: 'twin-live-split',
        items: [
          {
            title: 'Ledger comparison',
            body: 'The oracle compares writes, events, and third-party effects against baseline.',
          },
          {
            title: 'Irreversible writes',
            body: 'Test whether the previous release can still read the updated schema.',
          },
          {
            title: 'Your billing workflows',
            body: 'Define the payment and subscription journeys that matter to your team.',
          },
        ],
      },
      {
        id: 'request-evidence',
        title: 'See how every gateway request was handled',
        plate: 'receipt-tape',
        items: [
          {
            title: 'Inspect the decision',
            body: 'Review whether each request was blocked, captured, simulated, or allowed by policy.',
          },
          {
            title: 'Capture notifications',
            body: 'Read captured messages and inspect webhook payloads during the test.',
          },
          {
            title: 'Block unknown hosts',
            body: 'New destinations remain blocked until you configure how they should behave.',
          },
        ],
      },
    ],
    related: [
      {
        href: LINKS.egress,
        title: 'Egress',
        description: 'How external calls are denied or simulated.',
      },
      {
        href: '/product',
        title: 'Product overview',
        description: 'How a contained run is created and checked.',
      },
      ALL_USE_CASES,
    ],
  },
  {
    slug: 'marketplaces',
    name: 'Marketplaces',
    icon: 'marketplaces',
    card: 'Test matching, notifications, and settlement with services and workers running together.',
    tags: ['Workers', 'Webhooks captured'],
    cardPlate: 'dual-write-board',
    title: 'Test the whole order flow, including the workers',
    subtitle:
      'Run services, workers, and queues together in an isolated environment. Exercise retries and repeat submissions with workflows your team defines.',
    heroPlate: 'sequence-diagram',
    heroAlt:
      'A sequence across web, queue, worker and partner lanes: listings.created and matching.worker pass, the call to api.partners.test is denied',
    intro: 'Check matching, notifications, and settlement before releasing a change.',
    tableHead: ['Marketplaces', 'How Antifailure handles it'],
    sections: [
      {
        id: 'background-jobs',
        title: 'Give background jobs a place in your pre-deploy checks',
        lead: 'Timing is the bug.',
        plate: 'queue-waterfall',
        layout: 'table',
        items: [
          {
            title: 'Queues in the twin',
            body: 'The broker runs in the twin, with its topics and consumer groups created in its own image and no production messages copied.',
          },
          {
            title: 'Webhook containment',
            body: 'Production partner webhooks are blocked and written to the attempted-effect ledger.',
          },
          {
            title: 'Retry personas',
            body: 'Impatient users and API clients become deterministic scenarios.',
          },
        ],
      },
      {
        id: 'both-sides',
        title: 'Buyers, sellers, listings, and in-flight orders as a referential subset',
        plate: 'two-sided-market',
        items: [
          {
            title: 'Both sides of the market',
            body: 'Buyers and sellers restored together, so a match has something to match against.',
          },
          {
            title: 'Run the workers',
            body: 'Matching, notify, and settle against clone-local queues.',
          },
          {
            title: 'Contain partners',
            body: 'Each partner host carries its own mode in the manifest, so the ones the twin simulates and the ones it refuses are written down rather than assumed.',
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
            body: 'Test the previous release against the updated schema.',
          },
          {
            title: 'Duplicate events',
            body: 'Check outcomes after background jobs finish.',
          },
          {
            title: 'Compare',
            body: "The oracle diffs the twin's writes against the baseline run.",
          },
        ],
      },
    ],
    related: [
      {
        href: LINKS.load,
        title: 'Load testing',
        description: "Traffic shaped like production's access log.",
      },
      {
        href: LINKS.egress,
        title: 'Egress',
        description: 'How partner webhooks stay contained.',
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
      'Schema changes on large tables are rehearsed at production row counts. Review the findings before merging your pull request.',
    tableHead: ['Developer tools', 'How Antifailure handles it'],
    sections: [
      {
        id: 'large-tables',
        title: 'Large tables plus frequent schema change',
        lead: 'Users notice p99 immediately.',
        plate: 'lock-wait-chain',
        layout: 'table',
        items: [
          {
            title: 'Large tables',
            body: 'Exclusive locks and rewrites that never show up on a laptop database.',
          },
          {
            title: 'Query plans',
            body: 'Plan regressions under production-shaped volume.',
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
            body: 'Run each pending statement against a masked database branch and record its impact.',
          },
          {
            title: 'Postgres first',
            body: 'Check query plans and lock duration at realistic row counts.',
          },
          {
            title: 'Review test coverage',
            body: 'See which parts of your stack ran and which checks need more setup.',
          },
        ],
      },
      {
        id: 'before-deployment',
        title: 'Locks, plans, and release compatibility before deployment',
        plate: 'lock-hold-strip',
        items: [
          {
            title: 'Lock duration',
            body: 'The strongest mode held per table, how long it was held, and whether another session waited on it.',
          },
          {
            title: 'Schema coexistence',
            body: 'Whether old instances can still read the new schema shows up here first.',
          },
        ],
      },
    ],
    related: [
      {
        href: LINKS.sqlWorkloads,
        title: 'SQL workloads',
        description: 'Locks, rewrites, plans, lint.',
      },
      {
        href: LINKS.load,
        title: 'Load testing',
        description: "Production's route mix against the branch.",
      },
      ALL_USE_CASES,
    ],
  },
];

export const getVertical = (slug) => VERTICALS.find((v) => v.slug === slug);

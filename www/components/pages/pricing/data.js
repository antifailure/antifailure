import { FREE_PLAN as FREE_PLAN_FACTS, members } from '@/lib/plan-facts';
import { REPO_URL } from '@/lib/site';

// What /pricing says, in one place.
//
// THE NUMBERS ARE NOT TYPED HERE. The member limits and the three free plan
// limits come from lib/plan-facts.ts, which web/apps/api/test/plan-facts.test.ts
// holds against the code that enforces them, so this page cannot drift from
// the control plane by somebody retyping a number. The redesign this page wears
// carried its own copies of those numbers; they are gone.
//
// ONE BAND ABOVE TEAM, AND IT IS CALLED ENTERPRISE. The page once named a
// Growth band that nothing behind it has ever had. The control plane sells
// exactly two paid plans: `PaidPlan = "team" | "enterprise"` in
// web/apps/api/src/billing/plans.ts, `PLAN_QUOTAS` in limits.ts knows free,
// team and enterprise, and the only two prices an operator can configure are
// AF_STRIPE_PRICE_TEAM and AF_STRIPE_PRICE_ENTERPRISE. A third name on a
// pricing page is a plan a reader can ask to buy and nobody can sell.

const QUICKSTART = '/docs/getting-started/quickstart';

const MEMBERS = {
  free: members('free'),
  team: members('team'),
  enterprise: members('enterprise'),
};

export const CTA = {
  // The filled action on the old page, because it is the only plan a visitor
  // can start without somebody else's permission.
  community: { url: QUICKSTART, text: 'Start the quickstart' },
  team: { url: '/request-demo', text: 'Request a demo' },
  // The calendar on /contact, which is the one route on the site that reaches
  // a person on a known day.
  enterprise: { url: '/contact#book', text: 'Talk to us' },
};

export const PLANS = [
  {
    planId: 'community',
    type: 'Community',
    title: '$0',
    period: 'Local engine, forever',
    subtitle: 'The open-source engine on your own infrastructure.',
    button: CTA.community,
    features: [
      {
        title: 'Engine',
        features: [
          'MIT licensed, installed with one command',
          'Docker Compose and basic Postgres support',
          'The MCP server, <code>af mcp</code>, for a coding agent',
          'Bring-your-own infrastructure and model keys',
          'Inspectable agent, sanitization, egress, and cleanup',
          'No account and no key. Your cloud, your credentials',
        ],
      },
    ],
  },
  {
    planId: 'team',
    type: 'Team',
    title: '$500',
    period: 'Per month, one organization',
    subtitle: 'Shared reporting and coordination for your team.',
    highlighted: true,
    button: CTA.team,
    features: [
      {
        title: 'Hosted control plane',
        features: [
          'Flat platform fee per organization, not per person',
          `Up to ${MEMBERS.team} members, counting invitations not yet accepted`,
          'Included run credits for deployment twins',
          'Usage for environment minutes, data volume, and workload execution',
          'Run test environments in your own cloud',
          'Pull-request checks and aggregated reports across repositories',
        ],
      },
    ],
  },
  {
    planId: 'enterprise',
    type: 'Enterprise',
    badge: 'Illustrative',
    title: '$2,000 to $8,000',
    period: 'Per month, Enterprise band',
    secondary: {
      label: 'Annual contract',
      value: '$30,000 to $250,000+',
      hint: 'Scale, governance, and where environments run',
    },
    subtitle: 'More repositories, organization policy, and the controls enterprises buy.',
    button: CTA.enterprise,
    // Two lines of this list once sold things nothing behind the page does.
    // "Fleet management and premium connectors": fleet is the vendor's own
    // operator surface, which no customer can reach. Single sign-on and SCIM
    // replace it because they are what the enterprise edition really adds, and
    // they live in ee/web/server, which the hosted control plane does not run,
    // so the line says where they are. Residency is real for environments,
    // through the allowed_regions policy, and is not a property of the hosted
    // control plane, which runs in one region.
    features: [
      {
        title: 'Scale and governance',
        features: [
          'More repositories, volume, and peak workload',
          `Up to ${MEMBERS.enterprise} members, counting invitations not yet accepted`,
          'Organization-wide release policy',
          'Residency, so environments run only in the regions you name',
          'Single sign-on and SCIM, in the enterprise edition you run',
          'Discuss support and service-level requirements',
        ],
      },
    ],
  },
];

// Comparison table. Columns: Community (the local engine), Team, Enterprise.
// Rows exist only where every cell is stated by the source.
export const TABLE = {
  headings: {
    feature: '',
    community: { label: 'Community', price: '<span>$0</span> local engine, forever' },
    team: { label: 'Team', price: '<span>$500</span> per month' },
    enterprise: { label: 'Enterprise', price: '<span>$2,000 to $8,000</span> per month' },
  },
  cols: [
    { rows: '1', feature: 'Plan' },
    {
      rows: '3',
      feature: { title: 'Price' },
      community: '$0<span>Runs on your own compute</span>',
      team: '$500 per month<span>Flat platform fee per organization, plus usage</span>',
      enterprise: '$2,000 to $8,000 per month<span>Illustrative band. Contact us for a quote</span>',
    },
    {
      rows: '3',
      feature: { title: 'Annual contract' },
      community: false,
      team: false,
      enterprise: '$30,000 to $250,000+<span>Scale, governance, and where environments run</span>',
    },
    {
      rows: '3',
      feature: {
        title: 'Organization members',
        subtitle: 'Counts invitations not yet accepted',
      },
      community: `${MEMBERS.free}<span>On the free hosted plan</span>`,
      team: MEMBERS.team,
      enterprise: MEMBERS.enterprise,
    },
    { rows: '1', feature: 'Engine' },
    {
      rows: '2',
      feature: { title: 'Open-source engine', subtitle: 'MIT licensed' },
      community: true,
      team: true,
      enterprise: true,
    },
    {
      rows: '2',
      feature: { title: 'MCP server', subtitle: 'af mcp, started locally' },
      community: true,
      team: true,
      enterprise: true,
    },
    {
      rows: '2',
      feature: { title: 'Test environments in your own cloud' },
      community: true,
      team: true,
      enterprise: true,
    },
    { rows: '1', feature: 'Hosted control plane' },
    {
      rows: '3',
      feature: { title: 'Usage', subtitle: { text: 'What is metered', href: '#usage' } },
      community: 'Your own compute',
      team: 'Included run credits<span>Then environment minutes, data volume, and workload execution</span>',
      enterprise: 'More repositories, volume, and peak workload',
    },
    {
      rows: '2',
      feature: { title: 'Aggregated reports', subtitle: 'Across repositories' },
      community: false,
      team: true,
      enterprise: true,
    },
    { rows: '1', feature: 'Governance' },
    {
      rows: '2',
      feature: { title: 'Organization-wide release policy' },
      community: false,
      team: false,
      enterprise: true,
    },
    {
      rows: '3',
      feature: { title: 'Residency', subtitle: 'Environments run only in the regions you name' },
      community: false,
      team: false,
      enterprise: true,
    },
    {
      rows: '2',
      feature: { title: 'Single sign-on and SCIM' },
      community: false,
      team: false,
      enterprise: 'Included<span>In the enterprise edition you run</span>',
    },
    {
      rows: '2',
      feature: { title: 'Support and service levels' },
      community: false,
      team: false,
      enterprise: 'Discussed with you',
    },
  ],
};

// lib/plan-facts.ts FREE_PLAN, the numbers the control plane enforces, in the
// order the page reads them.
export const FREE_PLAN = Object.values(FREE_PLAN_FACTS).map(({ label, value, unit, body }) => ({
  label,
  value: String(value),
  unit,
  body,
}));

export const VALUE_METRICS = [
  ['Applications protected.', 'The services and databases included in each test environment.'],
  ['Deployment runs.', 'Safety validations attached to a pull request or release.'],
  ['Environment execution.', 'Minutes the twin is provisioned, exercised, and destroyed.'],
  ['Data volume.', 'Sanitized, referential state restored inside your boundary.'],
  ['Peak workload.', 'Traffic volume and concurrency during a test.'],
  [
    'Governance and support.',
    'Policy scope, the regions environments may run in, and response level.',
  ],
];

export const FAQ = [
  {
    question: 'Is the MCP server free?',
    id: 'mcp',
    initialState: 'open',
    answer:
      '<p>Yes. The MCP server is included in the MIT-licensed engine. Your coding agent starts it locally with <code>af mcp</code>; no Antifailure account or subscription is required.</p>',
  },
  {
    question: 'Do I need an account to use Antifailure?',
    id: 'account',
    answer: `<p>No. The <a href="${QUICKSTART}">quickstart</a> goes from an empty machine to a running environment with no account and no sign-up. An account exists only for the hosted control plane, which coordinates environments across a team. Anybody can create one with a GitHub sign-in, and it needs no card and no invitation.</p>`,
  },
  {
    question: 'Is the engine really open source?',
    id: 'open-source',
    answer: `<p>Yes, under the <a href="${REPO_URL}/blob/main/LICENSING.md">MIT license</a>. Everything outside the ee directory is MIT, which is the engine, the command line interface, the masking, the egress gateway, the reports and the MCP server. The ee directory is public source under a separate enterprise license and running it needs a license key.</p>`,
  },
  {
    question: 'How many people can be in my organization?',
    id: 'members',
    answer: `<p>${MEMBERS.free} on the free plan, ${MEMBERS.team} on Team, and ${MEMBERS.enterprise} on Enterprise. The count is members plus invitations that have been sent and not yet accepted, because an invitation nobody has accepted is still holding the place.</p><p>There is nothing to buy here and no per person price: the plan decides the number, so an organization is never charged per head for a limit it already has. Reaching it refuses the next invitation, names what you are holding, and removes nobody.</p>`,
  },
  {
    question: 'What happens when a free limit is reached?',
    id: 'free-plan-limits',
    answer:
      '<p>You cannot create another environment until capacity is available or the limit is increased. Existing environments keep running.</p>',
  },
  {
    question: 'Can I run the control plane myself?',
    id: 'self-host',
    answer:
      '<p>Yes. The control plane is in the same repository and the self-hosting documentation covers it. The three numbers above are the defaults it ships with, so an installation you run yourself enforces the same free plan unless its operator moves an organization to another plan or edits the numbers.</p>',
  },
  {
    question: 'What is an environment-hour?',
    id: 'environment-hour',
    answer:
      '<p>One environment running for one hour. Two environments running for thirty minutes each also use one environment-hour.</p>',
  },
];

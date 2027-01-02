import LINKS from '@/constants/links';

/*
 * The use cases, in words somebody outside the team understands. Every cell is
 * something Antifailure does today, and `shot` names a drawing in
 * components/home/stack/Shot.tsx. Every page has drawings of its own; the index shows one from each.
 */

export const HUB = {
  heading: 'What can go wrong in your app?',
  lead: 'See how to test a plan upgrade, a payment, an order or a database change on a copy of your app.',
};

const ALL_USE_CASES = {
  href: '/solutions',
  title: 'All use cases',
  description: 'Business software, payments, marketplaces and developer tools.',
};

export const VERTICALS = [
  {
    slug: 'saas',
    name: 'Business software',
    card: 'Check that customers can still sign in after a plan change.',
    cardShot: 'saasSeats',
    title: 'Test plan changes on existing accounts.',
    subtitle:
      'A new test account may not have an overdue bill or an older plan. Try your change on copies of accounts that do.',
    top: [
      {
        title: 'Check the account data first.',
        text: 'Keep the old plans and unpaid bills you need for the test. Check for personal details that the replacement rules missed.',
        shot: 'saasBadge',
        alt: 'A white name badge becomes a green one with its details covered.',
      },
      {
        title: 'Test an upgrade.',
        text: 'AI agents sign in, upgrade a plan and add a teammate, on every change.',
        shot: 'saasSeats',
        alt: 'An agent adds a green chair for a new teammate.',
      },
    ],
    section: {
      id: 'checks',
      title: 'Can customers still use their accounts?',
      lead: 'Check access, billing and delays during an update.',
      cells: [
        { title: 'Upgrades that fail.', text: 'Checkout, seats and plan changes are tried with many people at once.', shot: 'saasSteps' },
        { title: 'Customers who can see each other’s data.', text: 'We check that one account can never open what belongs to another.', shot: 'saasRooms' },
        { title: 'Updates that freeze the app.', text: 'Some database changes make everyone wait. You see which ones, and for how long.', shot: 'saasHourglass' },
        { title: 'Old and new versions running together.', text: 'For a moment the old and new versions run together. We check that both still work.', shot: 'saasBridges' },
      ],
    },
    related: [
      { href: LINKS.agents, title: 'How agents test', description: 'Describe a task, and an agent does it.' },
      { href: LINKS.securityChecks, title: 'What we look for in your code', description: 'Leaked keys, and accounts that are not kept apart.' },
      ALL_USE_CASES,
    ],
  },
  {
    slug: 'fintech',
    name: 'Payments and finance',
    card: 'Try checkout and renewals without charging a card.',
    cardShot: 'finVault',
    title: 'Test payments without moving any money.',
    subtitle:
      'Run checkout on a copy of your app with a simulated payment service instead of a real bank.',
    top: [
      {
        title: 'Bank connections are blocked by default.',
        text: 'Calls to banks and payment companies are blocked unless you allow them.',
        shot: 'finVault',
        alt: 'A closed vault with coins beside it.',
      },
      {
        title: 'Simulate Stripe offline.',
        text: 'It handles checkout, subscriptions, renewals and cancellations, even without internet access.',
        shot: 'finReader',
        alt: 'An agent stands behind a card reader.',
      },
    ],
    section: {
      id: 'checks',
      title: 'What happens if a payment repeats?',
      lead: 'Check the charges, account balances and requests your app sends.',
      cells: [
        { title: 'People charged twice.', text: 'Test what happens when someone presses pay twice, or a message arrives twice.', shot: 'finTwice' },
        { title: 'Balances that do not add up.', text: 'Set a rule like “debits must equal credits”. Antifailure checks it after each change.', shot: 'finScale' },
        { title: 'What changed since last time.', text: 'Your old and new versions run on the same data, and you see every difference.', shot: 'finLedgers' },
        { title: 'Where every call went.', text: 'You get a list of each call your app tried to make, and whether it was stopped.', shot: 'finCalls' },
      ],
    },
    related: [
      { href: LINKS.egress, title: 'How calls are blocked', description: 'Choose what a test may reach.' },
      { href: '/security', title: 'Security', description: 'How we handle a security report.' },
      ALL_USE_CASES,
    ],
  },
  {
    slug: 'marketplaces',
    name: 'Marketplaces',
    card: 'Test buyers, sellers and orders together.',
    cardShot: 'mktStall',
    title: 'Test both sides of your marketplace at once.',
    subtitle:
      'Place an order on a copy of your marketplace. Check the payment, the message to the seller and the payout.',
    top: [
      {
        title: 'Buyers and sellers together.',
        text: 'The copy includes buyer and seller accounts and their orders.',
        shot: 'mktStall',
        alt: 'A seller behind a market stall, with buyers in front of it.',
      },
      {
        title: 'Test background jobs.',
        text: 'Matching, messages and payouts run in the background of the copy, as they do in your app.',
        shot: 'mktShelves',
        alt: 'An agent takes a parcel from the shelves of a storeroom.',
      },
    ],
    section: {
      id: 'checks',
      title: 'What happens when orders overlap?',
      lead: 'Many order bugs only show up when things happen at the same time.',
      cells: [
        { title: 'The same order, twice.', text: 'Test what happens when someone presses the button again.', shot: 'mktTwice' },
        { title: 'Orders that get stuck.', text: 'Tell us how a finished order should look. You see the ones that stopped halfway.', shot: 'mktStuck' },
        { title: 'A busy day.', text: 'We send the kind of traffic your real app gets and show you what slows down.', shot: 'mktStreet' },
        { title: 'Review outgoing messages.', text: 'Choose which messages to save in the test inbox instead of sending them to partners. Blocking a request alone doesn’t save its contents.', shot: 'mktMail' },
      ],
    },
    related: [
      { href: LINKS.load, title: 'How speed is tested', description: 'Traffic based on what your app really gets.' },
      { href: LINKS.egress, title: 'How calls are blocked', description: 'Keep tests away from your partners.' },
      ALL_USE_CASES,
    ],
  },
  {
    slug: 'devtools',
    name: 'Developer tools',
    card: 'Find slow pages and database updates that block requests.',
    cardShot: 'devRoad',
    title: 'Did your update slow the app down?',
    subtitle:
      'Compare page speeds before and after a change. Check whether the old version still works with the updated database.',
    top: [
      {
        title: 'Test with a full database.',
        text: 'A change can be quick on a small test database and stop everything on yours. The copy can be as big as yours.',
        shot: 'devSize',
        alt: 'A tiny pile of data beside an enormous one.',
      },
      {
        title: 'Your coding agent can run it.',
        text: 'Claude Code, Cursor and Codex can test their own work and fix what they broke.',
        shot: 'devTerminal',
        alt: 'An agent beside a terminal window with a check mark.',
      },
    ],
    section: {
      id: 'checks',
      title: 'What changed after the update?',
      lead: 'You see what slowed down, and by how much.',
      cells: [
        { title: 'Changes that block everyone.', text: 'You see what was blocked, for how long, and which line of the change did it.', shot: 'devRoad' },
        { title: 'Pages that got slower.', text: 'We compare before and after, and point at the part that slowed down.', shot: 'devBars' },
        { title: 'Old versions still in use.', text: 'We check that your last version still works after the database changes.', shot: 'devOld' },
        { title: 'What was not tested.', text: 'You see which parts ran and which still need setting up.', shot: 'devList' },
      ],
    },
    related: [
      { href: LINKS.insights, title: 'How data changes are tested', description: 'What we measure while a change runs.' },
      { href: LINKS.mcp, title: 'Connect your agent', description: 'Let it test its own work.' },
      ALL_USE_CASES,
    ],
  },
];

export const getVertical = (slug) => VERTICALS.find((v) => v.slug === slug);

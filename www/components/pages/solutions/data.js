import LINKS from '@/constants/links';

/*
 * The use cases, in words somebody outside the team understands. Every cell is
 * something Antifailure does today, and `shot` names a drawing in
 * components/home/stack/Shot.tsx. Every page has drawings of its own; the index shows one from each.
 */

export const HUB = {
  heading: 'See what it does for a team like yours.',
  lead: 'Every team fears a different bug. Antifailure tries each change on a copy of your app and looks for the ones that would hurt you most.',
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
    card: 'Change plans, seats and accounts without locking a customer out.',
    cardShot: 'saasSeats',
    title: 'Change your app without breaking an account.',
    subtitle:
      'Your oldest customers have the strangest accounts. Antifailure tries every change on a copy of them, before it reaches the real ones.',
    top: [
      {
        title: 'Real accounts, fake names.',
        text: 'Old plans, unpaid bills and half-finished sign-ups are all in the copy. The personal details are not.',
        shot: 'saasBadge',
        alt: 'A white name badge becomes a green one with its details covered.',
      },
      {
        title: 'Used like the real app.',
        text: 'AI agents sign in, upgrade a plan and add a teammate, on every change.',
        shot: 'saasSeats',
        alt: 'An agent adds a green chair for a new teammate.',
      },
    ],
    section: {
      id: 'checks',
      title: 'What you find out before your customers do.',
      lead: 'These are the bugs that a small test account never shows.',
      cells: [
        { title: 'Upgrades that fail.', text: 'Checkout, seats and plan changes are tried with many people at once.', shot: 'saasSteps' },
        { title: 'Customers who can see each other’s data.', text: 'We check that one account can never open what belongs to another.', shot: 'saasRooms' },
        { title: 'Updates that freeze the app.', text: 'Some database changes make everyone wait. You see which ones, and for how long.', shot: 'saasHourglass' },
        { title: 'A rough switch to the new version.', text: 'For a moment the old and new versions run together. We check that both still work.', shot: 'saasBridges' },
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
    card: 'Change how money moves without moving any.',
    cardShot: 'finVault',
    title: 'Test payments without moving any money.',
    subtitle:
      'Antifailure runs your whole payment flow on a closed-off copy of your app. No real card is charged, and no real customer is told.',
    top: [
      {
        title: 'Nothing gets out.',
        text: 'Calls to banks and payment companies are blocked unless you allow them.',
        shot: 'finVault',
        alt: 'A closed vault with coins beside it.',
      },
      {
        title: 'A stand-in for Stripe.',
        text: 'It handles checkout, subscriptions, renewals and cancellations, even without internet access.',
        shot: 'finReader',
        alt: 'An agent stands behind a card reader.',
      },
    ],
    section: {
      id: 'checks',
      title: 'What you find out before money is involved.',
      lead: 'A payment bug is hard to undo. A bug on a copy costs nothing.',
      cells: [
        { title: 'People charged twice.', text: 'Test what happens when someone presses pay twice, or a message arrives twice.', shot: 'finTwice' },
        { title: 'Balances that do not add up.', text: 'Tell us what must always be true about your numbers. We check it on every change.', shot: 'finScale' },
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
      'An order touches a buyer, a seller, a payment and a message. Antifailure runs all of them together on a copy, so you see where one lets the other down.',
    top: [
      {
        title: 'Buyers and sellers together.',
        text: 'Both sides are in the copy, with their orders, so there is something real to match.',
        shot: 'mktStall',
        alt: 'A seller behind a market stall, with buyers in front of it.',
      },
      {
        title: 'The work behind the scenes, too.',
        text: 'Matching, messages and payouts run in the background of the copy, as they do in your app.',
        shot: 'mktShelves',
        alt: 'An agent takes a parcel from the shelves of a storeroom.',
      },
    ],
    section: {
      id: 'checks',
      title: 'What you find out before an order goes wrong.',
      lead: 'Many order bugs only show up when things happen at the same time.',
      cells: [
        { title: 'The same order, twice.', text: 'Test what happens when someone presses the button again.', shot: 'mktTwice' },
        { title: 'Orders that get stuck.', text: 'Tell us how a finished order should look. You see the ones that stopped halfway.', shot: 'mktStuck' },
        { title: 'A busy day.', text: 'We send the kind of traffic your real app gets and show you what slows down.', shot: 'mktStreet' },
        { title: 'Partners left alone.', text: 'Messages to real partners are stopped and kept, so you can read them.', shot: 'mktMail' },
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
    card: 'Ship often to users who notice every slow second.',
    cardShot: 'devRoad',
    title: 'Ship fast to people who notice everything.',
    subtitle:
      'Developers find the slow page and the broken update first. Antifailure finds them before that, on a copy with realistic data.',
    top: [
      {
        title: 'As big as the real thing.',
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
      title: 'What you find out before your users do.',
      lead: 'You get numbers, not a feeling: what slowed down, and by how much.',
      cells: [
        { title: 'Changes that block everyone.', text: 'You see what was blocked, for how long, and which line of the change did it.', shot: 'devRoad' },
        { title: 'Pages that got slower.', text: 'We compare before and after, and point at the part that slowed down.', shot: 'devBars' },
        { title: 'Old versions still in use.', text: 'We check that your last version still works after the database changes.', shot: 'devOld' },
        { title: 'What was not tested.', text: 'You see which parts ran and which still need setting up. We never hide a gap.', shot: 'devList' },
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

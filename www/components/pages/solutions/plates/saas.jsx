import { cn } from '@/utils/cn';

import { Chip, Frame, HeadRow, Mark, TONE_SOLID, TONE_TEXT } from '@/components/pages/solutions/plates/kit';

/* Hero: which rows of a subscriptions subset are masked, kept or dropped. */
const SUBSET = [
  { id: 'org_a8c1', label: 'acme-prod · 12.4k seats', status: 'MASK', tone: 'warn', bar: 72 },
  { id: 'org_n3w2', label: 'northwind · 3.1k seats', status: 'MASK', tone: 'warn', bar: 58 },
  { id: 'org_h91e', label: 'helix · children follow', status: 'DROP', tone: 'block', bar: 12 },
  { id: 'sub_51Hq', label: 'past_due · referential keep', status: 'KEEP', tone: 'pass', bar: 90 },
  { id: 'inv_9f2a', label: 'open invoice · join valid', status: 'KEEP', tone: 'pass', bar: 84 },
];

const EVIDENCE = [
  'Account identifiers replaced inside the customer boundary.',
  'Referential subset of orgs, seats, subscriptions, invoices.',
  'Long-tail and malformed historical seats kept when the parent is kept.',
  'helix dropped. Children follow parent.',
  'Tokens hashed. Live sessions dropped.',
];

export const SubsetNotebook = () => (
  <div className="flex flex-col gap-3">
    <Frame title="subscriptions · peak" meta="5 rows">
      <HeadRow className="grid-cols-[20px_minmax(0,1fr)_52px_72px] md:grid-cols-[minmax(0,1fr)_52px]">
        <span className="md:hidden">#</span>
        <span>Entity</span>
        <span>Policy</span>
        <span className="md:hidden">Cover</span>
      </HeadRow>
      <ul>
        {SUBSET.map((row, i) => (
          <li
            key={row.id}
            className="grid grid-cols-[20px_minmax(0,1fr)_52px_72px] items-center gap-x-3 border-b border-[var(--af-line)] px-4 py-2.5 last:border-b-0 md:grid-cols-[minmax(0,1fr)_52px] md:px-3"
          >
            <span className="font-mono text-[11px] md:text-xs text-gray-new-50 tabular-nums md:hidden">
              {i + 1}
            </span>
            <span className="min-w-0">
              <span className="block truncate text-[14px] leading-snug tracking-extra-tight">
                {row.label}
              </span>
              <span className="block font-mono text-[11px] md:text-xs leading-snug text-gray-new-50">
                {row.id}
              </span>
            </span>
            <Chip tone={row.tone} className="justify-self-start">
              {row.status}
            </Chip>
            <span className="h-1.5 w-full bg-[var(--af-off)] md:hidden" aria-hidden>
              <span className={cn('block h-full', TONE_SOLID[row.tone])} style={{ width: `${row.bar}%` }} />
            </span>
          </li>
        ))}
      </ul>
    </Frame>
    <Frame title="Sanitization evidence" meta="5 checks" bodyClassName="px-4 py-3 md:px-3">
      <ul className="flex flex-col gap-2">
        {EVIDENCE.map((line) => (
          <li key={line} className="flex gap-2.5 text-[13px] leading-snug tracking-extra-tight text-gray-new-30">
            <Mark className="mt-[3px]" />
            <span>{line}</span>
          </li>
        ))}
      </ul>
    </Frame>
  </div>
);

/* Deploys keep climbing while staging drifts further from production. */
const BARS = [28, 36, 44, 40, 62, 70, 88, 76, 92, 84];
const CADENCE = [
  ['Deploys', 'Daily'],
  ['Tenants', 'Rare states'],
  ['Schema', 'Old + new'],
];

export const DeployCadence = () => (
  <Frame title="Deploy cadence vs staging drift" bodyClassName="relative p-4 md:p-3">
    <div className="grid grid-cols-[minmax(0,1fr)_176px] gap-4 md:grid-cols-1">
      <div className="min-w-0">
        <div className="flex h-44 items-end gap-1.5 border-b border-[var(--af-line-strong)] md:h-32" aria-hidden>
          {BARS.map((h, i) => {
            const drop = i > 0 && h < BARS[i - 1] - 8;
            return (
              <span
                key={i}
                className={cn('flex-1', drop ? 'bg-[var(--af-line-strong)]' : 'bg-[var(--af-ink)]')}
                style={{ height: `${h}%` }}
              />
            );
          })}
        </div>
        <div className="mt-2 flex justify-between font-mono text-[10px] text-gray-new-50 uppercase">
          <span>t0</span>
          <span>peak</span>
          <span>now</span>
        </div>
      </div>
      <div className="self-start border border-[var(--af-line)] bg-[var(--af-off)]">
        <div className="border-b border-[var(--af-line)] px-3 py-2 text-[13px] font-medium tracking-extra-tight">
          Daily / weekly
        </div>
        <dl className="px-3 py-1">
          {CADENCE.map(([k, v]) => (
            <div key={k} className="flex justify-between gap-3 py-1.5 text-[13px] tracking-extra-tight">
              <dt className="text-gray-new-40">{k}</dt>
              <dd className="font-medium">{v}</dd>
            </div>
          ))}
        </dl>
      </div>
    </div>
  </Frame>
);

/* The twin keeps every relationship the baseline has. */
const RINGS = [
  { label: 'orgs', sweep: 0.86 },
  { label: 'invoices', sweep: 0.74 },
  { label: 'seats', sweep: 0.92 },
  { label: 'subs', sweep: 0.66 },
];

const TABS = ['Baseline', 'Candidate', 'Twin'];

export const TwinRings = () => (
  <Frame
    title={
      <span className="flex gap-4">
        {TABS.map((tab) => (
          <span
            key={tab}
            className={cn(
              '-my-2 py-[11px]',
              tab === 'Twin'
                ? 'border-b-2 border-[var(--af-green)] text-[var(--af-ink)]'
                : 'text-gray-new-50'
            )}
          >
            {tab}
          </span>
        ))}
      </span>
    }
    meta="4 tables"
    bodyClassName="grid grid-cols-[minmax(0,1fr)_150px] items-center gap-6 p-5 md:grid-cols-1 md:gap-4 md:p-4"
  >
    <svg className="mx-auto block w-full max-w-[280px] md:max-w-[200px]" viewBox="0 0 100 100" aria-hidden>
      {RINGS.map(({ label, sweep }, i) => {
        const r = 44 - i * 7.5;
        const c = 2 * Math.PI * r;
        return (
          <g key={label}>
            <circle cx="50" cy="50" r={r} fill="none" stroke="var(--af-off)" strokeWidth="5" />
            <circle
              cx="50"
              cy="50"
              r={r}
              fill="none"
              stroke={i === 0 ? 'var(--af-ink)' : 'var(--af-green)'}
              strokeOpacity={i === 0 ? 1 : 1 - (i - 1) * 0.25}
              strokeWidth="5"
              strokeDasharray={`${c * sweep} ${c}`}
              transform="rotate(-90 50 50)"
            />
          </g>
        );
      })}
      <text x="50" y="52.5" textAnchor="middle" style={{ fontFamily: 'var(--font-geist-mono), monospace', fontSize: 7, fill: 'var(--af-ink)' }}>
        twin
      </text>
    </svg>
    <ul className="flex flex-col gap-2.5 md:grid md:grid-cols-2">
      {RINGS.map(({ label }, i) => (
        <li key={label} className="flex items-center gap-2.5 text-[13px] tracking-extra-tight">
          <span
            className="size-2.5 shrink-0"
            style={{
              background: i === 0 ? 'var(--af-ink)' : 'var(--af-green)',
              opacity: i === 0 ? 1 : 1 - (i - 1) * 0.25,
            }}
            aria-hidden
          />
          <span className="font-mono text-[12px]">{label}</span>
          <span className={cn('ml-auto font-mono text-[11px] md:text-xs', TONE_TEXT.pass)}>joins</span>
        </li>
      ))}
    </ul>
  </Frame>
);

/* One twin run, step by step, ending in a verdict on the pull request. */
const RUN = [
  { task: 'Restore subset', status: 'Completed', tone: 'pass', at: '00:04' },
  { task: 'Mask identifiers', status: 'Completed', tone: 'pass', at: '00:07' },
  { task: 'Exercise checkout', status: 'In progress', tone: 'warn', at: '00:11' },
  { task: 'Decide on the PR', status: 'Block', tone: 'block', at: '00:18' },
];

export const TwinRun = () => (
  <Frame title="Twin run · subscriptions" meta="4 steps">
    <HeadRow className="grid-cols-[minmax(0,1fr)_96px_44px] md:grid-cols-[minmax(0,1fr)_auto]">
      <span>Task</span>
      <span>Status</span>
      <span className="text-right md:hidden">At</span>
    </HeadRow>
    <ul>
      {RUN.map((row) => (
        <li
          key={row.task}
          className="grid grid-cols-[minmax(0,1fr)_96px_44px] items-center gap-x-3 md:grid-cols-[minmax(0,1fr)_auto] border-b border-[var(--af-line)] px-4 py-3 last:border-b-0 md:px-3"
        >
          <span className="flex min-w-0 items-center gap-2.5">
            <Mark tone={row.tone} />
            <span className="truncate text-[14px] tracking-extra-tight">{row.task}</span>
          </span>
          <Chip tone={row.tone} className="justify-self-start">
            {row.status}
          </Chip>
          <span className="text-right font-mono text-[11px] md:text-xs text-gray-new-50 tabular-nums md:hidden">
            {row.at}
          </span>
        </li>
      ))}
    </ul>
  </Frame>
);

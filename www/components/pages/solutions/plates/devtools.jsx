
import { cn } from '@/utils/cn';

import { Chip, Frame, Mark, Note, TONE_TEXT } from '@/components/pages/solutions/plates/kit';

/* Hero: the same query planned on the baseline and on the candidate. */
const PlanNode = ({ title, rel = null, time, cost, rows = null, tone, child = false }) => (
  <div
    className={cn(
      'relative border bg-[var(--af-paper)] px-3 py-2.5',
      tone === 'block' ? 'border-[#eab8af]' : 'border-[var(--af-line)]',
      child && 'ml-5'
    )}
  >
    <div className="flex items-center justify-between gap-2">
      <span className="truncate text-[13px] font-medium tracking-extra-tight">{title}</span>
      <span className={cn('shrink-0 font-mono text-[12px] tabular-nums', TONE_TEXT[tone])}>{time}</span>
    </div>
    {rel && <div className="mt-0.5 font-mono text-[11px] md:text-xs break-all text-gray-new-50">on {rel}</div>}
    <div className="mt-1.5 flex flex-wrap gap-x-3 font-mono text-[10px] text-gray-new-50">
      <span>cost {cost}</span>
      {rows && <span>rows {rows}</span>}
    </div>
  </div>
);

const PlanColumn = ({ label, tone, children }) => (
  <div className="min-w-0">
    <div className="mb-2.5 flex items-center gap-2">
      <Mark tone={tone} />
      <span className={cn('font-mono text-[11px] md:text-xs uppercase', TONE_TEXT[tone])}>{label}</span>
    </div>
    <div className="relative flex flex-col gap-2 before:absolute before:top-10 before:bottom-6 before:left-2.5 before:border-l before:border-[var(--af-line-strong)]">
      {children}
    </div>
  </div>
);

export const QueryPlanTree = () => (
  <div className="flex flex-col gap-3">
    <Frame title="EXPLAIN ANALYZE · events" meta="baseline vs candidate" bodyClassName="bg-[var(--af-off)] p-4 md:p-3">
      <div className="grid grid-cols-2 gap-4 md:grid-cols-1">
        <PlanColumn label="Baseline" tone="pass">
          <PlanNode title="Limit" time="12.00ms" cost="0.43..8.43" tone="pass" />
          <PlanNode child title="Index Scan" rel="events_created_at_idx" time="12ms" cost="0.43..8.42" tone="pass" />
        </PlanColumn>
        <PlanColumn label="Candidate" tone="block">
          <PlanNode title="Limit" time="410.12ms" cost="0.00..184102" rows="12.4M" tone="block" />
          <PlanNode child title="Seq Scan" rel="events" time="410ms" cost="0.00..184102.00" rows="12.4M" tone="block" />
        </PlanColumn>
      </div>
    </Frame>
    <Note tone="block" kicker="Block" title="Plan regression">
      Index Scan 12ms becomes Seq Scan 410ms on production-shaped volume.
    </Note>
  </div>
);

/* Who holds the lock, who waits on it, and what queues behind them. */
const CHAIN = [
  { who: 'pid 1842', title: 'ALTER subscriptions', mode: 'ACCESS EXCLUSIVE', wait: 'holds 27.4s', tone: 'block' },
  { join: 'blocks', tone: 'block' },
  { who: 'pid 2210', title: 'SELECT events', mode: 'ACCESS SHARE', wait: 'waiting · p99 6.9s', tone: 'block' },
  { join: 'queued', tone: 'warn' },
  { who: 'pool', title: 'migrate-and-serve', mode: 'connections', wait: 'queued', tone: 'warn' },
];

export const LockWaitChain = () => (
  <Frame title="Lock wait graph" meta={<span className={TONE_TEXT.block}>ACCESS EXCLUSIVE</span>} bodyClassName="bg-[var(--af-off)] p-4 md:p-3">
    <ol className="mx-auto flex max-w-[440px] flex-col">
      {CHAIN.map((node, i) =>
        node.join ? (
          <li key={i} className="flex items-center gap-3 py-1.5 pl-5" aria-label={node.join}>
            <span
              className={cn(
                'h-7 border-l',
                node.tone === 'warn' ? 'border-dashed border-[#c98a0b]' : 'border-[#d4442f]'
              )}
              aria-hidden
            />
            <span className={cn('font-mono text-[10px] uppercase', TONE_TEXT[node.tone])}>
              {node.join}
            </span>
          </li>
        ) : (
          <li
            key={i}
            className={cn(
              'flex items-center justify-between gap-3 border bg-[var(--af-paper)] px-3 py-2.5',
              node.tone === 'block' ? 'border-[#eab8af]' : 'border-[#e6d3a3]'
            )}
          >
            <span className="min-w-0">
              <span className="block font-mono text-[11px] md:text-xs text-gray-new-50">{node.who}</span>
              <span className="block truncate text-[14px] font-medium tracking-extra-tight">{node.title}</span>
              <span className="block font-mono text-[10px] text-gray-new-50 uppercase">{node.mode}</span>
            </span>
            <Chip tone={node.tone}>{node.wait}</Chip>
          </li>
        )
      )}
    </ol>
  </Frame>
);

/* Expand, backfill, contract: the old path stays readable until the end. */
const STAGES = [
  { n: '01', title: 'Expand', rows: [['col', 'access_tier'], ['null', 'yes'], ['default', 'none']] },
  { n: '02', title: 'Backfill', rows: [['batch', '12k / pass'], ['dual-read', 'on'], ['pool', 'live']] },
  { n: '03', title: 'Contract', rows: [['constraint', 'last'], ['old path', 'kept'], ['safe', 'not yet']] },
];

export const ExpandContract = () => (
  <Frame title="Schema coexistence" meta="expand · backfill · contract">
    <ol className="grid grid-cols-3 md:grid-cols-1">
      {STAGES.map((stage, i) => (
        <li
          key={stage.n}
          className={cn(
            'min-w-0 p-4 md:p-3',
            i < STAGES.length - 1 && 'border-r border-[var(--af-line)] md:border-r-0 md:border-b',
            i === 1 && 'bg-[var(--af-off)]'
          )}
        >
          <div className="flex items-baseline gap-2">
            <span className="font-mono text-[11px] md:text-xs text-gray-new-50">{stage.n}</span>
            <span className="text-[15px] font-medium tracking-extra-tight">{stage.title}</span>
          </div>
          <dl className="mt-3 flex flex-col gap-1.5">
            {stage.rows.map(([k, v]) => {
              const warn = v === 'not yet';
              const live = v === 'on' || v === 'live';
              return (
                <div key={k} className="flex justify-between gap-3 font-mono text-[12px]">
                  <dt className="text-gray-new-50">{k}</dt>
                  <dd className={cn(warn && TONE_TEXT.warn, live && TONE_TEXT.pass)}>{v}</dd>
                </div>
              );
            })}
          </dl>
        </li>
      ))}
    </ol>
    <p className="border-t border-[var(--af-line)] bg-[var(--af-off)] px-4 py-2.5 text-[13px] leading-snug tracking-extra-tight text-gray-new-40 md:px-3">
      <span className="font-medium text-[var(--af-ink)]">Postgres first.</span> Publish what the
      twin reproduced. Do not pretend unsupported components are cloned.
    </p>
  </Frame>
);

/* How long the lock was held, and what it did to the reads waiting on it. */
const T_MAX = 32;
const W = 480;
const xAt = (t) => (t / T_MAX) * W;
const X_ACQ = xAt(4.2);
const X_PEAK = xAt(27.4);
const X_REL = xAt(30.2);
const HOLD = `M0,96 C${X_ACQ * 0.42},96 ${X_ACQ * 0.72},22 ${X_ACQ},16 L${X_PEAK},16 C${X_PEAK + 10},16 ${X_REL - 8},48 ${X_REL},96`;
const P99 = `M0,168 C${xAt(6)},166 ${xAt(12)},158 ${xAt(16)},148 C${xAt(20)},138 ${xAt(24)},130 ${X_PEAK},122 L${X_REL},124`;
const TICKS = [
  { t: 0, label: '0s' },
  { t: 4.2, label: '4.2s', wide: true },
  { t: 16, label: '16s' },
  { t: 27.4, label: '27.4s', wide: true },
  { t: 32, label: '32s' },
];
const STATS = [
  { k: 'peak hold', v: '27.4s', tone: 'block' },
  { k: 'events p99', v: '820ms → 6.9s', tone: 'warn' },
  { k: 'waiter', v: 'waiting', tone: 'plain' },
];

export const LockHoldStrip = () => (
  <Frame title="ALTER subscriptions · lock hold" meta="0 to 32s">
    <div className="px-4 pt-4 md:px-3">
      <div className="mb-2 flex gap-4 font-mono text-[10px] text-gray-new-50 uppercase">
        <span className="flex items-center gap-1.5">
          <span className="size-2 bg-[#d4442f]" aria-hidden /> lock held
        </span>
        <span className="flex items-center gap-1.5">
          <span className="size-2 bg-[#c98a0b]" aria-hidden /> events p99
        </span>
      </div>
      <svg className="block h-auto w-full" viewBox={`0 0 ${W} 176`} preserveAspectRatio="none" aria-hidden>
        {[1, 2, 3, 4, 5, 6, 7].map((c) => (
          <line key={c} x1={(W / 8) * c} x2={(W / 8) * c} y1="0" y2="176" stroke="var(--af-line)" strokeWidth="1" />
        ))}
        <path d={`${HOLD} L0,96 Z`} fill="#d4442f" fillOpacity="0.12" />
        <path d={HOLD} fill="none" stroke="#d4442f" strokeWidth="1.5" vectorEffect="non-scaling-stroke" />
        <path d={`${P99} L${X_REL},168 Z`} fill="#c98a0b" fillOpacity="0.14" />
        <path d={P99} fill="none" stroke="#c98a0b" strokeWidth="1.5" vectorEffect="non-scaling-stroke" />
        <line x1="0" x2={W} y1="175.5" y2="175.5" stroke="var(--af-line-strong)" strokeWidth="1" />
      </svg>
      <div className="relative mt-1.5 h-4">
        {TICKS.map((tick) => (
          <span
            key={tick.label}
            className={cn(
              'absolute font-mono text-[10px] text-gray-new-50 tabular-nums',
              tick.wide && 'md:hidden'
            )}
            style={{
              left: `${(tick.t / T_MAX) * 100}%`,
              transform: tick.t === 0 ? 'none' : tick.t === T_MAX ? 'translateX(-100%)' : 'translateX(-50%)',
            }}
          >
            {tick.label}
          </span>
        ))}
      </div>
    </div>
    <dl className="mt-3 grid grid-cols-3 border-t border-[var(--af-line)]">
      {STATS.map((s, i) => (
        <div key={s.k} className={cn('min-w-0 px-4 py-3 md:px-3', i > 0 && 'border-l border-[var(--af-line)]')}>
          <dt className="font-mono text-[10px] text-gray-new-50 uppercase">{s.k}</dt>
          <dd className={cn('mt-1 font-mono text-[13px] font-medium tabular-nums sm:text-[11px] md:text-xs', TONE_TEXT[s.tone], s.tone === 'plain' && 'text-[var(--af-ink)]')}>
            {s.v}
          </dd>
        </div>
      ))}
    </dl>
    <p className="border-t border-[var(--af-line)] bg-[var(--af-off)] px-4 py-2.5 text-[13px] leading-snug tracking-extra-tight text-gray-new-40 md:px-3">
      Another session was left waiting. events p99 moved 820ms → 6.9s.
    </p>
  </Frame>
);

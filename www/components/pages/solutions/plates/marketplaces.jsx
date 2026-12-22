import { cn } from '@/utils/cn';

import { Chip, Frame, HeadRow, Mark, Note, TONE_SOLID, TONE_TEXT } from '@/components/pages/solutions/plates/kit';

/* Hero: an order crosses web, queue and worker; the partner hop is denied. */
const LANES = ['web', 'queue', 'worker', 'partner'];
const MESSAGES = [
  { from: 0, to: 1, label: 'listings.created', tone: 'pass' },
  { from: 1, to: 2, label: 'matching.worker', tone: 'pass' },
  { from: 2, to: 3, label: 'api.partners.test', tone: 'block' },
];

export const SequenceDiagram = () => (
  <div className="flex flex-col gap-3">
    <Frame
      title="Order flow · twin"
      meta={
        <>
          3 hops · <span className={TONE_TEXT.block}>1 denied</span>
        </>
      }
    >
      <div className="relative px-2 pt-4 pb-5">
        <div className="grid grid-cols-4">
          {LANES.map((lane) => (
            <div key={lane} className="flex justify-center">
              <span className="border border-[var(--af-line)] bg-[var(--af-off)] px-2 py-1 font-mono text-[11px] md:text-xs leading-none">
                {lane}
              </span>
            </div>
          ))}
        </div>
        <div className="relative mt-2 h-[196px]">
          <div className="absolute inset-0 grid grid-cols-4" aria-hidden>
            {LANES.map((lane) => (
              <div key={lane} className="flex justify-center">
                <span className="h-full border-l border-dashed border-[var(--af-line-strong)]" />
              </div>
            ))}
          </div>
          {MESSAGES.map((msg, i) => {
            const blocked = msg.tone === 'block';
            const left = `${msg.from * 25 + 12.5}%`;
            const width = `${(msg.to - msg.from) * 25}%`;
            return (
              <div key={msg.label} className="absolute" style={{ left, width, top: 22 + i * 58 }}>
                <div
                  className={cn(
                    'absolute bottom-full left-1/2 mb-1.5 -translate-x-1/2 font-mono text-[11px] md:text-xs leading-none whitespace-nowrap',
                    blocked ? TONE_TEXT.block : 'text-[var(--af-ink)]'
                  )}
                >
                  {msg.label}
                </div>
                <div className="relative flex items-center">
                  <span
                    className={cn(
                      'h-0 flex-1 border-t',
                      blocked ? 'border-dashed border-[#d4442f]' : 'border-[var(--af-ink)]'
                    )}
                  />
                  {blocked ? (
                    <Mark tone="block" className="-ml-px" />
                  ) : (
                    <svg className="-ml-px size-2 shrink-0" viewBox="0 0 8 8" aria-hidden>
                      <path d="M0 0l8 4-8 4z" fill="var(--af-ink)" />
                    </svg>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      </div>
    </Frame>
    <Note tone="block" kicker="Denied" title="Webhook blocked">
      The call to the real partner was stopped and logged.
    </Note>
  </div>
);

/* Jobs on a clone-local queue, laid out on one clock. */
const JOBS = [
  { name: 'listings.created', start: 6, width: 28, label: 't+00:02', tone: 'pass' },
  { name: 'orders.paid', start: 24, width: 26, label: 't+00:07', tone: 'pass' },
  { name: 'match.attempt', start: 42, width: 30, label: 't+00:11', tone: 'warn' },
  { name: 'notify.worker', start: 58, width: 20, label: 't+00:14', tone: 'pass' },
  { name: 'partner.webhook', start: 76, width: 16, label: 'blocked', tone: 'block' },
];
const TICKS = [
  { at: 0, label: '00:00' },
  { at: 100 / 3, label: '00:06' },
  { at: 70, label: 'now', now: true },
  { at: 100, label: '00:18' },
];

export const QueueWaterfall = () => (
  <Frame title="Queue inside the copy" meta="5 jobs">
    <div className="grid grid-cols-[136px_minmax(0,1fr)] md:grid-cols-1">
      <div className="border-b border-[var(--af-line)] bg-[var(--af-off)] md:hidden" />
      <div className="relative h-8 border-b border-[var(--af-line)] bg-[var(--af-off)] mx-0">
        <div className="absolute inset-x-4 inset-y-0">
          {TICKS.map((t) => (
            <span
              key={t.label}
              className={cn(
                'absolute top-1/2 -translate-y-1/2 font-mono text-[10px] leading-none whitespace-nowrap',
                t.now ? 'font-medium text-[var(--af-deep)] uppercase' : 'text-gray-new-50'
              )}
              style={{
                left: `${t.at}%`,
                transform: `translate(${t.at === 100 ? '-100%' : t.at === 0 ? '0' : '-50%'}, -50%)`,
              }}
            >
              {t.label}
            </span>
          ))}
        </div>
      </div>
      {JOBS.map((job) => (
        <div key={job.name} className="contents">
          <div className="flex items-center border-b border-[var(--af-line)] px-4 py-3 font-mono text-[12px] md:border-b-0 md:px-3 md:pt-3 md:pb-1">
            {job.name}
          </div>
          <div className="relative h-11 border-b border-[var(--af-line)] md:h-9">
            <div className="absolute inset-x-4 inset-y-0 md:inset-x-3">
              <span
                className="absolute inset-y-0 border-l border-[var(--af-green)]"
                style={{ left: '70%' }}
                aria-hidden
              />
              <span
                className={cn(
                  'absolute top-1/2 flex h-5 -translate-y-1/2 items-center',
                  job.tone === 'block'
                    ? 'border border-dashed border-[#d4442f] bg-[#fbe5e1]'
                    : TONE_SOLID[job.tone],
                  job.tone === 'pass' && 'opacity-80'
                )}
                style={{ left: `${job.start}%`, width: `${job.width}%` }}
              />
              <span
                className={cn(
                  'absolute top-1/2 z-10 -translate-y-1/2 bg-[var(--af-paper)] px-1.5 font-mono text-[10px] whitespace-nowrap',
                  TONE_TEXT[job.tone]
                )}
                style={
                  job.start + job.width > 80
                    ? { right: `${100 - job.start}%` }
                    : { left: `${job.start + job.width}%` }
                }
              >
                {job.label}
              </span>
            </div>
          </div>
        </div>
      ))}
    </div>
    <div className="px-4 py-3 md:px-3">
      <Note tone="warn" title="The bug is in the order" className="border-0 p-0">
        Matching that depends on queue order only shows up when workers run.
      </Note>
    </div>
  </Frame>
);

/* Buyers and sellers restored together, so a match has a partner. */
const PAIRS = [
  { buyer: 'buyer_18c', bState: 'in-flight', seller: 'seller_north', sState: 'listing open', join: 'pass' },
  { buyer: 'buyer_44a', bState: 'active', seller: 'seller_helix', sState: 'listing open', join: 'pass' },
  { buyer: 'buyer_09f', bState: 'long-tail', seller: 'order_992', sState: 'join valid', join: 'warn' },
];

const Side = ({ id, state, tone }) => (
  <span
    className={cn(
      'min-w-0 border px-3 py-2.5 md:px-2',
      tone === 'warn'
        ? 'border-[#e6d3a3] bg-[#f6ecd2]'
        : 'border-[var(--af-line)] bg-[var(--af-paper)]'
    )}
  >
    <span className="block truncate font-mono text-[12px] leading-snug">{id}</span>
    <span className="block truncate text-[12px] leading-snug tracking-extra-tight text-gray-new-50">
      {state}
    </span>
  </span>
);

export const TwoSidedMarket = () => (
  <Frame
    title="Related rows, copied together"
    meta={
      <>
        3 pairs · <span className={TONE_TEXT.warn}>1 miss</span>
      </>
    }
    bodyClassName="bg-[var(--af-off)] p-4 md:p-3"
  >
    <div className="grid grid-cols-[minmax(0,1fr)_96px_minmax(0,1fr)] gap-y-3 md:grid-cols-[minmax(0,1fr)_56px_minmax(0,1fr)]">
      <span className="font-mono text-[10px] text-gray-new-50 uppercase">Buyers</span>
      <span className="text-center font-mono text-[10px] text-gray-new-50 uppercase">Match</span>
      <span className="text-right font-mono text-[10px] text-gray-new-50 uppercase">Sellers</span>
      {PAIRS.map((p) => (
        <div key={p.buyer} className="contents">
          <Side id={p.buyer} state={p.bState} tone={p.join} />
          <span className="relative flex flex-col items-center justify-center gap-1">
            <span
              className={cn(
                'absolute inset-x-0 top-1/2 h-0 border-t',
                p.join === 'warn' ? 'border-dashed border-[#c98a0b]' : 'border-[var(--af-deep)]'
              )}
              aria-hidden
            />
            <span className="relative bg-[var(--af-off)] px-1">
              <Chip tone={p.join}>{p.join === 'warn' ? 'miss' : 'joined'}</Chip>
            </span>
          </span>
          <Side id={p.seller} state={p.sState} tone={p.join} />
        </div>
      ))}
    </div>
  </Frame>
);

/* The oracle compares each write in the baseline and candidate runs. */
const WRITES = [
  { ev: 'listings.created', base: 'queued', cand: 'queued' },
  { ev: 'orders.paid', base: 'match.ok', cand: 'match.miss' },
  { ev: 'notify.worker', base: 'sent', cand: 'skipped' },
];

export const DualWriteBoard = () => (
  <Frame
    title="Compared with your last version"
    meta={
      <>
        <span className={TONE_TEXT.pass}>1 ok</span> · <span className={TONE_TEXT.warn}>2 miss</span>
      </>
    }
  >
    <HeadRow className="grid-cols-[minmax(0,1.3fr)_minmax(0,1fr)_minmax(0,1fr)_16px]">
      <span>Row</span>
      <span>Base</span>
      <span>Cand</span>
      <span />
    </HeadRow>
    <ul>
      {WRITES.map((w) => {
        const same = w.base === w.cand;
        return (
          <li
            key={w.ev}
            className="grid grid-cols-[minmax(0,1.3fr)_minmax(0,1fr)_minmax(0,1fr)_16px] items-center gap-x-3 border-b border-[var(--af-line)] px-4 py-3 last:border-b-0 md:px-3"
          >
            <span className="font-mono text-[12px] break-all md:text-[11px] md:text-xs">{w.ev}</span>
            <span className="font-mono text-[12px] break-all text-gray-new-40 md:text-[11px] md:text-xs">{w.base}</span>
            <span className={cn('font-mono text-[12px] break-all md:text-[11px] md:text-xs', same ? 'text-gray-new-40' : TONE_TEXT.warn)}>
              {w.cand}
            </span>
            <span className={cn('text-center font-mono text-[13px]', same ? TONE_TEXT.pass : TONE_TEXT.warn)}>
              {same ? '=' : '≠'}
            </span>
          </li>
        );
      })}
    </ul>
  </Frame>
);

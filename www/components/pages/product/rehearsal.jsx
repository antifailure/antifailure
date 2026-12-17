'use client';

import { LazyMotion, domAnimation, m, useReducedMotion } from 'motion/react';
import { useState } from 'react';

import Container from '@/components/shared/container';
import SectionLabel from '@/components/shared/section-label';
import { cn } from '@/utils/cn';

/*
 * Neon's Autoscaling section: label, heading, tab pair over a wide chart, a
 * mono stat strip under the chart, a legend beside a caption, then three
 * numbered features. The chart becomes the migration rehearsal report from
 * Antifailure's product page, which that page marks as an example with sample
 * values, and the strip says so too.
 */

// Positioned on the real scale: 0 to 27.4 seconds.
const TICKS = [0, 8, 16, 24, 27.4].map((t) => [`${t}s`, t / 27.4]);

const Lane = ({ label, children }) => (
  <div className="grid grid-cols-[8.5rem_minmax(0,1fr)] items-center gap-4 md:grid-cols-1 md:gap-1.5">
    <span className="font-mono text-[13px] text-[#4b4e55] md:text-[12px]">{label}</span>
    <div className="relative h-12 border border-[#e1e3e2] bg-white md:h-10">{children}</div>
  </div>
);

const LockTrace = () => (
  <div className="flex flex-col justify-center gap-4 px-8 py-10 md:px-4 md:py-6">
    <div className="ml-[9.5rem] md:ml-0" aria-hidden="true">
      <div className="relative mx-1.5 h-4 font-mono text-[12px] text-[#5b5f68] tabular-nums">
        {TICKS.map(([tick, at]) => (
          <span
            className={cn(
              'absolute top-0',
              at === 0 ? 'left-0' : at === 1 ? 'right-0' : '-translate-x-1/2',
              tick === '24s' && 'md:hidden'
            )}
            key={tick}
            style={at > 0 && at < 1 ? { left: `${at * 100}%` } : undefined}
          >
            {tick}
          </span>
        ))}
      </div>
    </div>
    <Lane label="migration tx">
      <div className="absolute inset-y-1.5 right-1.5 left-1.5 flex items-center justify-between gap-2 border border-[#d4442f]/50 bg-[rgba(212,68,47,0.12)] px-3">
        <span className="truncate font-mono text-[12px] text-[#a1301b]">ACCESS EXCLUSIVE</span>
        <span className="shrink-0 font-mono text-[12px] text-[#a1301b] tabular-nums">hold 27.4s</span>
      </div>
    </Lane>
    <Lane label="app session">
      <span className="absolute top-1/2 left-[19%] h-6 w-px -translate-y-1/2 bg-[#d4442f]" aria-hidden="true" />
      <div className="absolute inset-y-1.5 right-1.5 left-[20%] flex items-center border border-dashed border-[#d4442f]/50 px-3">
        <span className="truncate font-mono text-[12px] text-[#a1301b]">waiting session observed</span>
      </div>
    </Lane>
    <Lane label="pg_locks sampler">
      <div
        className="absolute inset-x-2 top-1/2 flex -translate-y-1/2 justify-between"
        aria-hidden="true"
      >
        {Array.from({ length: 56 }).map((_, i) => (
          <span className={cn('h-4 w-px', i % 2 ? 'bg-[#9fb5ab] md:hidden' : 'bg-[#285d49]')} key={i} />
        ))}
      </div>
    </Lane>
  </div>
);

const PlanNode = ({ side, scan, tone }) => (
  <div className="min-w-0">
    <p className={cn('font-mono text-[12px]', tone === 'red' ? 'text-[#a1301b]' : 'text-[#285d49]')}>{side}</p>
    <div
      className={cn(
        'mt-2 border-l-2 px-4 py-3.5',
        tone === 'red' ? 'border-[#d4442f] bg-[rgba(212,68,47,0.08)]' : 'border-[#285d49] bg-[#d5ebe0]/60'
      )}
    >
      <p className="text-[17px] tracking-extra-tight text-[#0c0d0d]">{scan}</p>
      <p className="mt-1 font-mono text-[12px] text-[#5b5f68]">relation: events</p>
    </div>
  </div>
);

const PlanChange = () => (
  <div className="flex flex-col justify-center px-8 py-10 md:px-4 md:py-6">
    <div className="grid grid-cols-[minmax(0,1fr)_4rem_minmax(0,1fr)] items-end md:grid-cols-1 md:gap-4">
      <PlanNode side="baseline, saved on the base branch" scan="Index Scan" tone="deep" />
      <div className="flex h-[66px] items-center justify-center md:hidden" aria-hidden="true">
        <svg viewBox="0 0 40 8" className="w-10">
          <path d="M0 4H36" stroke="#0c0d0d" />
          <path d="M34 0L40 4L34 8Z" fill="#0c0d0d" />
        </svg>
      </div>
      <PlanNode side="candidate, after the migration" scan="Seq Scan" tone="red" />
    </div>
    <p className="mt-6 max-w-[560px] font-mono text-[12px] leading-relaxed text-[#4b4e55]">
      Query plans and pg_stat_statements are diffed against the baseline.
    </p>
  </div>
);

const TABS = [
  {
    label: 'Lock held',
    strip: 'Example report · Access exclusive held 27.4s on subscriptions',
    legend: ['Lock held by the migration', 'Session left waiting', 'pg_locks sample'],
    Visual: LockTrace,
  },
  {
    label: 'Plan changed',
    strip: 'Example report · Index scan to seq scan on events',
    legend: ['Baseline plan', 'Candidate plan'],
    Visual: PlanChange,
  },
];

const LEGEND_SWATCH = [
  'border border-[#d4442f]/60 bg-[rgba(212,68,47,0.12)]',
  'border border-dashed border-[#d4442f]/70',
  'bg-[#285d49]',
];
const PLAN_SWATCH = ['bg-[#d5ebe0] border border-[#285d49]', 'border border-[#d4442f]/60 bg-[rgba(212,68,47,0.12)]'];

const FEATURES = [
  {
    title: 'Every statement timed',
    description:
      'Pending migrations run on a throwaway branch of the golden, each statement timed on its own.',
  },
  {
    title: 'Locks seen from outside',
    description:
      'pg_locks is sampled every 250 milliseconds from a second connection, because a lock held by a statement in flight is invisible to the session holding it.',
  },
  {
    title: 'Rewrites answered by Postgres',
    description:
      'Whether a statement rewrites a table is answered by an event trigger rather than by reading the SQL.',
  },
];

const Rehearsal = () => {
  const [active, setActive] = useState(0);
  const reduce = useReducedMotion();
  const { Visual, strip, legend } = TABS[active];

  return (
    <section
      className="relative scroll-mt-16 overflow-hidden bg-[#f7f7f5] pt-[92px] pb-[124px] safe-paddings text-[#0c0d0d] lg:scroll-mt-0 lg:py-[80px] md:py-[56px]"
      id="rehearsal"
      aria-labelledby="af-product-rehearsal-heading"
    >
      <Container size="1344">
        <SectionLabel className="mb-[14px] md:mb-[16px]" theme="black">
          Migration rehearsal
        </SectionLabel>
        <h2
          className="max-w-[1024px] text-[56px] leading-dense tracking-tighter xl:text-5xl lg:text-[36px] md:text-[32px] sm:text-[26px]"
          id="af-product-rehearsal-heading"
        >
          Rehearse migrations at realistic database sizes.
        </h2>
        <p className="mt-6 max-w-[589px] text-lg leading-normal tracking-extra-tight text-gray-new-40 md:text-base">
          Inspect lock durations, table rewrites, query plan changes, and compatibility with the
          previous release.
        </p>

        <div className="mt-[89px] xl:mt-[64px] lg:mt-[48px] md:mt-[32px]">
          <div className="flex" role="group" aria-label="Rehearsal report views">
            {TABS.map(({ label }, index) => (
              <button
                className={cn(
                  'relative flex h-11 min-w-33.5 items-center justify-center border border-[#b4b7bd] px-4 whitespace-nowrap transition-colors duration-200',
                  'leading-none font-medium tracking-extra-tight even:border-l-0 md:text-sm',
                  index === active
                    ? 'bg-[#dcdde0] text-[#0c0d0d]'
                    : 'bg-transparent text-[#61646b] hover:bg-[#ececec] hover:text-[#0c0d0d]'
                )}
                key={label}
                type="button"
                aria-pressed={index === active}
                onClick={() => setActive(index)}
              >
                {label}
              </button>
            ))}
          </div>

          <div className="flex min-h-[293px] flex-col border-x border-t border-[#dcdde0] bg-[#fbfbfa] md:min-h-0">
            <LazyMotion features={domAnimation}>
              <m.div
                className="flex flex-1 flex-col justify-center"
                key={active}
                initial={reduce ? false : { opacity: 0 }}
                animate={{ opacity: 1 }}
                transition={{ duration: 0.3 }}
              >
                <Visual />
              </m.div>
            </LazyMotion>
          </div>

          <div className="relative z-20 flex min-h-[36px] items-center border-b border-[#b4b7bd] bg-[#efeff0] px-[12px] md:py-[8px]">
            <p className="font-mono text-base leading-none font-medium text-balance text-[#4b4e55] uppercase xl:text-sm lg:text-xs/snug">
              {strip}
            </p>
          </div>

          <div className="mt-[29px] flex items-start justify-between gap-[40px] text-[#303236] xl:gap-[32px] lg:gap-[24px] md:mt-[24px] md:flex-col">
            <ul className="mt-1 flex flex-wrap gap-x-6 gap-y-2.5 xl:mt-0 lg:gap-x-7 xs:flex-col xs:gap-y-3">
              {legend.map((text, index) => (
                <li
                  className="flex items-center gap-x-2.5 text-[0.9375rem] leading-snug tracking-extra-tight whitespace-nowrap xl:gap-x-2 md:text-sm/snug"
                  key={text}
                >
                  <span
                    className={cn('size-4 shrink-0', active === 0 ? LEGEND_SWATCH[index] : PLAN_SWATCH[index])}
                    aria-hidden="true"
                  />
                  {text}
                </li>
              ))}
            </ul>
            <p className="w-[480px] max-w-full shrink-0 text-[18px] leading-normal tracking-extra-tight xl:w-[40%] md:w-full md:text-[15px]/snug">
              The rehearsal runs the pending migrations against a branch with production&apos;s
              shape. Four seconds on an empty database is ninety on a real one.
            </p>
          </div>
        </div>

        <ol className="mt-31 grid grid-cols-3 gap-16 xl:mt-20 xl:gap-20 lg:mt-16 lg:gap-8 md:mt-12 md:grid-cols-1 md:gap-10">
          {FEATURES.map(({ title, description }, index) => (
            <li
              className="flex min-w-0 flex-col gap-40 border-l border-[#dcdde0] pl-6 tracking-extra-tight xl:gap-30 lg:gap-20 lg:pl-5 md:gap-8 md:border-none md:pl-0"
              key={title}
            >
              <span className="font-mono text-[18px] leading-normal md:text-[16px]" aria-hidden="true">
                {String(index + 1).padStart(2, '0')}
              </span>
              <div>
                <h3 className="text-[28px] leading-tight tracking-extra-tight xl:text-[24px] lg:text-[22px]">
                  {title}
                </h3>
                <p className="mt-3 text-[18px] leading-normal text-gray-new-40 md:mt-[8px] md:text-[16px]">
                  {description}
                </p>
              </div>
            </li>
          ))}
        </ol>
      </Container>
    </section>
  );
};

export default Rehearsal;

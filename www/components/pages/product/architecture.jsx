import Container from '@/components/shared/container';

import { Chip, Frame, Highlight, Node, RULES } from '@/components/pages/product/primitives';

/*
 * Neon's "Built on the lakebase architecture" section: a mint band, an
 * indented heading with one highlighted phrase, a wide diagram, then a large
 * two-tone sentence beside three icon features. Here the diagram is one run
 * of a twin, from the repository to the verdict and the teardown proof.
 */

const STAGES = ['read', 'build', 'copy data', 'test', 'report', 'delete'];

const FEATURES = [
  {
    title: 'Twin',
    description: 'A temporary copy of your app, separate from everything else.',
    icon: (
      <svg viewBox="0 0 16 16" className="size-4" fill="none" aria-hidden="true">
        <rect x="1.5" y="1.5" width="13" height="13" stroke="currentColor" strokeWidth="1.3" />
        <path d="M8 1.5v13" stroke="currentColor" strokeWidth="1.3" />
      </svg>
    ),
  },
  {
    title: 'Data',
    description: 'Your Postgres data, with personal details masked.',
    icon: (
      <svg viewBox="0 0 16 16" className="size-4" aria-hidden="true">
        <ellipse cx="8" cy="3.5" rx="6" ry="2.3" fill="currentColor" />
        <path d="M2 6.2c1.4 1 3.7 1.4 6 1.4s4.6-.4 6-1.4v2.6C14 10.4 10.9 11 8 11S2 10.4 2 8.8Z" fill="currentColor" />
        <path d="M2 10.9c1.4 1 3.7 1.4 6 1.4s4.6-.4 6-1.4v2.2c0 1.6-3.1 2.4-6 2.4s-6-.8-6-2.4Z" fill="currentColor" />
      </svg>
    ),
  },
  {
    title: 'Safety',
    description: 'Outside calls are blocked, so tests do not charge cards or email customers.',
    icon: (
      <svg viewBox="0 0 16 16" className="size-4" fill="none" aria-hidden="true">
        <path d="M8 1.5 13.5 3.7v3.8c0 3.3-2.2 5.8-5.5 7.1-3.3-1.3-5.5-3.8-5.5-7.1V3.7Z" fill="currentColor" />
        <path d="m5.6 8 1.6 1.6 3.3-3.3" stroke="#fff" strokeWidth="1.4" />
      </svg>
    ),
  },
];

const RunDiagram = () => (
  <figure
    className={`border border-[#9fb5ab]/60 bg-[#eef6f2] p-10 xl:p-8 md:p-4 ${RULES}`}
    aria-labelledby="af-product-run-caption"
  >
    <figcaption className="sr-only" id="af-product-run-caption">
      One run in six steps: read the repository, build your services, copy masked data, test the change with outside calls blocked, report the result, and delete the twin.
    </figcaption>

    <ol className="grid grid-cols-6 border-b border-[#9fb5ab]/70 pb-6 md:grid-cols-3 md:gap-y-4 md:pb-4">
      {STAGES.map((stage, index) => (
        <li className="relative min-w-0 pr-3" key={stage}>
          <span
            className="absolute top-[5px] right-0 left-5 h-px bg-[#9fb5ab] md:hidden"
            aria-hidden="true"
          />
          <span
            className={`relative block size-2.5 ${index === 4 ? 'bg-[#0c0d0d]' : 'bg-[#285d49]'}`}
            aria-hidden="true"
          />
          <span className="mt-3 block font-mono text-[13px] leading-none text-[#285d49] md:text-[12px]">
            {String(index + 1).padStart(2, '0')}
          </span>
          <span className="mt-1.5 block text-[16px] leading-tight tracking-extra-tight text-[#0c0d0d] md:text-[15px]">
            {stage}
          </span>
        </li>
      ))}
    </ol>

    <div className="mt-8 grid grid-cols-[minmax(0,1fr)_minmax(0,2.1fr)_minmax(0,1fr)] gap-6 xl:gap-4 lg:grid-cols-1 md:mt-5">
      <div className="flex min-w-0 flex-col gap-3">
        <p className="font-mono text-[12px] text-[#5b5f68]">Inputs</p>
        <Node title="Repository" sub="your change and settings" />
        <Node title="Your cloud" sub="runs on your infrastructure" />
      </div>

      <Frame label="Twin" note="temporary">
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-1">
          <Node title="Your services" sub="built from the change" tone="mint" />
          <Node title="Postgres" sub="your data, masked" tone="mint" />
          <Node title="Workers" sub="background jobs" />
          <Node title="Traffic" sub="realistic requests" />
        </div>
        <div className="mt-4 flex flex-wrap items-center justify-between gap-3 border-t border-[#9fb5ab]/70 pt-4">
          <div className="flex items-center gap-2.5">
            <svg viewBox="0 0 16 16" className="size-4 shrink-0 text-[#285d49]" fill="none" aria-hidden="true">
              <path d="M8 1.5 13.5 3.7v3.8c0 3.3-2.2 5.8-5.5 7.1-3.3-1.3-5.5-3.8-5.5-7.1V3.7Z" stroke="currentColor" strokeWidth="1.3" />
            </svg>
            <span className="text-[15px] tracking-extra-tight text-[#0c0d0d]">Outside calls</span>
          </div>
          <span className="font-mono text-[12px] text-[#5b5f68]">blocked unless you allow them</span>
        </div>
      </Frame>

      <div className="flex min-w-0 flex-col gap-3">
        <p className="font-mono text-[12px] text-[#5b5f68]">Outputs</p>
        <Node title="Report" sub="videos and steps" tone="mint" />
        <Node title="Pull request check" sub="pass or fail" tone="red">
          <div className="mt-2.5 flex gap-1.5">
            <Chip>PASS</Chip>
            <Chip tone="red">FAIL</Chip>
          </div>
        </Node>
      </div>
    </div>

    <div className="mt-6 flex flex-wrap items-center justify-between gap-x-6 gap-y-2 border-t border-[#9fb5ab]/70 pt-5 md:mt-5">
      <p className="text-[15px] tracking-extra-tight text-[#0c0d0d]">
        Cleanup log
        <span className="ml-3 font-mono text-[12px] text-[#5b5f68] md:mt-1 md:ml-0 md:block">
          everything the run created
        </span>
      </p>
      <Chip tone="ink">twin deleted</Chip>
    </div>
  </figure>
);

const Architecture = () => (
  <section
    className="scroll-mt-16 overflow-hidden bg-[#E4F1EB] pt-40 pb-31 safe-paddings xl:pt-30 xl:pb-24 lg:scroll-mt-0 lg:py-20 md:py-16"
    id="architecture"
    aria-labelledby="af-product-architecture-heading"
  >
    <Container size="1344">
      <h2
        className="max-w-420 indent-24 text-[3.5rem] leading-dense font-normal tracking-tighter text-[#0c0d0d] xl:max-w-240 xl:indent-16 xl:text-5xl lg:max-w-180 lg:text-[2.25rem] md:max-w-full md:indent-0 md:text-[2rem] sm:text-[1.75rem]"
        id="af-product-architecture-heading"
      >
        Every pull request gets <Highlight>a full test environment.</Highlight> Antifailure builds it from your change, tests it, then deletes it.
      </h2>

      <div className="mt-24 2xl:mt-20 md:mt-10">
        <RunDiagram />
      </div>

      <div className="mt-14 grid grid-cols-[minmax(0,2fr)_minmax(0,1fr)] gap-x-48 xl:gap-x-20 lg:grid-cols-1 lg:gap-y-10 md:mt-8 md:gap-y-10">
        <p className="text-[40px] leading-dense tracking-extra-tight text-gray-new-40 xl:text-[32px] lg:max-w-180 lg:text-[1.75rem] md:text-[1.375rem] sm:text-xl/dense">
          <span className="text-[#0c0d0d]">Your services, data and test traffic run together</span> in one place, just for your change.
        </p>

        <ul className="flex flex-col gap-8 pt-2.5 lg:grid lg:grid-cols-3 lg:gap-6 lg:pt-0 md:grid-cols-1 md:gap-8">
          {FEATURES.map(({ title, description, icon }) => (
            <li className="text-[16px] tracking-extra-tight" key={title}>
              <h3 className="flex items-center gap-2 leading-none font-medium text-[#0c0d0d]">
                <span className="flex size-4 shrink-0 items-center justify-center">{icon}</span>
                {title}
              </h3>
              <p className="mt-2 leading-normal text-gray-new-40">{description}</p>
            </li>
          ))}
        </ul>
      </div>
    </Container>
  </section>
);

export default Architecture;

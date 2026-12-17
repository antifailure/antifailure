import Container from '@/components/shared/container';
import { cn } from '@/utils/cn';

import { FREE_PLAN, VALUE_METRICS } from '@/components/pages/pricing/data';

// Neon's "Included in every project" band: an indented statement heading over
// a three column grid of ruled items.
const headingClass = cn(
  'indent-24 text-5xl leading-dense tracking-tighter text-pretty text-[#61646b] lg:indent-16 md:indent-0',
  'xl:px-8 xl:text-[40px] lg:px-5 lg:text-[28px] lg:text-wrap md:text-[24px] sm:px-0',
  '[&>strong]:font-normal [&>strong]:text-[var(--af-ink)]'
);

const gridClass = cn(
  'mt-16 -ml-8 grid grid-cols-3 gap-x-[85px]',
  'xl:ml-0 xl:gap-x-5 xl:pr-5',
  'lg:mt-12 lg:grid-cols-2 md:mt-10 sm:grid-cols-1 sm:gap-y-8'
);

const itemClass = cn(
  'flex flex-col gap-[18px] border-l border-[var(--af-line)]',
  'py-2 pl-8 nth-[n+4]:pt-14',
  'xl:px-6 xl:py-0 xl:nth-[n+4]:pt-10',
  'lg:gap-4 lg:px-[18px] lg:py-1.5 lg:nth-[n+3]:pt-[38px]',
  'md:border-0 sm:gap-3 sm:p-0!'
);

export const FreePlan = () => (
  <section
    id="free-plan"
    className="af-pricing-free mt-[200px] scroll-mt-5 bg-[var(--af-paper)] px-safe xl:mt-[184px] lg:mt-40 md:mt-[104px]"
  >
    <Container size="1152" className="px-8">
      <h2 className={headingClass}>
        <strong>Included in the free hosted plan.</strong> The local engine has no quota. These
        limits apply to free organizations on the control plane, hosted or self-hosted.
      </h2>
      <ul className={gridClass}>
        {FREE_PLAN.map(({ label, value, unit, body }) => (
          <li className={itemClass} key={label}>
            <p className="text-[15px] leading-snug tracking-extra-tight text-[#61646b]">{label}</p>
            <p className="flex items-baseline gap-2">
              <span className="text-[44px] leading-none tracking-tighter text-[var(--af-ink)] lg:text-[36px] sm:text-[32px]">
                {value}
              </span>
              <span className="text-[15px] tracking-extra-tight text-[#61646b]">{unit}</span>
            </p>
            <p className="text-lg/normal tracking-extra-tight text-[#4b4e55] lg:text-base lg:leading-snug sm:text-[15px] dark:text-gray-new-60">
              {body}
            </p>
          </li>
        ))}
      </ul>
      <p className="mt-14 max-w-[720px] text-[15px] leading-normal tracking-extra-tight text-[#61646b] lg:mt-10 xl:px-8 lg:px-5 sm:px-0">
        At a limit you cannot create a new environment until capacity is available. Existing
        environments keep running.
      </p>
    </Container>
  </section>
);

export const Usage = () => (
  <section
    id="usage"
    className="af-pricing-usage mt-[200px] scroll-mt-5 bg-[var(--af-paper)] px-safe xl:mt-[184px] lg:mt-40 md:mt-[104px]"
  >
    <Container size="1152" className="px-8">
      <h2 className={headingClass}>
        <strong>Usage follows your test environments.</strong> Team is a flat fee per organization
        plus usage, measured on these dimensions.
      </h2>
      <ul className={gridClass}>
        {VALUE_METRICS.map(([title, description]) => (
          <li className={itemClass} key={title}>
            <div className="text-lg/normal tracking-extra-tight lg:text-base lg:leading-snug sm:text-[15px]">
              <h3 className="inline text-[var(--af-ink)]">{title}</h3>{' '}
              <p className="inline text-[#61646b]">{description}</p>
            </div>
          </li>
        ))}
      </ul>
    </Container>
  </section>
);

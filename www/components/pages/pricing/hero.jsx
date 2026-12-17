import Button from '@/components/shared/button';
import Container from '@/components/shared/container';
import { cn } from '@/utils/cn';

import { PLANS } from '@/components/pages/pricing/data';

const featureText =
  '[&_code]:rounded [&_code]:bg-[var(--af-off)] [&_code]:px-1 [&_code]:py-px [&_code]:font-mono [&_code]:text-[13px]';

const FeatureGroup = ({ title, features, highlighted }) => (
  <div className="flex flex-col gap-y-3.5 px-6 py-4 md:px-5">
    <p className="font-mono text-xs leading-none font-medium tracking-extra-tight text-[#61646b] uppercase dark:text-gray-new-50">
      {title}
    </p>
    <ul className="flex flex-col gap-y-3">
      {features.map((feature) => (
        <li className="flex gap-x-2" key={feature}>
          <span
            className={cn(
              'mt-[3px] size-3.5 shrink-0 border-[3px] border-[var(--af-paper)]',
              highlighted ? 'bg-[var(--af-green)]' : 'bg-[var(--af-line-strong)]'
            )}
            aria-hidden
          />
          <p
            className={cn(
              'text-[15px] leading-snug tracking-extra-tight',
              highlighted ? 'text-[var(--af-ink)]' : 'text-[#303236] dark:text-gray-new-80',
              featureText
            )}
            dangerouslySetInnerHTML={{ __html: feature }}
          />
        </li>
      ))}
    </ul>
  </div>
);

const PlanCards = () => (
  <div className="relative mt-16 w-full xl:mt-14 lg:mt-12 md:mx-0 md:mt-11 md:w-full">
    <h2 className="sr-only">Antifailure pricing plans</h2>
    <ul className="relative z-10 grid grid-cols-3 gap-y-[18px] border-t border-b border-[var(--af-line-strong)] lg:grid-cols-2 lg:border-0 md:grid-cols-1">
      {PLANS.map(
        ({
          planId,
          type,
          badge,
          title,
          period,
          secondary,
          subtitle,
          highlighted = false,
          features,
          button,
        }) => (
          <li
            className={cn(
              'group relative flex min-h-full flex-col border-l border-[var(--af-line-strong)] last:border-r',
              'lg:border lg:pb-[66px] lg:first:border-r-0 lg:last:pb-0',
              'md:pb-0 md:first:border'
            )}
            key={planId}
          >
            <div className="p-6 pb-2 md:p-5 md:pb-2">
              <div className="flex items-baseline justify-between gap-3">
                <h3
                  className={cn(
                    'font-mono text-sm leading-none font-medium uppercase',
                    highlighted ? 'text-[#2a9a00] dark:text-green-52' : 'text-[#61646b]'
                  )}
                >
                  {type}
                </h3>
                {badge && (
                  <span className="text-[13px] leading-none tracking-extra-tight text-[#61646b]">
                    {badge}
                  </span>
                )}
              </div>
              <div className="mt-14 flex flex-col gap-4 md:mt-10">
                <h4 className="text-[28px] leading-none font-normal tracking-tighter text-[var(--af-ink)] lg:text-2xl">
                  {title}
                </h4>
                <div className="flex flex-col gap-1.5 pb-px">
                  <p className="text-[15px] leading-snug -tracking-wide text-[var(--af-ink)]">
                    {period}
                  </p>
                  {secondary && (
                    <div className="mt-2.5 border-t border-dashed border-[var(--af-line)] pt-2.5 text-[15px] leading-snug -tracking-wide">
                      <p className="text-[#61646b]">{secondary.label}</p>
                      <p className="mt-1 text-[20px] tracking-tighter text-[var(--af-ink)]">
                        {secondary.value}
                      </p>
                      <p className="mt-1 text-[14px] text-[#61646b]">{secondary.hint}</p>
                    </div>
                  )}
                  <p className="mt-1.5 text-[15px] leading-[1.7] -tracking-wide text-[#4b4e55] dark:text-gray-new-60">
                    {subtitle}
                  </p>
                </div>
              </div>

              <Button
                className="mt-5 h-11 w-full"
                data-test={`pricing-${planId}-cta`}
                theme={highlighted ? 'white-filled' : 'outlined'}
                to={button.url}
                size="sm-new"
              >
                {button.text}
              </Button>
            </div>
            <div className="flex flex-col pb-1 lg:mt-1">
              {features.map((section) => (
                <FeatureGroup
                  key={section.title}
                  title={section.title}
                  features={section.features}
                  highlighted={highlighted}
                />
              ))}
            </div>
          </li>
        )
      )}
    </ul>
    <p className="mt-6 max-w-[720px] text-[15px] leading-normal tracking-extra-tight text-[#61646b] md:text-[14px]">
      Community runs on your own compute. Team is billed per organization plus usage. Enterprise
      pricing is indicative; contact us for a quote.
    </p>
  </div>
);

const Hero = () => (
  <section className="af-pricing-hero overflow-hidden bg-[var(--af-paper)] pt-40 safe-paddings xl:pt-32 lg:pt-[52px] md:pt-11">
    <Container className="flex flex-col items-center md:max-w-[564px]" size="960">
      <h1 className="text-center text-[60px] leading-dense font-normal tracking-tighter text-[var(--af-ink)] xl:text-[52px] lg:text-[44px] md:text-[32px]">
        Antifailure pricing
      </h1>
      <p className="mx-auto mt-4 max-w-[680px] text-center text-xl leading-normal font-normal -tracking-wide text-balance text-[#4b4e55] xl:mt-[14px] xl:max-w-[560px] xl:text-[18px] lg:mt-3 lg:text-[16px] md:mt-[10px] md:text-[15px] dark:text-gray-new-60">
        Run the open-source engine for free, or add hosted reporting and coordination for your
        team.
      </p>
      <PlanCards />
    </Container>
  </section>
);

export default Hero;

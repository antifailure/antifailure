import Container from '@/components/shared/container';

import { AgentsVisual, EgressVisual, StateVisual } from '@/components/pages/product/conditions-visuals';
import SectionNavigation from '@/components/pages/product/section-navigation';

/*
 * Neon's "Dynamic databases" block: an indented heading, a sticky index on
 * the left, and three capabilities on the right, each a two-tone sentence, a
 * diagram, and (for the first) three icon benefits.
 */

const CAPABILITIES = [
  {
    id: 'production-shape',
    label: 'Production’s shape',
    primary: 'A masked copy of production, and the masking is proved.',
    secondary:
      'A scanner reads the result back with the detectors that would find a leak, and an unverified golden cannot be branched.',
    Visual: StateVisual,
    benefits: [
      {
        title: 'Production-shaped subset',
        description: 'Production’s schema and volume, so the rare records your fixtures never had are there too.',
      },
      {
        title: 'A branch per pull request',
        description: 'Every twin gets its own database branch from the golden, isolated from every other branch.',
      },
      {
        title: 'Data stays in your cloud',
        description: 'Raw snapshots, secrets, and captured request bodies stay in your infrastructure by default.',
      },
    ],
  },
  {
    id: 'containment',
    label: 'Fail-closed network',
    primary: 'A network the application cannot get around,',
    secondary:
      'with a mode for every host, so a test run never charges a real card or emails a real customer.',
    Visual: EgressVisual,
  },
  {
    id: 'agents',
    label: 'Agents, not scripts',
    primary: 'A workflow is a sentence, and an agent runs it like a person would,',
    secondary:
      'then answers with a verdict. A failure caused by the runner is never counted against your application.',
    Visual: AgentsVisual,
  },
];

const BENEFIT_ICONS = [
  <svg key="a" viewBox="0 0 16 16" className="size-4" aria-hidden="true">
    <rect x="1" y="2" width="6" height="12" fill="currentColor" />
    <rect x="9" y="2" width="6" height="12" fill="currentColor" />
  </svg>,
  <svg key="b" viewBox="0 0 16 16" className="size-4" fill="none" aria-hidden="true">
    <path d="M4 2v12M4 6c0 3 8 2 8 6" stroke="currentColor" strokeWidth="1.6" />
    <rect x="10" y="11" width="4" height="4" fill="currentColor" />
  </svg>,
  <svg key="c" viewBox="0 0 16 16" className="size-4" fill="none" aria-hidden="true">
    <rect x="1.5" y="4" width="13" height="10" stroke="currentColor" strokeWidth="1.4" />
    <path d="M5 4V2.5h6V4" stroke="currentColor" strokeWidth="1.4" />
  </svg>,
];

const Conditions = () => (
  <section
    className="bg-white pt-40 pb-20 safe-paddings xl:pt-32 xl:pb-16 lg:pt-24 lg:pb-12 md:pt-20 md:pb-10"
    aria-labelledby="af-product-conditions-heading"
  >
    <Container size="1344">
      <h2
        className="max-w-310 indent-24 text-[56px] leading-[1.125] font-normal tracking-tighter text-pretty text-[#0c0d0d] xl:max-w-[1120px] xl:text-[48px] lg:indent-16 lg:text-[40px] md:indent-0 md:text-[34px] sm:text-[30px]"
        id="af-product-conditions-heading"
      >
        Test against the conditions your change will meet: real data, a contained network, and
        people using the app.
      </h2>

      <div className="mt-16 grid grid-cols-[224px_minmax(0,1024px)] gap-x-24 border-t border-[#dcdde0] pt-25.5 2xl:gap-x-12 xl:block xl:pt-16 lg:mt-24 md:mt-10 md:pt-16">
        <div className="relative xl:hidden">
          <SectionNavigation items={CAPABILITIES.map(({ id, label }) => ({ id, label }))} />
        </div>

        <div>
          {CAPABILITIES.map(({ id, primary, secondary, Visual, benefits }, index) => (
            <section
              className={
                index > 0
                  ? 'mt-40 scroll-mt-28 border-t border-[#dcdde0] pt-16 2xl:mt-24 md:mt-20'
                  : 'scroll-mt-28'
              }
              id={id}
              key={id}
              aria-labelledby={`${id}-heading`}
            >
              <h3
                className="max-w-[1088px] indent-[96px] text-[40px] leading-[1.125] font-normal tracking-[-0.04em] text-pretty text-[#0c0d0d] xl:text-[36px] lg:indent-16 lg:text-[32px] md:indent-0 md:text-[28px] sm:text-[26px]"
                id={`${id}-heading`}
              >
                {primary} <span className="text-[#5b5f68]">{secondary}</span>
              </h3>
              <div className="mt-16 xl:mt-20 lg:mt-16 md:mt-12">
                <Visual />
                {benefits && (
                  <ul className="mt-12 grid grid-cols-3 gap-x-8 md:grid-cols-1 md:gap-y-8">
                    {benefits.map(({ title, description }, i) => (
                      <li key={title}>
                        <h4 className="flex items-center gap-x-2 text-base leading-none font-medium tracking-extra-tight text-pretty text-[#0c0d0d] 2xl:leading-tight">
                          <span className="flex size-4 shrink-0 items-center justify-center">
                            {BENEFIT_ICONS[i]}
                          </span>
                          {title}
                        </h4>
                        <p className="mt-2 text-base leading-normal tracking-extra-tight text-pretty text-gray-new-40">
                          {description}
                        </p>
                      </li>
                    ))}
                  </ul>
                )}
              </div>
            </section>
          ))}
        </div>
      </div>
    </Container>
  </section>
);

export default Conditions;

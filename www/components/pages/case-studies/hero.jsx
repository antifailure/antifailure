import Container from '@/components/shared/container';
import Link from '@/components/shared/link';
import SectionLabel from '@/components/shared/section-label';
import ArrowRightIcon from '@/icons/arrow-right.inline.svg';

import AgentrailWordmark from '@/components/pages/case-studies/agentrail-wordmark';
import { STATS, SPOKESPERSON } from '@/components/pages/case-studies/agentrail-facts';

const CASE_STUDY_URL = '/case-studies/agentrail';

const CardFrame = ({ children, pattern = null }) => (
  <Link className="group block leading-none" to={CASE_STUDY_URL}>
    <article className="relative flex h-[408px] w-full flex-col overflow-hidden border border-gray-new-90 bg-white transition-colors duration-200 group-hover:border-gray-new-80 sm:h-auto sm:min-h-[340px]">
      {pattern && (
        <img
        className="pointer-events-none absolute top-0 right-0 lt:h-auto lt:max-w-[55%] lg:max-w-[50%] sm:max-w-[40%]"
        src={pattern.src}
        width={pattern.width}
        height={pattern.height}
        alt=""
        aria-hidden
      />
      )}
      <div className="relative z-10 flex flex-1 flex-col justify-between p-8 2xl:pr-16 sm:p-6 xs:p-5">
        {children}
      </div>
    </article>
  </Link>
);

const ReadMore = ({ children = 'Read case study' }) => (
  <span className="inline-flex shrink-0 items-center gap-2 text-base leading-none font-medium tracking-tighter text-[#0c0d0d] sm:text-[15px]">
    {children}
    <ArrowRightIcon className="size-4 shrink-0 text-gray-new-50 transition-[translate,color] duration-200 group-hover:translate-x-[3px] group-hover:text-[#0c0d0d]" />
  </span>
);

const Hero = () => (
  <section className="relative bg-white py-40 safe-paddings xl:py-36 lg:py-20 md:py-14 sm:py-10">
    <Container size="branching" className="flex flex-col gap-16 lg:gap-14 md:gap-10">
      <div className="flex max-w-[960px] flex-col gap-5 lt:max-w-[864px] lg:max-w-[640px] md:max-w-none">
        <SectionLabel>Case studies</SectionLabel>
        <h1 className="text-[3.5rem] leading-[1.125] font-normal tracking-tighter text-balance text-[#0c0d0d] lt:text-[54px] lg:text-[40px] md:text-[32px]">
          Teams that test the change before it ships
        </h1>
        <p className="max-w-[640px] text-xl leading-snug tracking-extra-tight text-gray-new-40 lg:text-lg md:text-base">
          How engineering teams use Antifailure on their own repositories, with the numbers they
          gave us and the problems they ran into along the way.
        </p>
      </div>

      <div className="grid grid-cols-2 gap-8 lg:gap-6 md:grid-cols-1 md:gap-6">
        <CardFrame pattern={{ src: '/images/af-case-studies/pattern-1.svg', width: 303, height: 166 }}>
          <AgentrailWordmark className="h-8 w-auto self-start text-[#0c0d0d] sm:h-6" />
          <div className="mt-auto flex flex-col gap-8 pt-10 lg:gap-6">
            <div className="flex flex-col gap-4">
              <span className="font-mono text-[13px] leading-none font-medium text-[#285d49] uppercase sm:text-[11px]">
                AI agent analytics
              </span>
              <h2 className="text-[28px] leading-tight font-normal tracking-tighter text-gray-new-50 lg:text-2xl/tight md:text-[26px] sm:text-[22px]/tight xs:text-[20px]">
                “Antifailure caught{' '}
                <span className="text-[#0c0d0d]">migration merge errors</span> between our open
                source package and our closed source version{' '}
                <span className="text-[#0c0d0d]">before they shipped.</span>”
              </h2>
            </div>
            <div className="flex items-center justify-between gap-6 lg:flex-col lg:items-start lg:gap-4">
              <span className="text-base leading-none font-normal -tracking-wide text-gray-new-40 lg:text-[.9375rem]">
                {SPOKESPERSON.name}, {SPOKESPERSON.role}
              </span>
              <ReadMore />
            </div>
          </div>
        </CardFrame>

        <CardFrame>
          <span className="font-mono text-[13px] leading-none font-medium text-[#285d49] uppercase sm:text-[11px]">
            Agentrail in numbers
          </span>
          <div className="mt-auto flex flex-col gap-8 pt-10 lg:gap-6">
            <dl className="flex flex-col" aria-label="Key figures">
              {STATS.map(({ value, label }, index) => (
                <div
                  key={label}
                  className={
                    index === 0
                      ? 'flex items-baseline gap-5 pb-4 sm:flex-col sm:gap-1.5'
                      : 'flex items-baseline gap-5 border-t border-gray-new-90 py-4 last:pb-0 sm:flex-col sm:gap-1.5'
                  }
                >
                  <dt className="w-[132px] shrink-0 text-[32px] leading-none tracking-tighter text-[#0c0d0d] tabular-nums lg:w-auto lg:text-[28px]">
                    {value}
                  </dt>
                  <dd className="text-[15px] leading-snug tracking-extra-tight text-gray-new-40">
                    {label}
                  </dd>
                </div>
              ))}
            </dl>
            <ReadMore>See how the rollout went</ReadMore>
          </div>
        </CardFrame>
      </div>
    </Container>
  </section>
);

export default Hero;

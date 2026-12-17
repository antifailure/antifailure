
import Link from '@/components/shared/link';
import SectionLabel from '@/components/shared/section-label';
import { cn } from '@/utils/cn';

import DotsPattern from '@/components/pages/about/images/dots-pattern.inline.svg';
import SecondarySection from '@/components/pages/about/secondary-section';

const ConnectionCard = ({
  platform,
  description,
  linkText,
  href,
  icon: Icon = null,
  secondary = null,
}) => (
  <article className="relative flex h-full flex-col overflow-hidden bg-[#CDDFD7] px-8 py-7 lg:px-7 lg:py-6 md:px-6">
    {Icon && (
      <Icon
        className="relative z-10 h-[52px] w-[52px] text-[#0c0d0d] lg:h-11 lg:w-11"
        aria-hidden="true"
      />
    )}

    <div
      className={cn(
        'relative z-10 mb-6 flex flex-col gap-3 lg:gap-2.5 md:mb-5',
        Icon ? 'mt-[87px] xl:mt-16 lg:mt-12 md:mt-10' : 'mt-0'
      )}
    >
      <h4 className="text-2xl leading-tight font-medium tracking-extra-tight text-[#0c0d0d] lg:text-xl">
        {platform}
      </h4>
      <p className="text-lg leading-snug font-normal tracking-tight text-gray-new-20 lg:text-base">
        {description}
      </p>
    </div>

    <div className="relative z-10 mt-auto flex flex-wrap items-center gap-x-6">
      <Link
        to={href}
        className="flex min-h-11 items-center gap-2 text-base leading-none font-medium tracking-extra-tight text-[#0c0d0d] lg:text-[15px]"
        arrowClassName="text-gray-new-30 transition-[translate,colors] duration-200 group-hover:text-black"
        aria-label={`${linkText}: ${platform}`}
        withArrow
      >
        {linkText}
      </Link>
      {secondary && (
        <Link
          to={secondary.href}
          className="flex min-h-11 items-center text-base leading-none tracking-extra-tight text-gray-new-20 underline decoration-[#0c0d0d]/25 underline-offset-4 hover:decoration-[#0c0d0d] lg:text-[15px]"
        >
          {secondary.text}
        </Link>
      )}
    </div>

    <div
      className="pointer-events-none absolute top-0 right-0 h-full w-[320px] xl:w-[280px] lg:w-[240px] md:w-[220px]"
      aria-hidden="true"
      style={{
        maskImage: 'linear-gradient(224deg, #000 0%, rgba(0, 0, 0, 0) 41.2%)',
        WebkitMaskImage: 'linear-gradient(224deg, #000 0%, rgba(0, 0, 0, 0) 41.2%)',
      }}
    >
      <DotsPattern className="h-full w-full" fill="#A7C6B8" />
    </div>
  </article>
);

/* the source design's about-us "Community" band: header, rule, and a row of mint cards. */
/**
 * @param {{
 *   id?: string, title: any, label: any, heading: any, headingMuted?: any,
 *   cards: any[], columns?: number,
 * }} props
 */
const Connections = ({
  id = undefined,
  title,
  label,
  heading,
  headingMuted,
  cards,
  columns = 3,
}) => (
  <SecondarySection
    id={id}
    title={title}
    className="pb-60 lg:pt-28 lg:pb-40 md:pt-16 md:pb-[88px]"
    wrapperClassName="scroll-mt-20"
  >
    <header className="mb-16 lg:mb-14 md:mb-10">
      <SectionLabel icon="arrow">{label}</SectionLabel>

      <h3 className="mt-5 max-w-[813px] text-5xl leading-dense font-normal tracking-tighter text-pretty text-[#0c0d0d] xl:mt-[18px] xl:max-w-[700px] xl:text-[40px] lg:max-w-[580px] lg:text-[36px] md:max-w-full md:text-[26px]">
        {heading} {headingMuted && <span className="text-gray-new-40">{headingMuted}</span>}
      </h3>

      <div className="mt-6 h-px w-full bg-gray-new-50 lg:mt-5 md:mt-[18px]" aria-hidden="true" />
    </header>

    <ul
      className={cn(
        'grid gap-[31px] xl:gap-8 lg:gap-7 md:grid-cols-1 md:gap-5',
        columns === 2 ? 'grid-cols-2' : 'grid-cols-3'
      )}
    >
      {cards.map((card) => (
        <li key={card.platform} id={card.id} className="scroll-mt-24">
          <ConnectionCard {...card} />
        </li>
      ))}
    </ul>
  </SecondarySection>
);

export default Connections;

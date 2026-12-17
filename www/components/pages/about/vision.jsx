import SectionLabel from '@/components/shared/section-label';

import BlobNoisy from '@/components/pages/about/images/blob-horizontal-noise.inline.svg';
import BlobLargeNoisy from '@/components/pages/about/images/blob-large-horizontal-noise.inline.svg';
import Blob from '@/components/pages/about/images/blob.inline.svg';
import SecondarySection from '@/components/pages/about/secondary-section';

const StatCard = ({ icon: Icon = null, value, description }) => (
  <div className="flex max-w-[240px] flex-col gap-5 xl:gap-4 lg:gap-3.5 md:max-w-none">
    {Icon && <Icon aria-hidden="true" className="h-8 w-8 xl:h-7 xl:w-7 md:h-6 md:w-6" />}
    <div className="flex flex-col gap-1.5 lg:gap-1">
      <span className="text-4xl leading-dense font-normal tracking-tighter whitespace-nowrap text-[#0c0d0d] xl:text-[36px] lg:text-[28px] md:text-2xl">
        {value}
      </span>
      <p className="text-base leading-normal font-normal tracking-extra-tight text-gray-new-30 xl:text-sm xl:leading-snug md:text-[15px]">
        {description}
      </p>
    </div>
  </div>
);

/*
 * The source design's about-us "Vision" band: a statement with figures on the left, two
 * highlighted paragraphs on the right, and its noise blobs.
 */
const Vision = ({
  title,
  leftLabel,
  statement,
  statementMuted,
  stats,
  rightLabel,
  paragraphs,
  footer = null,
}) => (
  <SecondarySection title={title} className="md:pb-14">
    <div className="relative z-10 flex gap-x-[140px] xl:gap-x-32 lg:gap-x-12 md:flex-col md:gap-y-16">
      <div className="relative flex-1 before:absolute before:top-0 before:-left-8 before:h-full before:w-px before:bg-gray-new-50 xl:ml-8 md:ml-0 md:before:hidden">
        <SectionLabel icon="arrow">{leftLabel}</SectionLabel>

        <h3 className="mt-5 max-w-[736px] text-5xl leading-dense font-normal tracking-tighter text-pretty text-gray-new-40 xl:max-w-[600px] xl:text-[36px] lg:max-w-full lg:text-2xl md:mt-4 md:text-[22px]">
          <span className="text-[#0c0d0d]">{statement}</span> {statementMuted}
        </h3>

        {stats?.length > 0 && (
          <div className="mt-[160px] flex gap-x-24 xl:mt-[120px] xl:gap-x-16 lg:gap-x-8 md:mt-10 md:flex-col md:gap-y-8">
            {stats.map((stat) => (
              <StatCard key={stat.value} {...stat} />
            ))}
          </div>
        )}
      </div>

      <div className="relative grid w-[416px] content-between gap-y-12 before:absolute before:top-0 before:-left-8 before:h-full before:w-px before:bg-gray-new-50 xl:w-[320px] lg:w-[260px] md:w-full md:gap-y-4 md:before:hidden">
        <SectionLabel icon="arrow">{rightLabel}</SectionLabel>

        <div className="grid gap-y-10 xl:gap-y-9 lg:gap-y-7 md:gap-y-4">
          {paragraphs.map((paragraph, index) => (
            <p
              key={index}
              className="text-xl leading-normal tracking-tighter text-[#0c0d0d] xl:text-lg lg:text-base md:text-[16px] [&_a]:underline [&_a]:decoration-[#0c0d0d]/30 [&_a]:underline-offset-4 [&_a:hover]:decoration-[#0c0d0d] [&_mark]:rounded-sm [&_mark]:bg-[#33bf00]/25 [&_mark]:text-[#0c0d0d]"
            >
              {paragraph}
            </p>
          ))}
          {footer}
        </div>
      </div>
    </div>
    <BlobLargeNoisy
      className="pointer-events-none absolute bottom-[48%] left-[47%] -z-10 -rotate-45 xl:left-[35%] md:hidden"
      aria-hidden="true"
    />
    <BlobNoisy
      className="pointer-events-none absolute bottom-0 left-full -z-10 -rotate-[75deg] xl:left-3/4 md:hidden"
      aria-hidden="true"
    />
    <Blob
      className="pointer-events-none absolute -bottom-[30%] left-[85%] -z-10 -rotate-45 xl:left-[70%] md:hidden"
      aria-hidden="true"
    />
  </SecondarySection>
);

export default Vision;


import Container from '@/components/shared/container';
import Link from '@/components/shared/link';
import { cn } from '@/utils/cn';

import TimelineSvg from '@/components/pages/about/images/timeline.inline.svg';

/*
 * The source design's about-us timeline: a statement, then a noisy bar with entries that
 * alternate above and below it. Antifailure has no dated company milestones
 * to show, so the entries are the four stages of a run, in order.
 */
const Timeline = ({ heading, headingMuted, items }) => (
  <section className="af-about-timeline isolate overflow-hidden bg-white pt-40 pb-[200px] safe-paddings xl:pt-[136px] xl:pb-[184px] lg:pt-[88px] lg:pb-[136px] md:pt-[72px] md:pb-[88px]">
    <Container size="1600">
      <h2 className="mb-20 max-w-5xl indent-24 font-sans text-5xl leading-dense font-normal tracking-tighter text-[#0c0d0d] xl:text-4xl lg:mb-14 lg:indent-16 lg:text-[28px] md:mb-11 md:indent-0 md:text-2xl">
        {heading} <span className="text-gray-new-50">{headingMuted}</span>
      </h2>

      {/* Desktop and tablet: the bar, with stages above and below it. */}
      <div className="relative h-[340px] w-full lg:h-[380px] md:hidden">
        <ol className="grid h-full w-full grid-cols-4">
          {items.map((item, index) => (
            <li
              key={item.title}
              className={cn(
                '-ml-px border-l border-gray-new-80',
                index % 2 === 0 ? 'self-end' : 'self-start'
              )}
            >
              <div
                className={cn(
                  'relative flex h-[200px] flex-col gap-y-2.5 pr-6 pl-[18px] xl:gap-y-2 xl:pl-4 lg:h-[220px] lg:pr-4',
                  index % 2 === 0 && 'justify-end'
                )}
              >
                <span className="font-mono text-base leading-none font-normal tracking-extra-tight whitespace-nowrap text-gray-new-50 xl:text-sm">
                  {item.label}
                </span>
                <TimelineTitle item={item} />
                <p className="max-w-[300px] text-[15px] leading-snug tracking-extra-tight text-gray-new-40 lg:text-sm">
                  {item.description}
                </p>
              </div>
            </li>
          ))}
        </ol>
        <TimelineSvg
          className="absolute bottom-[140px] -z-10 h-14 w-full object-fill lg:bottom-[160px] lg:h-11"
          aria-hidden="true"
        />
      </div>

      {/* Phone: the same stages as a vertical run, each marked by its colour. */}
      <ol className="hidden md:grid md:gap-y-8">
        {items.map((item, index) => (
          <li key={item.title} className="relative border-l border-gray-new-80 pl-5">
            <span
              className={cn(
                'absolute top-0 -left-px h-full w-1',
                ['bg-[#ececeb]', 'bg-[#dcdde0]', 'bg-[#b4b7bd]', 'bg-[#33bf00]'][index] ??
                  'bg-[#b4b7bd]'
              )}
              aria-hidden="true"
            />
            <span className="font-mono text-xs leading-none tracking-extra-tight text-gray-new-50">
              {item.label}
            </span>
            <div className="mt-2">
              <TimelineTitle item={item} />
            </div>
            <p className="mt-2 text-[15px] leading-snug tracking-extra-tight text-gray-new-40">
              {item.description}
            </p>
          </li>
        ))}
      </ol>
    </Container>
  </section>
);

const TimelineTitle = ({ item }) =>
  item.link ? (
    <Link
      className={cn(
        'relative w-fit text-xl leading-snug font-normal tracking-extra-tight text-[#0c0d0d] xl:text-lg md:text-[17px]',
        'underline decoration-[#0c0d0d]/30 decoration-dashed decoration-1 underline-offset-[6px] transition-[text-decoration-color] duration-200 hover:decoration-[#0c0d0d]',
        'after:absolute after:-inset-2.5'
      )}
      to={item.link}
    >
      {item.title}
    </Link>
  ) : (
    <p className="text-xl leading-snug font-normal tracking-extra-tight text-[#0c0d0d] xl:text-lg md:text-[17px]">
      {item.title}
    </p>
  );

export default Timeline;

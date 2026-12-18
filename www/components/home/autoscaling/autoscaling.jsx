'use client';

import { m, LazyMotion, domAnimation } from 'motion/react';
import Image from 'next/image';
import { useState } from 'react';
import useInView from '@/hooks/use-in-view';

import CountingNumber from '@/components/shared/animation/counting-number';
import { STATS as AGENTRAIL_STATS } from '@/components/pages/case-studies/agentrail-facts';
import Container from '@/components/shared/container';
import autoscalingLegendIcon from '@/icons/home/autoscaling/legend/autoscaling.svg';
import dbLoadLegendIcon from '@/icons/home/autoscaling/legend/db-load.svg';
import resourceLegendIcon from '@/icons/home/autoscaling/legend/resource.svg';
import { cn } from '@/utils/cn';

import Animation from '@/components/home/autoscaling/animation';

const TABS = ['Avoid outages', 'Ship fewer errors'];

// One line per tab, read from the case study's facts. The second tab used to
// say "25 percent fewer errors shipped", which is not what Agentrail said: the
// approved quotation is that without Antifailure they would ship about 25%
// MORE errors, and it is an estimate, not a measurement. 25% more without is
// not 25% fewer with, so the figure is gone and the tab carries the count of
// problems the first run found instead.
const STATS = AGENTRAIL_STATS.slice(0, 2).map(({ value, label }) => {
  const counted = /^(~?)([\d,]+)$/.exec(value);
  return counted
    ? { prefix: counted[1], number: Number(counted[2].replaceAll(',', '')), text: `${label} at Agentrail` }
    : { value, text: label };
});

const LEGEND = [
  {
    icon: autoscalingLegendIcon,
    text: 'Antifailure twin',
  },
  {
    icon: dbLoadLegendIcon,
    text: 'Production load',
  },
  {
    icon: resourceLegendIcon,
    text: 'Seeded fixtures',
  },
];

const Autoscaling = () => {
  const [animationWrapperRef, isAnimationIntersecting] = useInView({
    triggerOnce: true,
    rootMargin: '500px 0px',
  });
  const [activeItem, setActiveItem] = useState(0);
  const { ref: statsRef, inView: isStatsInView } = useInView({ rootMargin: '200px', triggerOnce: true });

  return (
    <section
      className="autoscaling relative scroll-mt-16 overflow-hidden bg-gray-new-10 py-40 safe-paddings text-white 2xl:py-24 lg:scroll-mt-0 lg:py-20 md:py-14"
      id="autoscaling"
    >
      <Container
        className="relative grid h-full grid-cols-[14rem_1fr] gap-x-32 before:block xl:grid-cols-1 xl:px-16 xl:before:hidden lg:px-8! md:px-5!"
        size="1600"
      >
        <div className="min-w-0">
          <h2
            className={cn(
              'max-w-272 indent-24 text-4xl leading-dense tracking-tighter text-pretty text-gray-new-50',
              '2xl:max-w-240 2xl:text-[2.25rem] xl:text-[2rem] lg:indent-16 lg:text-[1.75rem] md:indent-0 md:text-[1.375rem] md:tracking-tighter'
            )}
          >
            <strong className="font-normal text-white">
              Twins take production&apos;s shape.
            </strong>{' '}
            Real row counts and real distributions, masked before anyone sees them.
          </h2>

          <div
            className={cn(
              'relative z-10 mt-17 w-max max-w-none pt-14 lg:pt-0',
              '3xl:max-w-[calc(50vw+25.5rem)] 2xl:max-w-[calc(100%+2rem)]',
              'xl:left-1/2 xl:w-full xl:max-w-none xl:-translate-x-1/2 lg:mt-10 md:mt-11 md:w-full'
            )}
            ref={animationWrapperRef}
          >
            <div className="group absolute top-0 left-0 z-20 flex lg:static lg:mb-6 md:mt-8 md:mb-4">
              {TABS.map((item, index) => (
                <button
                  className={cn(
                    'relative flex h-11 min-w-33.5 items-center justify-center border border-gray-new-30 px-4 whitespace-nowrap transition-colors duration-200',
                    'leading-none font-medium tracking-extra-tight',
                    'even:border-l-0 focus-visible:z-10',
                    'xl:h-10 xl:min-w-32.5 lg:h-9 lg:min-w-31 lg:px-3 md:text-sm',
                    index === activeItem
                      ? 'bg-gray-new-20 text-white'
                      : 'bg-gray-new-10 text-white/60 hover:bg-gray-new-20 hover:text-white'
                  )}
                  key={item}
                  type="button"
                  aria-pressed={index === activeItem}
                  onClick={() => setActiveItem(index)}
                >
                  {item}
                </button>
              ))}
            </div>
            <div className="relative aspect-1378/300 w-344.5 overflow-hidden 3xl:max-w-full xl:left-1/2 xl:w-screen xl:max-w-none xl:-translate-x-1/2 md:hidden">
              {isAnimationIntersecting && (
                <Animation className="absolute inset-0 h-full w-full" state={activeItem} key={activeItem} />
              )}
            </div>
            <div className="hidden md:block">
              {[0, 1].map((half) => (
                <div className="relative aspect-689/300 w-full" key={`${half}-${activeItem}`}>
                  <Animation className="absolute inset-0 h-full w-full" state={activeItem} half={half} />
                </div>
              ))}
            </div>

            <div className="relative z-20 flex min-h-9 items-center border-b border-gray-new-30 bg-gray-new-15 px-3 xl:left-1/2 xl:w-screen xl:-translate-x-1/2 xl:px-16 lg:px-8 md:px-5 md:py-2">
              <LazyMotion features={domAnimation}>
                {STATS.map(({ prefix, number, value, text }, index) => {
                  // The other tab's line is in the page, hidden, rather than
                  // absent. A line that exists only after a click is missing
                  // from the static HTML and from the markdown twin built from
                  // it, which is where an agent or a crawler reads this page.
                  if (index !== activeItem) {
                    return (
                      <p hidden key={index}>
                        {value ?? `${prefix}${number.toLocaleString('en-US')}`} {text}
                      </p>
                    );
                  }

                  return (
                    <m.p
                      className="font-mono text-base leading-none font-medium text-balance text-[#ACACAC] uppercase xl:text-sm lg:text-xs/snug"
                      initial={{ opacity: 0 }}
                      animate={{ opacity: 1 }}
                      transition={{ duration: 0.5 }}
                      key={index}
                      ref={statsRef}
                    >
                      <span className="font-semibold">
                        {value ?? (
                          <>
                            {prefix}
                            <CountingNumber
                              number={number}
                              transition={{ stiffness: 560, damping: 50 }}
                              started={isStatsInView}
                            />
                          </>
                        )}
                      </span>
                      <span className="ml-2 font-medium">{text}</span>
                    </m.p>
                  );
                })}
              </LazyMotion>
            </div>
          </div>

          <div className="relative z-20 mt-7 flex items-start justify-between gap-10 text-gray-new-80 3xl:grid 3xl:w-[calc(100%+(100vw-100%)/2-12rem)] 3xl:grid-cols-2 xl:mt-6 xl:w-full lg:mt-5 lg:gap-8 md:flex md:flex-col">
            <ul className="mt-1 flex flex-wrap gap-x-6 gap-y-2.5 xl:mt-0 lg:gap-x-7 xs:flex-col xs:gap-y-3">
              {LEGEND.map(({ text, icon }) => (
                <li
                  className="flex items-center gap-x-2.5 text-[0.9375rem] leading-snug tracking-extra-tight whitespace-nowrap xl:gap-x-2 md:text-sm/snug"
                  key={text}
                >
                  <Image
                    className="sm:size-3.5"
                    src={icon}
                    width={16}
                    height={16}
                    loading="lazy"
                    alt=""
                  />
                  <p>{text}</p>
                </li>
              ))}
            </ul>
            <p className="max-w-120 shrink-0 text-lg leading-normal tracking-extra-tight md:text-[0.9375rem]/snug">
              Antifailure restores each twin at production&apos;s volume and samples pg_locks every
              250 milliseconds, so a lock that waits four seconds on fixtures shows its ninety.
            </p>
          </div>
        </div>
      </Container>
    </section>
  );
};

export default Autoscaling;

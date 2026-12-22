'use client';

import { useEffect, useRef, useState } from 'react';

import StickyIndex from '@/components/home/af-anim/sticky-index';
import Container from '@/components/shared/container';
import SectionLabel from '@/components/shared/section-label';
import { cn } from '@/utils/cn';

import Animation from './animation';

const PARTS = [
  { title: 'Every page', description: 'It follows your change through the whole app.' },
  { title: 'Every kind of person', description: 'Twelve simulated people try to get things done.' },
  { title: 'Every bad day', description: 'It stops your database and checks what each page says.' },
];

// How far through the pinned stretch each part begins. The last has the longest
// hold: the page moves on after it, and it is the one worth seeing whole.
const BEGINS = [0, 0.17, 0.34];

export default function UITesting() {
  const track = useRef(null);
  // Null is before anybody has arrived.
  const [part, setPart] = useState(null);

  const measure = () => {
    const stage = track.current.firstElementChild;
    const top = parseFloat(getComputedStyle(stage).top);
    const r = track.current.getBoundingClientRect();
    return { top, r, room: r.height - stage.offsetHeight };
  };
  useEffect(() => {
    let raf = 0;
    const read = () => {
      raf = 0;
      if (!track.current) return;
      const { top, r, room } = measure();
      const gone = (top - r.top) / room;
      setPart(r.top > window.innerHeight * 0.55 ? null : Math.max(0, BEGINS.findLastIndex((b) => gone >= b)));
    };
    const ask = () => {
      raf ||= requestAnimationFrame(read);
    };
    ask();
    window.addEventListener('scroll', ask, { passive: true });
    window.addEventListener('resize', ask);
    return () => {
      cancelAnimationFrame(raf);
      window.removeEventListener('scroll', ask);
      window.removeEventListener('resize', ask);
    };
  }, []);
  const goTo = (i) => {
    const { top, r, room } = measure();
    window.scrollTo({ top: window.scrollY + r.top - top + room * (BEGINS[i] + 0.1), behavior: 'smooth' });
  };

  return (
    <section className="ui-testing relative bg-black-pure pt-40 pb-20 safe-paddings text-white 2xl:pt-32 2xl:pb-16 md:pt-28 md:pb-10 sm:pt-24" id="ui-testing" aria-labelledby="ui-testing-heading">
      <StickyIndex label="TEST IT LIKE A USER" number="03" className="pt-3.25" />
      <Container className="grid grid-cols-[22rem_minmax(0,1fr)] xl:grid-cols-[16rem_minmax(0,1fr)] lg:grid-cols-1 lg:gap-y-10 md:gap-y-8" size="1600">
        <div className="invisible pt-3.25 lg:visible lg:pt-0">
          <SectionLabel theme="white">TEST IT LIKE A USER</SectionLabel>
          <span className="mt-4.25 block font-mono text-[8rem] leading-none tracking-tighter text-gray-new-10 xl:text-[6rem] md:mt-2 md:text-[5rem]" aria-hidden="true">
            03
          </span>
        </div>
        <header className="min-w-0">
          <h2 className="ml-px max-w-[1182px] indent-24 text-5xl leading-dense font-normal tracking-tighter text-pretty text-gray-new-50 2xl:text-[2.75rem] xl:ml-0 xl:indent-16 xl:text-[2.25rem] lg:indent-0 md:text-[1.75rem]" id="ui-testing-heading">
            <span className="text-white">Find the bugs your users would.</span> Antifailure opens your app, uses it the way people do, and shows you what broke.
          </h2>
        </header>
      </Container>

      {/* The picture stays put for about a screen and a half of scrolling. */}
      <div className="ut-track" ref={track}>
        <div className="ut-stage">
          <Container className="grid h-full w-full grid-cols-[22rem_minmax(0,1fr)] items-center xl:grid-cols-[16rem_minmax(0,1fr)] lg:grid-cols-1 lg:grid-rows-[auto_minmax(0,1fr)] lg:gap-y-5" size="1600">
            <ul className="flex max-w-64 min-w-0 flex-col gap-12 lg:grid lg:w-full lg:max-w-none lg:grid-cols-3 lg:gap-x-8 md:grid-cols-1">
              {PARTS.map(({ title, description }, i) => (
                <li key={title} className={cn('transition-opacity duration-300 md:col-start-1 md:row-start-1', (part ?? 0) === i ? 'opacity-100' : 'opacity-35 md:pointer-events-none md:opacity-0')}>
                  <button className="flex cursor-pointer flex-col gap-2 text-left focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-current" type="button" aria-current={(part ?? 0) === i ? 'step' : undefined} onClick={() => goTo(i)}>
                    <h3 className="text-base leading-tight font-normal tracking-extra-tight text-white">{title}</h3>
                    <p className="text-base leading-tight font-normal tracking-extra-tight text-gray-new-50">{description}</p>
                  </button>
                </li>
              ))}
            </ul>
            <div className="h-full min-h-0 min-w-0">
              <Animation part={part} />
            </div>
          </Container>
        </div>
      </div>
    </section>
  );
}

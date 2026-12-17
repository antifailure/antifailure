'use client';

import useThrottleCallback from '@/hooks/use-throttle-callback';
import { useEffect, useRef, useState } from 'react';

import { cn } from '@/utils/cn';

// Neon's Lakebase capability index: a sticky list whose dot follows the scroll.
const SectionNavigation = ({ items }) => {
  const [activeId, setActiveId] = useState(items[0].id);
  const navigationRef = useRef(null);

  const update = useThrottleCallback(() => {
    if (!navigationRef.current) return;
    const links = navigationRef.current.querySelectorAll('li');
    let next = items[0].id;
    items.forEach(({ id }, index) => {
      const section = document.getElementById(id);
      const link = links[index];
      if (section && link && section.getBoundingClientRect().top <= link.getBoundingClientRect().top) {
        next = id;
      }
    });
    setActiveId(next);
  }, 100);

  useEffect(() => {
    update();
    window.addEventListener('scroll', update, { passive: true });
    window.addEventListener('resize', update, { passive: true });
    return () => {
      window.removeEventListener('scroll', update);
      window.removeEventListener('resize', update);
    };
  }, [update]);

  return (
    <nav className="h-full" ref={navigationRef} aria-label="Twin capabilities">
      <ol className="sticky top-36 z-10 flex w-56 flex-col gap-y-1.5">
        {items.map(({ id, label }) => {
          const isActive = activeId === id;
          return (
            <li key={id}>
              <a
                className={cn(
                  'relative flex items-center gap-x-2.5 py-1.5 pl-[18px] whitespace-nowrap',
                  'text-[15px] leading-none tracking-[-0.02em] transition-colors duration-200',
                  'before:absolute before:top-1/2 before:left-0 before:size-2 before:-translate-y-1/2 before:rounded-full before:transition-colors before:duration-200',
                  isActive ? 'text-[#0c0d0d] before:bg-[#0c0d0d]' : 'text-[#5b5f68] hover:text-[#0c0d0d]'
                )}
                href={`#${id}`}
                aria-current={isActive ? 'location' : undefined}
                onClick={(event) => {
                  event.preventDefault();
                  const section = document.getElementById(id);
                  if (section) {
                    setActiveId(id);
                    section.scrollIntoView({ behavior: 'smooth', block: 'start' });
                  }
                }}
              >
                {label}
              </a>
            </li>
          );
        })}
      </ol>
    </nav>
  );
};

export default SectionNavigation;

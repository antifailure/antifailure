'use client';

import { useCallback, useEffect, useRef, useState } from 'react';

import { cn } from '@/utils/cn';

import { TocIcon } from '@/components/pages/blog/icons';

const ANCHOR_SCROLL_MARGIN = 130;

// Neon's TableOfContents (components/shared/table-of-contents), one level deep,
// with the same "On this page" heading and the same scroll-following highlight.
const TableOfContents = ({ items }) => {
  const titles = useRef([]);
  const [current, setCurrent] = useState(null);

  useEffect(() => {
    titles.current = items.map(({ id }) => document.getElementById(id)).filter(Boolean);
  }, [items]);

  const update = useCallback(() => {
    const index = titles.current.findIndex(
      (anchor) => anchor.getBoundingClientRect().top - ANCHOR_SCROLL_MARGIN >= 0
    );
    const idx = index === -1 ? titles.current.length - 1 : Math.max(index - 1, 0);
    setCurrent(titles.current[idx]?.id ?? null);
  }, []);

  useEffect(() => {
    let frame = null;
    const onScroll = () => {
      if (frame) return;
      frame = requestAnimationFrame(() => {
        frame = null;
        update();
      });
    };
    update();
    window.addEventListener('scroll', onScroll, { passive: true });
    return () => {
      window.removeEventListener('scroll', onScroll);
      if (frame) cancelAnimationFrame(frame);
    };
  }, [update]);

  const handleClick = (event, id) => {
    const element = document.getElementById(id);
    if (!element) return;
    event.preventDefault();
    const top = element.getBoundingClientRect().top + window.scrollY - (ANCHOR_SCROLL_MARGIN - 1);
    const reduce = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    window.scrollTo({ top, behavior: reduce ? 'auto' : 'smooth' });
    window.history.pushState({}, '', `#${id}`);
  };

  if (items.length === 0) return null;

  return (
    <nav aria-label="On this page">
      <h2 className="mb-6 flex items-center gap-2 text-sm leading-none font-medium tracking-extra-tight text-[#0c0d0d]">
        <TocIcon className="size-3 shrink-0" />
        On this page
      </h2>
      <ul className="flex flex-col gap-3">
        {items.map(({ id, title }) => (
          <li key={id}>
            <a
              className={cn(
                'flex items-start text-sm leading-snug tracking-extra-tight transition-colors duration-200',
                current === id ? 'text-[#0c0d0d]' : 'text-gray-new-40 hover:text-[#0c0d0d]'
              )}
              href={`#${id}`}
              aria-current={current === id ? 'location' : undefined}
              onClick={(event) => handleClick(event, id)}
            >
              {title}
            </a>
          </li>
        ))}
      </ul>
    </nav>
  );
};

export default TableOfContents;

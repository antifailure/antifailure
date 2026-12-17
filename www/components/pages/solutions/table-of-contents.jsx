'use client';

import { useCallback, useEffect, useState } from 'react';

import { cn } from '@/utils/cn';

import TOCIcon from '@/components/pages/solutions/toc.inline.svg';

/*
 * Neon's template "On this page" list (shared/table-of-contents, template mode:
 * sub-items always open, a hairline marks the active one), trimmed to what these
 * pages need. Plain anchors with a smooth scroll that clears the sticky header.
 */
const OFFSET = 130;

const TableOfContents = ({ items }) => {
  const [current, setCurrent] = useState(null);

  const flat = items.flatMap((item) => [item.id, ...(item.items || []).map((s) => s.id)]);

  const update = useCallback(() => {
    const anchors = flat.map((id) => document.getElementById(id)).filter(Boolean);
    const idx = anchors.findIndex((a) => a.getBoundingClientRect().top - OFFSET >= 0);
    const pick = idx === -1 ? anchors.length - 1 : Math.max(idx - 1, 0);
    setCurrent(anchors[pick]?.id ?? null);
  }, [flat.join('|')]);

  useEffect(() => {
    update();
    let raf = 0;
    const onScroll = () => {
      cancelAnimationFrame(raf);
      raf = requestAnimationFrame(update);
    };
    window.addEventListener('scroll', onScroll, { passive: true });
    return () => {
      cancelAnimationFrame(raf);
      window.removeEventListener('scroll', onScroll);
    };
  }, [update]);

  const go = (e, id) => {
    const el = document.getElementById(id);
    if (!el) return;
    e.preventDefault();
    const reduce = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    window.scrollTo({
      top: el.getBoundingClientRect().top + window.pageYOffset - OFFSET + 1,
      behavior: reduce ? 'auto' : 'smooth',
    });
    history.replaceState(null, '', `#${id}`);
  };

  const linkClass = (active) =>
    cn(
      'block text-sm leading-snug font-normal tracking-extra-tight transition-colors duration-200',
      active ? 'text-[var(--af-ink)]' : 'text-gray-new-40 hover:text-[var(--af-ink)]'
    );

  return (
    <nav aria-label="On this page">
      <h2 className="mb-6 flex items-center gap-2 text-sm leading-none font-medium tracking-extra-tight text-[var(--af-ink)]">
        <TOCIcon className="size-3 shrink-0" aria-hidden />
        On this page
      </h2>
      <ul className="flex flex-col gap-3">
        {items.map((item) => (
          <li key={item.id}>
            <a
              className={linkClass(current === item.id || item.items?.some((s) => s.id === current))}
              href={`#${item.id}`}
              onClick={(e) => go(e, item.id)}
            >
              {item.title}
            </a>
            {item.items?.length > 0 && (
              <ul className="relative mt-3 flex flex-col gap-3 pl-4 before:absolute before:inset-y-0 before:left-0 before:w-px before:bg-[var(--af-line)]">
                {item.items.map((sub) => (
                  <li
                    key={sub.id}
                    className={cn(
                      'relative before:absolute before:inset-y-0 before:-left-4 before:w-px before:bg-[var(--af-ink)] before:transition-opacity before:duration-200',
                      sub.id === current ? 'before:opacity-100' : 'before:opacity-0'
                    )}
                  >
                    <a className={linkClass(sub.id === current)} href={`#${sub.id}`} onClick={(e) => go(e, sub.id)}>
                      {sub.title}
                    </a>
                  </li>
                ))}
              </ul>
            )}
          </li>
        ))}
      </ul>
    </nav>
  );
};

export default TableOfContents;

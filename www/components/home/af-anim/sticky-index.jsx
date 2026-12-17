'use client';

import { useEffect, useRef, useState } from 'react';

import Container from '@/components/shared/container';
import SectionLabel from '@/components/shared/section-label';

const CONTENT = 'h1, h2, h3, h4, p, li, blockquote, figure, img, canvas, table, svg';

/*
 * A section's label and number, pinned under the header while the section
 * scrolls and released when the section ends. Whenever the section's own
 * content passes under it, it steps aside, and comes back once the column is
 * clear. The in-flow copy keeps the grid's spacing and takes over on narrow
 * screens, where the grid is one column.
 */
const StickyIndex = ({ label, number, className }) => {
  const layerRef = useRef(null);
  const pinRef = useRef(null);
  const [clear, setClear] = useState(true);

  useEffect(() => {
    const layer = layerRef.current;
    const pin = pinRef.current;
    const section = layer?.parentElement;
    if (!section || !pin) return undefined;
    let raf = 0;

    const check = () => {
      raf = 0;
      const box = pin.getBoundingClientRect();
      if (!box.width) return;
      const hit = [...section.querySelectorAll(CONTENT)].some((el) => {
        if (layer.contains(el) || el.closest('.invisible') || el.closest('[aria-hidden="true"].af-ghost')) return false;
        const r = el.getBoundingClientRect();
        if (!r.width || !r.height || r.width > window.innerWidth * 0.9) return false;
        return r.left < box.right && r.right > box.left && r.top < box.bottom && r.bottom > box.top;
      });
      setClear(!hit);
    };
    const onScroll = () => {
      if (!raf) raf = requestAnimationFrame(check);
    };
    check();
    window.addEventListener('scroll', onScroll, { passive: true });
    window.addEventListener('resize', onScroll);
    return () => {
      cancelAnimationFrame(raf);
      window.removeEventListener('scroll', onScroll);
      window.removeEventListener('resize', onScroll);
    };
  }, []);

  return (
    <div className="pointer-events-none absolute inset-0 z-0 lg:hidden" ref={layerRef} aria-hidden="true">
      <Container className="h-full" size="1600">
        <div
          className={`sticky top-28 w-fit transition-opacity duration-200 ${clear ? 'opacity-100' : 'opacity-0'} ${className ?? ''}`}
          ref={pinRef}
        >
          <SectionLabel theme="white">{label}</SectionLabel>
          <span className="mt-4.25 block font-mono text-[8rem] leading-none tracking-tighter text-gray-new-10 xl:text-[6rem]">
            {number}
          </span>
        </div>
      </Container>
    </div>
  );
};

export default StickyIndex;

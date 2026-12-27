'use client';

import { useContext, useEffect } from 'react';

import Link from '@/components/shared/link';
import { TopbarContext } from '@/contexts/topbar-context';
import ChevronIcon from '@/icons/chevron-down.inline.svg';
import { cn } from '@/utils/cn';

import './topbar.css';

const CELL = 12;
const COLUMNS = 60;
const GREENS = ['#35b100', '#a9e2b0', '#cfeed4', '#1f4d36'];

/**
 * The floor the drawings on the home page stand on, seen from above: a grid with green blocks, many at the edge of the
 * page and fewer towards the words. Whole numbers only, so the server and the browser draw the same blocks.
 */
const blocks = (seed) => {
  const out = [];
  let n = seed;
  for (let x = 0; x < COLUMNS; x += 1) {
    for (let y = 0; y < 3; y += 1) {
      n = (n * 1103 + 12345) % 65521;
      if (n % 100 < 46 - x * 2) out.push({ x, y, fill: GREENS[(n >> 5) % 11 > 9 ? 3 : (n >> 5) % 3] });
    }
  }
  // a fourth row, seen only on a phone, where the bar is taller so a thumb can hit it
  for (let x = 0; x < COLUMNS; x += 1) {
    n = (n * 1103 + 12345) % 65521;
    if (n % 100 < 46 - x * 2) out.push({ x, y: 3, fill: GREENS[(n >> 5) % 3] });
  }
  return out;
};
const SIDES = { left: blocks(7), right: blocks(231) };

const Floor = ({ side }) => (
  <svg
    className={cn('topbar-floor', side)}
    width={COLUMNS * CELL}
    height={4 * CELL}
    viewBox={`0 0 ${COLUMNS * CELL} ${4 * CELL}`}
    aria-hidden
  >
    {SIDES[side].map(({ x, y, fill }) => (
      <rect key={`${x}-${y}`} x={x * CELL} y={y * CELL} width={CELL} height={CELL} fill={fill} />
    ))}
    <path
      d={`${Array.from({ length: COLUMNS }, (_, x) => `M${(x + 1) * CELL - 0.5} 0V48`).join('')}M0 11.5H${COLUMNS * CELL}M0 23.5H${COLUMNS * CELL}M0 35.5H${COLUMNS * CELL}`}
    />
  </svg>
);

const TopbarClient = ({ text, action, link }) => {
  const { setHasTopbar } = useContext(TopbarContext);

  useEffect(() => {
    setHasTopbar(true);

    return () => {
      setHasTopbar(false);
    };
  }, [setHasTopbar]);

  // An aside so the announcement is a landmark of its own: a link outside every
  // landmark is invisible to a screen reader's landmark list, and check-seo
  // refuses one on any page.
  return (
    <aside aria-label="Announcement">
      <Link
        className={cn(
          'group relative z-50 h-9 lg:h-11 w-full overflow-hidden px-4 py-2.5 safe-paddings',
          'flex items-center justify-center',
          'topbar border-b',
          'focus-visible:-outline-offset-2'
        )}
        to={link.url}
        target={link.target || undefined}
      >
        <div className="relative z-10 -mb-px grid grid-cols-[1fr_auto] gap-x-1.5">
          <span
            className={cn(
              'truncate text-sm leading-none font-medium tracking-extra-tight',
              'xl:max-w-[790px] lg:max-w-[482px] sm:max-w-[calc(100vw-64px)]',
              'text-black-pure'
            )}
          >
            {text} <span className="topbar-action">{action}</span>
          </span>
          <ChevronIcon className="origin-center -rotate-90 text-black-pure opacity-40" aria-hidden />
        </div>

        <Floor side="left" />
        <Floor side="right" />
      </Link>
    </aside>
  );
};

export default TopbarClient;

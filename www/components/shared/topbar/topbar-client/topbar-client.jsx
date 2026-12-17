'use client';

import Image from 'next/image';
import { useContext, useEffect } from 'react';

import Link from '@/components/shared/link';
import { TopbarContext } from '@/contexts/topbar-context';
import ChevronIcon from '@/icons/chevron-down.inline.svg';
import { cn } from '@/utils/cn';

import leftPatternLG from '@/components/shared/topbar/topbar-client/images/left-pattern-lg.png';
import leftPatternSM from '@/components/shared/topbar/topbar-client/images/left-pattern-sm.png';
import leftPatternXL from '@/components/shared/topbar/topbar-client/images/left-pattern-xl.png';
import leftPatternXS from '@/components/shared/topbar/topbar-client/images/left-pattern-xs.png';
import leftPattern from '@/components/shared/topbar/topbar-client/images/left-pattern.png';
import rightPatternLG from '@/components/shared/topbar/topbar-client/images/right-pattern-lg.png';
import rightPatternSM from '@/components/shared/topbar/topbar-client/images/right-pattern-sm.png';
import rightPatternXL from '@/components/shared/topbar/topbar-client/images/right-pattern-xl.png';
import rightPattern from '@/components/shared/topbar/topbar-client/images/right-pattern.png';

const Pattern = ({ src, isRight, className }) => (
  <Image
    className={cn(
      'pointer-events-none absolute top-0 z-0 h-9 w-auto',
      isRight ? 'right-0' : 'left-0',
      className
    )}
    src={src}
    alt=""
    priority
  />
);

const TopbarClient = ({ text, link }) => {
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
          'group relative z-50 h-9 w-full overflow-hidden px-4 py-2.5 safe-paddings',
          'flex items-center justify-center',
          'border-b border-gray-new-90 bg-[#EBF5F0]',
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
              'text-black-pure transition-colors duration-200 group-hover:text-gray-new-40'
            )}
          >
            {text}
          </span>
          <ChevronIcon className="origin-center -rotate-90 text-black-pure opacity-40" aria-hidden />
        </div>

        <Pattern className="2xl:hidden" src={leftPattern} />
        <Pattern className="2xl:hidden" src={rightPattern} isRight />
        <Pattern className="hidden 2xl:block xl:hidden" src={leftPatternXL} />
        <Pattern className="hidden 2xl:block xl:hidden" src={rightPatternXL} isRight />
        <Pattern className="hidden xl:block lg:hidden" src={leftPatternLG} />
        <Pattern className="hidden xl:block lg:hidden" src={rightPatternLG} isRight />
        <Pattern className="hidden lg:block md:hidden" src={leftPatternSM} />
        <Pattern className="hidden lg:block md:hidden" src={rightPatternSM} isRight />
        <Pattern className="hidden md:block" src={leftPatternXS} />
      </Link>
    </aside>
  );
};

export default TopbarClient;

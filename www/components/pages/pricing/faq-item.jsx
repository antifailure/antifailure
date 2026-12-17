'use client';

import { LazyMotion, domAnimation, m, useReducedMotion } from 'motion/react';
import { useEffect, useState } from 'react';

import { cn } from '@/utils/cn';

const variantsAnimation = {
  open: { opacity: 1, height: 'auto', pointerEvents: 'auto' },
  closed: { opacity: 0, height: 0, pointerEvents: 'none' },
};

// Neon's shared FAQ item, drawn for the light page.
const Item = ({ question, answer, id = null, initialState = 'closed', index }) => {
  const [isOpen, setIsOpen] = useState(initialState === 'open');
  const shouldReduceMotion = useReducedMotion();

  const handleOpen = () => {
    if (isOpen && id && window.location.hash === `#${id}`) {
      window.history.replaceState(null, '', `${window.location.pathname}${window.location.search}`);
    }
    setIsOpen(!isOpen);
  };

  useEffect(() => {
    if (!id) return undefined;

    let timeout;
    const openIfTargeted = () => {
      if (window.location.hash !== `#${id}`) return;
      clearTimeout(timeout);
      timeout = setTimeout(() => setIsOpen(true), 700);
    };

    openIfTargeted();
    window.addEventListener('hashchange', openIfTargeted);

    return () => {
      clearTimeout(timeout);
      window.removeEventListener('hashchange', openIfTargeted);
    };
  }, [id]);

  return (
    <li
      className="-mx-1 scroll-mt-24 overflow-hidden border-b border-[var(--af-line)] px-1 py-[19px] last:border-0 xl:py-[18px] md:py-[14px]"
      id={id}
    >
      <h3 className="text-xl leading-snug font-medium tracking-tighter text-[var(--af-ink)] lg:text-lg">
        <button
          className="group relative flex min-h-11 w-full items-center justify-between gap-4 text-left"
          type="button"
          aria-expanded={isOpen}
          aria-controls={`af-pricing-panel-${index}`}
          onClick={handleOpen}
        >
          <span>{question}</span>
          <span
            className={cn(
              'mr-2.5 h-2 w-2 shrink-0 transform border-t border-l border-[#61646b] transition duration-300',
              'motion-reduce:transition-none',
              isOpen ? 'mt-1 rotate-[405deg]' : '-mt-1 rotate-[225deg]'
            )}
            aria-hidden
          />
        </button>
      </h3>
      <LazyMotion features={domAnimation}>
        <m.div
          id={`af-pricing-panel-${index}`}
          aria-hidden={!isOpen}
          inert={!isOpen}
          initial={initialState}
          animate={isOpen ? 'open' : 'closed'}
          variants={variantsAnimation}
          transition={
            shouldReduceMotion
              ? { duration: 0 }
              : { opacity: { duration: 0.2 }, height: { duration: 0.3 } }
          }
        >
          <div
            className={cn(
              'pt-3 pr-[52px]',
              'text-[16px] leading-normal font-normal tracking-extra-tight text-[#4b4e55] dark:text-gray-new-60',
              'lg:pr-[50px] lg:leading-snug md:pt-2 md:pr-0 md:text-[15px]',
              '[&_p+p]:mt-2',
              '[&_code]:rounded [&_code]:bg-[var(--af-off)] [&_code]:px-1 [&_code]:py-px [&_code]:font-mono [&_code]:text-[14px]',
              '[&_a]:text-[var(--af-ink)] [&_a]:underline [&_a]:decoration-[var(--af-line-strong)] [&_a]:underline-offset-2 [&_a]:transition-colors [&_a]:duration-200 [&_a:hover]:decoration-[var(--af-ink)]'
            )}
            dangerouslySetInnerHTML={{ __html: answer }}
          />
        </m.div>
      </LazyMotion>
    </li>
  );
};

export default Item;


import Button from '@/components/shared/button';
import Container from '@/components/shared/container';
import Link from '@/components/shared/link';
import SectionLabel from '@/components/shared/section-label';
import LINKS from '@/constants/links';
import { cn } from '@/utils/cn';

import { HUB, VERTICALS } from '@/components/pages/solutions/data';
import DotsPattern from '@/components/pages/solutions/dots-pattern.inline.svg';
import PLATES from '@/components/pages/solutions/plates';

/* Neon's use-cases hero (components/pages/use-cases/hero), on paper. */
export const HubHero = () => (
  <section className="relative mt-40 safe-paddings xl:mt-[144px] lg:mt-20 md:mt-12">
    <Container size="960">
      <SectionLabel theme="black" icon="arrow">
        {HUB.label}
      </SectionLabel>
      <h1 className="mt-5 max-w-3xl text-[3.75rem] leading-dense font-normal tracking-tighter text-balance text-[var(--af-ink)] xl:text-[3.25rem] lg:max-w-[560px] lg:text-[2.75rem] md:mt-4 md:max-w-full md:text-[2rem]">
        {HUB.heading}
      </h1>
      <p className="mt-6 max-w-[672px] text-lg leading-normal tracking-extra-tight text-gray-new-40 xl:mt-5 lg:mt-[18px] lg:max-w-[581px] lg:text-base md:mt-4 md:max-w-full md:text-[0.9375rem] md:leading-snug">
        {HUB.lead}
      </p>
      <Button
        className="mt-9 h-11 px-7 text-base font-medium tracking-extra-tight xl:mt-8 lg:mt-7 md:mt-6"
        theme="white-filled"
        size="new"
        to={LINKS.requestDemo}
      >
        Request a demo
      </Button>

      <dl className="mt-20 grid grid-cols-3 gap-x-8 border-t border-[var(--af-line)] xl:mt-16 lg:mt-14 md:mt-12 md:grid-cols-1">
        {HUB.fits.map((fit) => (
          <div key={fit.title} className="pt-5 md:border-b md:border-[var(--af-line)] md:pb-5 md:last:border-b-0">
            <dt className="text-base leading-snug font-medium tracking-extra-tight text-[var(--af-ink)]">
              {fit.title}
            </dt>
            <dd className="mt-1.5 text-[0.9375rem] leading-snug tracking-extra-tight text-gray-new-40">
              {fit.body}
            </dd>
          </div>
        ))}
      </dl>
      <p className="mt-6 text-[0.9375rem] leading-snug tracking-extra-tight text-gray-new-40 md:mt-4">
        {HUB.fitsNote}
      </p>
    </Container>
  </section>
);

/* 24px line icons, tinted with the card's green like Neon's card icons. */
const CardIcon = ({ name }) => {
  const common = {
    className: 'size-6 text-[var(--af-green)] md:size-5',
    viewBox: '0 0 24 24',
    fill: 'none',
    stroke: 'currentColor',
    strokeWidth: 1.6,
    'aria-hidden': true,
  };
  if (name === 'saas') {
    return (
      <svg {...common}>
        <rect x="3" y="4" width="18" height="16" />
        <path d="M3 9h18M9 9v11M15 9v11" />
      </svg>
    );
  }
  if (name === 'fintech') {
    return (
      <svg {...common}>
        <path d="M5 3h14v18l-2.33-1.5L14.33 21 12 19.5 9.67 21 7.33 19.5 5 21z" />
        <path d="M8.5 8h7M8.5 12h7M8.5 16h4" />
      </svg>
    );
  }
  if (name === 'marketplaces') {
    return (
      <svg {...common}>
        <rect x="2.5" y="4" width="7" height="6" />
        <rect x="14.5" y="14" width="7" height="6" />
        <path d="M9.5 7h6.5v4M14.5 17H8v-4" />
        <path d="M14 9.5l2 2 2-2M10 14.5l-2-2-2 2" />
      </svg>
    );
  }
  return (
    <svg {...common}>
      <ellipse cx="12" cy="5.5" rx="8" ry="2.5" />
      <path d="M4 5.5v13c0 1.4 3.6 2.5 8 2.5s8-1.1 8-2.5v-13" />
      <path d="M4 12c0 1.4 3.6 2.5 8 2.5s8-1.1 8-2.5" />
    </svg>
  );
};

/*
 * Neon's UseCaseCard: copy, link and tags on the left; the right column held a
 * customer logo and quote. Antifailure has no quote per vertical, so the right
 * column shows the vertical's own plate instead.
 */
const UseCaseCard = ({ slug, name, icon, card, tags, cardPlate }) => {
  const Plate = PLATES[cardPlate];
  return (
    <article
      className={cn(
        'relative flex min-h-[403px] overflow-hidden border border-[var(--af-line-strong)] bg-[var(--af-paper)]',
        'lg:min-h-[349px]',
        'md:flex-col'
      )}
    >
      <div
        className="pointer-events-none absolute top-2 right-2 aspect-square h-full text-[var(--af-line-strong)] lg:h-[328px] md:hidden"
        style={{
          maskImage: 'linear-gradient(224deg, #000 0%, rgba(0, 0, 0, 0) 41.2%)',
          WebkitMaskImage: 'linear-gradient(224deg, #000 0%, rgba(0, 0, 0, 0) 41.2%)',
        }}
        aria-hidden
      >
        <DotsPattern className="h-full w-full rotate-180" />
      </div>

      <div className="relative z-10 flex w-[440px] shrink-0 flex-col justify-between border-r border-[var(--af-line-strong)] bg-[#fafafa] p-8 lg:w-[42%] lg:p-7 md:w-full md:border-r-0 md:border-b md:p-5 md:pb-6">
        <div className="flex flex-col gap-6 lg:gap-5 md:gap-4">
          <CardIcon name={icon} />
          <div className="flex flex-col gap-2 md:gap-1.5">
            <h2 className="text-[1.75rem] leading-snug tracking-tighter text-[var(--af-ink)] lg:text-2xl md:text-xl">
              {name}
            </h2>
            <p className="text-base leading-normal tracking-extra-tight text-gray-new-40 lg:text-[0.9375rem] lg:leading-snug">
              {card}
            </p>
          </div>
          <Link
            className={cn(
              'flex min-h-11 w-fit items-center gap-2 text-base leading-none font-medium tracking-extra-tight lg:text-[0.9375rem]',
              '[&>svg]:text-gray-new-40! [&>svg]:transition-all!',
              'hover:text-[var(--af-deep)]! [&:hover>svg]:text-[var(--af-deep)]!'
            )}
            theme="black"
            to={`/solutions/${slug}`}
            withArrow
          >
            Learn more
          </Link>
        </div>
        <ul className="mt-8 flex flex-wrap gap-3.5 md:mt-6 md:gap-3">
          {tags.map((tag) => (
            <li
              className="flex h-[30px] items-center rounded-sm bg-[#efeff0] px-2 py-1.5 md:h-[26px] md:px-1.5"
              key={tag}
            >
              <span className="font-mono text-xs leading-none font-medium text-gray-new-30 uppercase md:text-[0.625rem]">
                {tag}
              </span>
            </li>
          ))}
        </ul>
      </div>

      <div className="relative z-10 flex min-w-0 flex-1 items-center p-8 lg:p-7 md:p-5">
        <div className="w-full">{Plate && <Plate />}</div>
      </div>
    </article>
  );
};

export const UseCaseCards = () => (
  <section className="pt-24 pb-48 safe-paddings xl:pt-[88px] lg:pt-20 lg:pb-32 md:pt-16 md:pb-24">
    <Container className="flex flex-col gap-11 xl:gap-10 lg:gap-8" size="960">
      {VERTICALS.map((v) => (
        <UseCaseCard key={v.slug} {...v} />
      ))}
    </Container>
  </section>
);

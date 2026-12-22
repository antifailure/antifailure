import Container from '@/components/shared/container';

import AgentrailWordmark from '@/components/pages/case-studies/agentrail-wordmark';
import Link from '@/components/shared/link';
import { QUOTE, SPOKESPERSON, STATS } from '@/components/pages/case-studies/agentrail-facts';

/*
 * Neon's "From your first five users" band: a large two-line heading, a lead,
 * a rule, then a slide with tags and a short story beside a quote card. There
 * is one true story to tell, so there is one slide and no carousel controls.
 * Every figure, the quotation and the name come from agentrail-facts.ts, the
 * approved record the case study itself reads.
 */

// The quotation is cut at its first sentence, the one about what was caught.
const [CAUGHT] = QUOTE.split(/(?<=\.)\s/);
const HIGHLIGHT = 'migration merge errors';
const [BEFORE, AFTER] = CAUGHT.split(HIGHLIGHT);
const TAGS = [`${STATS[0].value} commits in four weeks`, `${STATS[1].value} fixed the same day`];

const Customer = () => (
  <section
    className="relative overflow-hidden bg-[#E4F1EB] py-40 safe-paddings text-[#0c0d0d] xl:py-32 lg:py-24 md:py-20 sm:py-16"
    aria-labelledby="af-product-customer-title"
  >
    <Container className="z-10" size="1344">
      <h2
        className="max-w-[1056px] text-[5rem] leading-none tracking-tighter xl:max-w-[880px] xl:text-[4rem] lg:max-w-[760px] lg:text-[3.25rem] md:text-[2.5rem] sm:text-[2.25rem]"
        id="af-product-customer-title"
      >
        Tested on a copy, <br className="md:hidden" /> before it shipped.
      </h2>
      <p className="mt-6 max-w-[792px] text-lg leading-normal tracking-extra-tight text-gray-new-40 md:text-base">
        Small teams and enterprises run the same Antifailure engine on their own infrastructure.
      </p>

      <div className="mt-16 border-t border-[#7d8a84] pt-[27px] md:mt-12">
        <div className="grid grid-cols-[minmax(0,36rem)_minmax(0,36rem)] justify-between gap-x-20 lg:grid-cols-1 lg:gap-y-12 md:gap-y-10">
          <div className="flex min-h-[326px] flex-col justify-between lg:min-h-0 lg:gap-y-16 md:gap-y-10">
            <ul className="flex flex-wrap items-start gap-3.5">
              {TAGS.map((tag) => (
                <li
                  className="flex items-center bg-[rgba(205,223,215,0.75)] px-3.5 py-3 font-mono text-[15px] leading-none font-medium text-[#303236] uppercase sm:px-3 sm:py-2.5 sm:text-xs"
                  key={tag}
                >
                  {tag}
                </li>
              ))}
            </ul>

            <div className="max-w-[463px]">
              <h3 className="text-[28px] leading-tight tracking-extra-tight md:text-2xl sm:text-[22px]">
                Agentrail
              </h3>
              <p className="mt-3 text-lg leading-normal tracking-extra-tight text-gray-new-40 md:text-base">
                Antifailure ran across about 7,000 Agentrail commits in four weeks, and all four
                problems from the first run were fixed and released the same day.
              </p>
              <Link
                className="mt-5 text-base font-medium tracking-extra-tight text-[#0c0d0d] underline decoration-black/30 underline-offset-4 transition-colors duration-200 hover:decoration-black"
                to="/case-studies/agentrail"
                withArrow
              >
                Read the case study
              </Link>
            </div>
          </div>

          <figure className="relative flex min-h-[326px] flex-col overflow-hidden bg-[#CDDFD7] p-8 sm:min-h-0 sm:p-6">
            <AgentrailWordmark className="h-6 w-auto self-start text-[#0c0d0d]" />
            <blockquote className="mt-auto max-w-[495px] pt-12 font-mono text-lg leading-[1.375] tracking-extra-tight text-[#303236] sm:pt-8 sm:text-base">
              “{BEFORE}
              <mark className="bg-[rgba(57,165,125,0.6)] px-px text-[#0c0d0d]">{HIGHLIGHT}</mark>
              {AFTER}”
            </blockquote>
            <figcaption className="mt-5 flex items-center gap-3 font-mono text-[15px] leading-[1.375] tracking-extra-tight text-[#4b4e55] sm:text-sm">
              <img
                className="size-10 shrink-0 object-cover"
                src={SPOKESPERSON.photo}
                width={40}
                height={40}
                alt=""
              />
              <span>
                <span className="font-medium text-[#303236]">{SPOKESPERSON.name}</span>,{' '}
                {SPOKESPERSON.role}
              </span>
            </figcaption>
          </figure>
        </div>
      </div>
    </Container>
  </section>
);

export default Customer;

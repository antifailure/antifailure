'use client';

import { LazyMotion, domAnimation, m, useReducedMotion } from 'motion/react';
import { useState } from 'react';

import Container from '@/components/shared/container';
import { FaqJsonLd } from '@/lib/jsonld';
import { cn } from '@/utils/cn';

/*
 * Neon's shared FAQ in its "lakebase" variant (big two-line title on the
 * left, ruled questions on the right), recolored for the light theme.
 *
 * Every answer here is a claim this repository already makes somewhere else:
 * the trust boundary from the privacy notice, the seven egress modes and the
 * five verdicts from the README, the provider list from "Where it runs", and
 * the licence split from the licence section. Nothing is invented for the
 * page, because an answer engine quoting a page is quoting it as fact.
 *
 * Phrased the way the questions are actually asked, and each answer is
 * self-contained so it survives being lifted out of the page on its own. The
 * FAQPage markup is rendered from this same array, so the structured data can
 * never describe an answer a reader cannot see.
 */

const ITEMS = [
  {
    question: 'Does production data leave my infrastructure?',
    answer:
      'No, not by default. Database copies, secrets and recorded requests stay in your cloud. Our hosted service stores your organization, settings, report summaries and billing.',
  },
  {
    question: 'How do I know the masking actually worked?',
    answer:
      'Antifailure scans a sample of rows after masking. It looks for emails, card numbers, phone numbers and keys, and saves a signed report of what it checked. A copy that fails the scan cannot be used.',
  },
  {
    question: 'What stops a test run from emailing real customers or charging a real card?',
    answer:
      'All outside calls go through a gateway, and it blocks every host you have not listed. For the ones you list, you can use a mock, a test account or a local emulator. Emails can be caught so you can read them.',
  },
  {
    question: 'Can a run complete with no network access at all?',
    answer:
      'Yes. For example, the offline Stripe mock covers checkout, subscriptions, renewals, cancellations and signed webhooks.',
  },
  {
    question: 'What happens when a check fails because the tooling broke, not my code?',
    answer:
      'The report says so. It separates bugs in your app from checks that were flaky or could not finish, and gives the reason.',
  },
  {
    question: 'Which databases and platforms does it support?',
    answer:
      'It supports Postgres, including Docker, Neon, Supabase, RDS, Aurora, Cloud SQL and Azure. It runs on your laptop with Docker, in GitHub Actions, or on your own Kubernetes.',
  },
  {
    question: 'Is it open source?',
    answer:
      'Yes, under the MIT license. The ee/ directory is the exception. It holds the enterprise features and has its own license.',
  },
  {
    question: 'Is it production ready?',
    answer:
      'The settings file, commands and error codes are stable in version 1. Some database providers have only been tested on a simulated service. Our docs list which ones.',
  },
];

const Item = ({ question, answer, index }) => {
  const [isOpen, setIsOpen] = useState(false);
  const reduce = useReducedMotion();

  return (
    <li className="-mx-1 overflow-hidden border-b border-[#dcdde0] px-1 py-[17.5px] first:pt-0 last:border-0 last:pb-0 md:py-4">
      <h3 className="text-[20px] leading-[1.375] font-normal tracking-[-0.04em] text-[#0c0d0d] lg:text-[18px]">
        <button
          className="relative flex min-h-11 w-full items-center justify-between gap-5 text-left"
          type="button"
          aria-expanded={isOpen}
          aria-controls={`af-product-faq-${index}`}
          onClick={() => setIsOpen(!isOpen)}
        >
          <span>{question}</span>
          <span
            className={cn(
              'mr-2.5 size-2 shrink-0 transform border-t border-l border-[#61646b] transition duration-300 motion-reduce:transition-none',
              isOpen ? 'mt-1 rotate-[405deg]' : '-mt-1 rotate-[225deg]'
            )}
            aria-hidden="true"
          />
        </button>
      </h3>
      <LazyMotion features={domAnimation}>
        <m.div
          id={`af-product-faq-${index}`}
          aria-hidden={!isOpen}
          inert={!isOpen}
          initial="closed"
          animate={isOpen ? 'open' : 'closed'}
          variants={{
            open: { opacity: 1, height: 'auto' },
            closed: { opacity: 0, height: 0 },
          }}
          transition={reduce ? { duration: 0 } : { opacity: { duration: 0.2 }, height: { duration: 0.3 } }}
        >
          <p className="pt-4 pr-14 text-[16px] leading-normal tracking-extra-tight text-gray-new-40 lg:pr-12 md:pt-3 md:pr-0 md:text-[15px]">
            {answer}
          </p>
        </m.div>
      </LazyMotion>
    </li>
  );
};

const Faq = () => (
  <section
    className="bg-[#f7f7f5] pt-40 pb-40 safe-paddings text-[#0c0d0d] xl:py-32 lg:py-24 md:py-20"
    id="faq"
    aria-labelledby="af-product-faq-title"
  >
    <FaqJsonLd path="/product" entries={ITEMS} />
    <Container className="flex gap-x-56 xl:gap-x-16 lg:flex-col lg:gap-y-12 md:gap-y-8" size="1600">
      <h2
        className="w-104 shrink-0 text-[5rem] leading-none tracking-[-0.04em] text-balance xl:w-88 xl:text-[4rem] lg:w-full lg:max-w-144 md:text-[2.75rem]"
        id="af-product-faq-title"
      >
        Your questions, <br className="lg:hidden" />
        answered.
      </h2>
      <ul className="mt-1 flex w-full max-w-224 flex-col lg:mt-0 lg:max-w-none">
        {ITEMS.map((item, index) => (
          <Item {...item} index={index} key={item.question} />
        ))}
      </ul>
    </Container>
  </section>
);

export default Faq;

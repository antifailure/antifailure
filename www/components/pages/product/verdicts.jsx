import Container from '@/components/shared/container';

import { Chip } from '@/components/pages/product/primitives';

/*
 * Laid out like the numbered feature row that closes Neon's Autoscaling
 * section: a heading, then three ruled columns. Here they are the three
 * outcomes a run can post on the pull request, and a teardown line under them.
 */

const VERDICTS = [
  {
    tone: 'mint',
    label: 'PASS',
    title: 'Ship',
    body: 'Your checks passed. The report lists what was tested.',
  },
  {
    tone: 'red',
    label: 'FAIL',
    title: 'Do not merge',
    body: 'Something broke. The report shows what, and how to repeat it.',
  },
  {
    tone: 'mute',
    label: 'UNVERIFIED',
    title: 'We could not tell',
    body: 'A check could not finish. The report says why, so you can run it again.',
  },
];

const Verdicts = () => (
  <section
    className="bg-white pt-30 pb-30 safe-paddings text-[#0c0d0d] xl:py-24 lg:py-20 md:py-16"
    id="verdicts"
    aria-labelledby="af-product-verdicts-heading"
  >
    <Container size="1344">
      <h2
        className="max-w-[1024px] text-[56px] leading-dense tracking-tighter xl:text-5xl lg:text-[36px] md:text-[32px] sm:text-[26px]"
        id="af-product-verdicts-heading"
      >
        Know what passed and what needs attention.{' '}
        <span className="text-[#5b5f68]">You get one comment on the pull request, kept up to date.</span>
      </h2>

      <ol className="mt-20 grid grid-cols-3 gap-16 xl:mt-16 xl:gap-12 lg:gap-8 md:mt-12 md:grid-cols-1 md:gap-10">
        {VERDICTS.map(({ tone, label, title, body }) => (
          <li
            className="flex min-w-0 flex-col gap-24 border-l border-[#dcdde0] pl-6 tracking-extra-tight xl:gap-16 lg:pl-5 md:gap-5 md:border-none md:pl-0"
            key={label}
          >
            <span>
              <Chip tone={tone}>{label}</Chip>
            </span>
            <div>
              <h3 className="text-[28px] leading-tight tracking-extra-tight xl:text-[24px] lg:text-[22px]">
                {title}
              </h3>
              <p className="mt-3 max-w-[360px] text-[18px] leading-normal text-gray-new-40 md:mt-2 md:text-[16px]">
                {body}
              </p>
            </div>
          </li>
        ))}
      </ol>

      <div className="mt-20 flex flex-wrap items-center justify-between gap-x-8 gap-y-3 border-y border-[#dcdde0] py-5 xl:mt-16 md:mt-12">
        <p className="text-[18px] leading-snug tracking-extra-tight md:text-[16px]">
          Then the twin is deleted.{' '}
          <span className="text-[#5b5f68]">
            Antifailure logs everything it creates, so it can remove all of it.
          </span>
        </p>
        <Chip tone="ink">twin deleted</Chip>
      </div>
    </Container>
  </section>
);

export default Verdicts;

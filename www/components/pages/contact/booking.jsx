import Container from '@/components/shared/container';
import SectionLabel from '@/components/shared/section-label';
import LINKS from '@/constants/links';

import CalBooking from '@/components/pages/contact/cal-booking';

/*
 * The one route on the page that reaches a person on a known day. Set in the
 * type and rule of the source design's contact-sales hero so it reads as part of it.
 */
const Booking = () => (
  <section
    id="book"
    className="af-contact-booking scroll-mt-16 border-t border-gray-new-90 bg-[#f7f7f5] py-32 safe-paddings xl:py-24 lg:py-20 md:py-16"
  >
    <Container size="1280">
      <div className="flex items-end justify-between gap-16 lg:flex-col lg:items-start lg:gap-5">
        <div className="max-w-[640px]">
          <SectionLabel className="mb-5 lg:mb-[18px] md:mb-4">Book a call</SectionLabel>
          <h2 className="font-sans text-5xl leading-dense font-normal tracking-tighter text-[#0c0d0d] xl:text-[44px] md:text-[30px]">
            Thirty minutes with the founder.
          </h2>
        </div>
        <p className="max-w-[460px] text-lg leading-normal tracking-tight text-pretty text-gray-new-30 xl:text-base lg:max-w-xl">
          Discuss your stack, an evaluation, or a team rollout. For a security issue, use{' '}
          <a
            className="text-[#0c0d0d] underline decoration-[#0c0d0d]/30 underline-offset-4 hover:decoration-[#0c0d0d]"
            href={`${LINKS.github}/security/advisories/new`}
          >
            GitHub private vulnerability reporting
          </a>
          .
        </p>
      </div>
      <div className="mt-12 lg:mt-10">
        <CalBooking />
      </div>
    </Container>
  </section>
);

export default Booking;

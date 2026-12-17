import Container from '@/components/shared/container';
import Link from '@/components/shared/link';
import SectionLabel from '@/components/shared/section-label';

import AgentrailWordmark from '@/components/pages/case-studies/agentrail-wordmark';
import { QUOTE, SPOKESPERSON } from '@/components/pages/case-studies/agentrail-facts';

const headingClassName =
  'mt-5 max-w-[800px] text-[48px] leading-dense font-normal tracking-tighter text-balance text-black xl:max-w-[667px] xl:text-[40px] lt:max-w-[600px] lt:text-[36px] lg:max-w-[533px] lg:text-[32px] md:max-w-[440px] md:text-2xl sm:max-w-none sm:text-[28px]';

const Testimonials = () => (
  <section className="relative overflow-hidden bg-[#E4F1EB] py-40 safe-paddings text-black-pure xl:py-20 lg:py-16 md:py-14">
    <img
      src="/images/af-case-studies/background.webp"
      alt=""
      width={1175}
      height={896}
      className="pointer-events-none absolute top-0 right-0 h-full w-auto md:hidden"
      aria-hidden
    />
    <Container size="small" className="relative z-10">
      <div className="flex flex-col border-l border-gray-new-50 pr-8 pl-8 xl:pr-0 xl:pl-6 lg:pl-[18px] sm:border-l-0 sm:pl-0">
        <SectionLabel className="text-[#303236]">In their words</SectionLabel>
        <h2 className={headingClassName}>
          Why Agentrail rehearses its migrations{' '}
          <span className="text-gray-new-40">before they ship</span>
        </h2>

        <div className="mt-40 grid grid-cols-3 gap-16 2xl:gap-12 xl:mt-36 xl:gap-10 lg:mt-16 lg:grid-cols-2 lg:gap-x-8 lg:gap-y-12 md:mt-14 sm:grid-cols-1 sm:gap-y-10">
          <article className="col-span-2 flex flex-col justify-between lg:col-span-2 sm:col-span-1">
            <div className="flex flex-col gap-9 lg:gap-6 md:gap-5">
              <AgentrailWordmark className="h-8 w-fit text-black sm:h-6" />
              <blockquote className="font-mono text-[20px] leading-snug font-normal -tracking-wide text-black xl:text-lg md:text-base">
                “{QUOTE}”
              </blockquote>
            </div>
            <div className="mt-10 flex flex-col gap-1 lg:mt-5">
              <span className="font-mono text-[15px] leading-snug font-medium -tracking-wide text-[#242628]">
                {SPOKESPERSON.name}
              </span>
              <span className="font-mono text-[15px] leading-snug font-normal -tracking-wide text-[#242628]">
                {SPOKESPERSON.role}
              </span>
            </div>
          </article>
          <figure className="flex items-end justify-end lg:col-span-2 lg:justify-start sm:col-span-1">
            <img
              src={SPOKESPERSON.photo}
              alt={SPOKESPERSON.name}
              width={274}
              height={274}
              className="size-[274px] rounded-full object-cover xl:size-[220px] lg:hidden"
            />
          </figure>
        </div>

        <div className="mt-32 border-t border-gray-new-50 pt-16 xl:mt-28 lg:mt-16 lg:pt-12 md:mt-14 md:pt-10">
          <SectionLabel className="text-[#303236]">What they asked for next</SectionLabel>
          <h2 className={headingClassName}>
            Databases inside a VPC, GDPR and on-premises deployment.{' '}
            <span className="text-gray-new-40">Three open requests, each in the case study.</span>
          </h2>
          <Link
            className="mt-8 font-mono text-[15px] leading-snug font-medium -tracking-wide text-black underline decoration-black/40 underline-offset-4 transition-colors duration-200 hover:decoration-black lg:mt-6"
            to="/case-studies/agentrail"
            withArrow
          >
            Read the Agentrail case study
          </Link>
        </div>
      </div>
    </Container>
  </section>
);

export default Testimonials;

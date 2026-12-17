import Image from 'next/image';

import Button from '@/components/shared/button';
import Container from '@/components/shared/container';
import backgroundNoise from '@/images/pages/home/backed-by/bg-noise.jpg';

/*
 * The source design's about-us hero (centered statement, lead and two actions on one row
 * along the bottom edge), drawn light. the source design fills the height with a video;
 * Antifailure has no such footage, so the section is shorter and carries the
 * same soft noise field the homepage's pricing band uses.
 */
const AboutHero = ({ title, lead, primary, secondary }) => (
  <section className="af-about-hero relative overflow-hidden border-b border-gray-new-90 bg-white safe-paddings">
    <Image
      className="pointer-events-none absolute top-0 -right-[12%] h-full w-auto max-w-none opacity-90 2xl:-right-[22%] lg:-right-[45%] md:-right-[90%]"
      src={backgroundNoise}
      alt=""
      aria-hidden="true"
      style={{
        maskImage: 'linear-gradient(90deg, transparent 0%, #000 55%)',
        WebkitMaskImage: 'linear-gradient(90deg, transparent 0%, #000 55%)',
      }}
      priority
    />
    <Container
      className="flex min-h-[600px] w-full flex-col items-center justify-between pt-[184px] pb-12 xl:min-h-[560px] xl:pt-[164px] lg:min-h-0 lg:pt-[140px] lg:pb-10 md:items-start md:gap-y-16 md:pt-24"
      size="1600"
    >
      <h1 className="max-w-[1040px] text-center font-sans text-5xl leading-dense font-normal tracking-tighter text-balance text-[#0c0d0d] xl:text-[44px] lg:max-w-[640px] md:max-w-none md:text-left md:text-[32px]">
        {title}
      </h1>
      <div className="mt-20 flex w-full items-center justify-between gap-x-10 xl:items-end lg:mt-20 lg:flex-col lg:items-start lg:gap-y-6 md:mt-0">
        <p className="max-w-[704px] font-sans text-xl leading-snug font-normal tracking-extra-tight text-pretty text-gray-new-30 xl:max-w-md lg:max-w-[640px] lg:text-lg md:text-base">
          {lead}
        </p>
        <div className="flex items-center justify-center gap-x-5 xl:gap-4 xl:pb-2 lg:pb-0 md:w-full md:flex-col md:items-stretch md:gap-y-3">
          <Button
            size="new"
            theme="white-filled"
            className="h-11! shrink-0 md:w-full"
            to={primary.to}
          >
            {primary.text}
          </Button>
          {secondary && (
            <Button
              size="new"
              theme="outlined"
              className="h-11! shrink-0 bg-white font-normal md:w-full"
              to={secondary.to}
            >
              {secondary.text}
            </Button>
          )}
        </div>
      </div>
    </Container>
  </section>
);

export default AboutHero;

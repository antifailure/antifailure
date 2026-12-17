import Image from 'next/image';

import Button from '@/components/shared/button';
import Container from '@/components/shared/container';
import SectionLabel from '@/components/shared/section-label';
import backgroundNoise from '@/images/pages/home/backed-by/bg-noise.jpg';

/*
 * The source design's CTANew closing band (label, two-tone statement, one button). The original
 * sets it over a dark photograph; here it sits on paper with the same noise
 * field as the hero, so the page opens and closes on one surface.
 */
const Cta = ({ label, title, description, buttonText, buttonUrl }) => (
  <section className="af-about-cta relative isolate overflow-hidden border-t border-gray-new-90 bg-white safe-paddings">
    <Image
      className="pointer-events-none absolute top-0 -right-[8%] -z-10 h-full w-auto max-w-none 2xl:-right-[20%] lg:-right-[45%] md:-right-[110%]"
      src={backgroundNoise}
      alt=""
      aria-hidden="true"
      style={{
        maskImage: 'linear-gradient(90deg, transparent 0%, #000 55%)',
        WebkitMaskImage: 'linear-gradient(90deg, transparent 0%, #000 55%)',
      }}
    />
    <Container className="flex min-h-[520px] flex-col justify-center py-24 lg:min-h-[440px] md:min-h-0 md:py-20" size="1920">
      {label && <SectionLabel className="sm:mb-4">{label}</SectionLabel>}
      <div className="mt-6 max-w-[800px] text-[48px] leading-dense tracking-tighter text-pretty xl:max-w-[760px] xl:text-[44px] lg:text-[40px] md:mt-4 md:text-[28px] sm:max-w-none">
        <h2 className="text-[#0c0d0d] md:inline">{title}</h2>
        {description && (
          <>
            {' '}
            <p className="text-gray-new-50 md:inline">{description}</p>
          </>
        )}
      </div>
      <Button
        className="mt-10 h-11! w-fit lg:mt-8 md:w-full"
        theme="white-filled"
        size="new"
        to={buttonUrl}
      >
        {buttonText}
      </Button>
    </Container>
  </section>
);

export default Cta;

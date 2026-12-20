import BuildYourBackend from '@/components/home/build-your-backend';
import Button from '@/components/shared/button';
import Container from '@/components/shared/container';
import Link from '@/components/shared/link';
import SectionLabel from '@/components/shared/section-label';
import LINKS from '@/constants/links';
import twinUnderline from '@/images/pages/home/hero/twin-underline.svg';

import AgentrailLogo from '@/components/home/hero/agentrail-logo.inline.svg';

const TWIN_UNDERLINE_STYLE = {
  backgroundColor: 'currentColor',
  maskImage: `url(${twinUnderline.src})`,
  maskRepeat: 'no-repeat',
  maskSize: '100% 100%',
  WebkitMaskImage: `url(${twinUnderline.src})`,
  WebkitMaskRepeat: 'no-repeat',
  WebkitMaskSize: '100% 100%',
};

const Hero = () => (
  <section className="hero mt-16 safe-paddings lg:mt-14">
    <Container className="pt-24 pb-2 lg:pt-20 md:px-5! md:pt-15" size="1600">
      <Link href="#built-by">
        <SectionLabel theme="white" icon="mark">
          ANTIFAILURE IS OPEN SOURCE AND MIT LICENSED
        </SectionLabel>
      </Link>

      <h1 className="mt-5 max-w-288 text-[4rem] leading-dense tracking-tighter text-balance 2xl:text-[3.5rem] xl:max-w-244 xl:text-[3.25rem]/dense lg:max-w-200 lg:text-[2.5rem]/dense md:mt-4 md:text-[2.625rem]/dense sm:text-[2rem]/dense">
        Know what happens before you deploy, on a{' '}
        <Link className="group relative inline-block text-inherit" to="#architecture" smoothScroll>
          twin
          <span
            className="absolute bottom-px left-0 h-0.5 w-full opacity-40 transition-opacity duration-150 group-hover:opacity-80 group-focus-visible:opacity-80 motion-reduce:transition-none"
            style={TWIN_UNDERLINE_STYLE}
            aria-hidden="true"
          />
        </Link>{' '}
        of production.
      </h1>

      <div className="mt-8 flex gap-x-5 lg:mt-7 lg:gap-x-4">
        <Button data-test="home-signup" theme="white-filled" size="new" to={LINKS.quickstart}>
          Get started
        </Button>
        <Button data-test="home-docs" theme="outlined" size="new" to={LINKS.docsHome}>
          Read the docs
        </Button>
      </div>

      <div className="mt-28 3xl:mt-20 md:mt-15 sm:mt-10" id="build-your-backend">
        <BuildYourBackend />
      </div>

      {/* Only customers the team can name. The strip once showed four logos
          copied with the design, and three of them were companies no page of
          www had ever said use Antifailure. Agentrail is the case study, so
          the link goes to it; Heedeo uses Antifailure too. */}
      <div className="relative mt-11 flex items-end justify-between gap-x-8 gap-y-5 border-t border-gray-new-20 pt-10 select-none lg:mt-10 md:mt-9 sm:mt-6 sm:flex-col sm:items-start sm:pt-6">
        <div>
          <p className="mb-7 text-[15px] leading-none tracking-extra-tight text-gray-new-40 sm:mb-5">
            Trusted by
          </p>
          <div className="flex flex-wrap items-center gap-x-6 gap-y-4 md:gap-x-5">
            <AgentrailLogo className="h-7 w-auto xl:h-6 lg:h-[22px] md:h-5" role="img" aria-label="Agentrail" />
            {/* Heedeo's header logo as heedeo.com draws it: its mark and its
                name set in Funnel Sans, captured from the page, because the
                name is text in a font this site does not load. */}
            <img
              className="h-7 w-auto xl:h-6 lg:h-[22px] md:h-5"
              src="/customers/heedeo-logo.png"
              alt="Heedeo"
              width={98}
              height={30}
            />
          </div>
        </div>
        <Link
          className="text-[15px] leading-none tracking-extra-tight text-gray-new-40 transition-colors duration-200 hover:text-black-pure"
          to={LINKS.agentrailCaseStudy}
          withArrow
        >
          Read the Agentrail case study
        </Link>
      </div>
    </Container>
  </section>
);

export default Hero;

import Button from '@/components/shared/button';
import Container from '@/components/shared/container';
import LINKS from '@/constants/links';

import CtaScene from '@/components/home/af-anim/cta-scene';

import CopyCodeButton from '@/components/home/cta/copy-code-button';

const CTA = () => (
  <section className="cta relative bg-[#151617] safe-paddings">
    <div className="absolute inset-0 z-10 pt-14 pb-9 xl:pt-12 xl:pb-5 lg:pt-9 md:relative md:inset-auto md:pt-[52px] md:pb-6">
      <Container className="flex h-full flex-col" size="1920">
        <h2 className="text-[5rem] leading-none tracking-tighter 2xl:text-[4.5rem] xl:text-[3.5rem] lg:text-[2.75rem] md:text-[2rem]">
          Know what happens <br /> before you deploy.
        </h2>

        <div className="mt-auto flex items-end justify-between gap-x-14 lg:flex-col lg:items-start lg:gap-y-5 md:mt-5 md:gap-y-6">
          <p className="max-w-[860px] text-[32px] leading-tight tracking-tighter xl:max-w-[480px] xl:text-[24px] lg:max-w-[520px] lg:text-[20px] md:text-[18px]">
            Trusted by developers, ready for agents. <br className="xs:hidden" /> Rehearse every
            change on a twin with Antifailure.
          </p>
          <div className="mb-2 flex items-center gap-5 xl:gap-4 lg:mb-0 md:w-full md:flex-col md:items-stretch md:gap-y-3">
            <Button className="md:h-11" theme="white-filled" size="new" to={LINKS.quickstart}>
              Get started
            </Button>
            <Button
              className="bg-[rgba(255,255,255,0.02)] md:h-11"
              theme="outlined"
              size="new"
              to={LINKS.docsHome}
            >
              Read the docs
            </Button>
            <CopyCodeButton
              className="inline-flex items-center gap-x-3 font-mono font-medium! md:h-11"
              code="af init"
              copyText="af init"
            />
          </div>
        </div>
      </Container>
    </div>

    <div className="pointer-events-none relative aspect-[1920/944] max-h-[944px] w-full overflow-hidden md:mt-8 md:aspect-auto md:h-80">
      <CtaScene />
    </div>
  </section>
);

export default CTA;

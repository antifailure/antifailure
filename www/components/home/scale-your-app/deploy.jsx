import Image from 'next/image';

import Container from '@/components/shared/container';
import { QUOTE, SPOKESPERSON } from '@/components/pages/case-studies/agentrail-facts';

import DeploymentCards from '@/components/home/scale-your-app/deployment-cards';
import FeatureHeading from '@/components/home/scale-your-app/feature-heading';

// The quotation's first sentence, cut from the approved text rather than
// retyped, so this card cannot drift from what Agentrail signed off.
const QUOTE_LEAD = `${QUOTE.split('. ')[0]}.`;

const EncoreTestimonial = () => (
  <figure className="absolute top-[72px] left-1/2 z-10 flex min-h-[257px] w-[36.6667%] max-w-[704px] min-w-140 flex-col justify-between border border-[#242628] bg-black-pure px-8 py-8 2xl:top-0 2xl:right-24 2xl:left-auto 2xl:w-1/4 xl:right-18 xl:w-1/5 xl:min-w-128 xl:px-6 xl:py-6 lg:right-auto lg:left-1/4 lg:min-h-[230px] lg:min-w-124 md:inset-x-10 md:min-h-[240px] md:w-auto md:min-w-80 md:translate-x-0 sm:inset-x-5 sm:min-h-[220px] sm:px-5 sm:py-5">
    <blockquote className="max-w-[620px] text-2xl leading-normal tracking-extra-tight text-white xl:text-xl sm:text-lg sm:leading-snug">
      “{QUOTE_LEAD}”
    </blockquote>

    <figcaption className="mt-5 flex items-center gap-4 sm:mt-4">
      <span className="flex size-14 shrink-0 items-center justify-center overflow-hidden bg-[#18191b] sm:size-12">
        <Image
          className="size-14 object-cover sm:size-12"
          src={SPOKESPERSON.photo}
          width={56}
          height={56}
          alt={SPOKESPERSON.name}
        />
      </span>
      <span className="flex flex-col text-xl leading-tight tracking-extra-tight text-white xl:text-lg sm:text-base">
        <span>{SPOKESPERSON.name}</span>
        <span className="text-gray-new-70">{SPOKESPERSON.role}</span>
      </span>
    </figcaption>
  </figure>
);

const Deploy = () => (
  <div className="relative h-[1181px] overflow-hidden 2xl:h-256 xl:h-200 md:h-[700px]">
    <Container
      className="grid grid-cols-[22rem_minmax(0,1fr)] xl:grid-cols-[16rem_minmax(0,1fr)] lg:block"
      size="1600"
    >
      <FeatureHeading
        className="col-start-2"
        lines={[
          { text: 'WHERE AGENT', width: 576 },
          { text: 'CODE GETS CHECKED', width: 832 },
        ]}
        description="The twin behind every pull request an agent opens."
      />
    </Container>

    <div className="absolute inset-x-0 top-[222px] h-[916px] lg:top-[190px] md:top-40 sm:top-20">
      <DeploymentCards />
      <EncoreTestimonial />
    </div>
  </div>
);

export default Deploy;

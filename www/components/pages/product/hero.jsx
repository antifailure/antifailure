import Button from '@/components/shared/button';
import Container from '@/components/shared/container';
import SectionLabel from '@/components/shared/section-label';
import LINKS from '@/constants/links';

import { Chip, Connector, Frame, Node, RULES } from '@/components/pages/product/primitives';

/*
 * Neon's Lakebase hero diagram (an app window wired into a dashed platform
 * frame, with the database in the middle and services either side), redrawn
 * as the Antifailure twin: the pull request on the left, the twin it gets on
 * the right, Postgres branch and built services in the middle.
 */

const FILES = [
  ['antifailure.yaml', 4, 0],
  ['migrations/0042.sql', 6, 1],
  ['src/billing/checkout.ts', 9, 3],
];

const PullRequest = () => (
  <div className="min-w-0 border border-[#c4ccc8] bg-white">
    <div className="relative flex h-9 items-center justify-center border-b border-[#c4ccc8] bg-[#f7f7f5] px-4">
      <div className="absolute left-3.5 flex gap-1.5" aria-hidden="true">
        <span className="size-2 rounded-full bg-[#d4442f]" />
        <span className="size-2 rounded-full bg-[#dcdde0]" />
        <span className="size-2 rounded-full bg-[#33bf00]" />
      </div>
      <span className="font-mono text-[12px] text-[#303236]">Your pull request</span>
    </div>
    <ul className="divide-y divide-[#e6e8e7] px-4 py-2">
      {FILES.map(([name, add, del]) => (
        <li className="flex items-center justify-between gap-3 py-2.5" key={name}>
          <span className="min-w-0 truncate font-mono text-[12px] text-[#0c0d0d]">{name}</span>
          <span className="flex shrink-0 gap-0.5" aria-hidden="true">
            {Array.from({ length: 5 }).map((_, i) => (
              <span
                className={
                  i < Math.round((add / (add + del)) * 5) ? 'size-2 bg-[#33bf00]' : 'size-2 bg-[#d4442f]'
                }
                key={i}
              />
            ))}
          </span>
        </li>
      ))}
    </ul>
    <div className="border-t border-[#c4ccc8] px-4 py-3">
      <p className="font-mono text-[12px] leading-snug text-[#5b5f68]">
        <span className="text-[#285d49]">$</span> af up
      </p>
    </div>
  </div>
);

const HeroDiagram = () => (
  <figure
    className={`relative border border-[#e3e5e4] bg-[#f7f7f5] px-14 py-14 xl:px-8 xl:py-10 md:px-4 md:py-6 ${RULES}`}
  >
    <figcaption className="sr-only">
      A pull request becomes a twin: a branch of a masked Postgres golden and the services built
      from the change, run by agents behind a sealed egress gateway, rehearsed, and journaled for
      teardown.
    </figcaption>
    <div className="grid grid-cols-[minmax(0,18rem)_5rem_minmax(0,1fr)] items-center lg:grid-cols-[minmax(0,15rem)_3.5rem_minmax(0,1fr)] md:grid-cols-1">
      <PullRequest />
      <Connector label="build" />
      <Frame label="Twin" note="one per pull request, destroyed after the verdict">
        <div className="grid grid-cols-[minmax(0,1fr)_minmax(0,1.25fr)_minmax(0,1fr)] gap-4 lg:gap-3 md:grid-cols-2">
          <div className="flex flex-col gap-4 lg:gap-3 md:contents">
            <Node title="Agents" sub="workflows as sentences" />
            <Node title="Rehearsal" sub="locks sampled every 250 ms" />
          </div>
          <div className="flex flex-col gap-3 border border-[#0c0d0d] bg-white p-4 md:order-first md:col-span-2">
            <p className="text-[16px] leading-none tracking-extra-tight text-[#0c0d0d]">
              Your stack, on a branch
            </p>
            <Node title="Postgres" tone="mint" className="bg-[#d5ebe0]/50">
              <div className="mt-2.5 flex flex-wrap gap-1.5">
                <Chip>masked</Chip>
                <Chip tone="ink">attested</Chip>
              </div>
            </Node>
            <Node title="Services" tone="mint" className="bg-[#d5ebe0]/50">
              <div className="mt-2.5 flex flex-wrap gap-1.5">
                <Chip>built from the PR</Chip>
              </div>
            </Node>
          </div>
          <div className="flex flex-col gap-4 lg:gap-3 md:contents">
            <Node title="Egress gateway" sub="a mode for every host" />
            <Node title="Journal" sub="teardown, proved" />
          </div>
        </div>
      </Frame>
    </div>
  </figure>
);

const Hero = () => (
  <section className="relative bg-white pt-46.5 pb-16 safe-paddings xl:pt-36 lg:pt-32 md:pt-28 md:pb-12">
    <Container size="1344">
      <SectionLabel theme="black">Product</SectionLabel>

      <div className="mt-5 flex items-end justify-between gap-x-16 xl:flex-col xl:items-start xl:gap-y-8">
        <h1 className="max-w-206.5 text-[4.5rem] leading-none tracking-tighter text-[#0c0d0d] 2xl:max-w-190 2xl:text-[4rem] xl:max-w-180 xl:text-[3.75rem] lg:max-w-160 lg:text-[3rem] md:max-w-136 md:text-[2.5rem] sm:text-[2.25rem]">
          See how your change behaves before you deploy.
        </h1>

        <div className="flex shrink-0 gap-x-5 sm:gap-x-3">
          <Button className="md:h-11" theme="white-filled" size="new" to={LINKS.quickstart}>
            Get started
          </Button>
          <Button className="md:h-11" theme="outlined" size="new" to={LINKS.docsHome}>
            Read the docs
          </Button>
        </div>
      </div>

      <p className="mt-6 max-w-200 text-[1.25rem] leading-normal tracking-extra-tight text-pretty text-gray-new-40 lg:text-[1.125rem] md:mt-5">
        Connect your coding agent through MCP. Give it an isolated copy of your stack to rehearse
        migrations, test user journeys, and return evidence before you merge.
      </p>

      <div className="mt-12 md:mt-10">
        <HeroDiagram />
      </div>
    </Container>
  </section>
);

export default Hero;

import Container from '@/components/shared/container';
import SectionLabel from '@/components/shared/section-label';

import StickyIndex from '@/components/home/af-anim/sticky-index';

import Animation from '@/components/home/operate-with-agents/animation';

const BENEFITS = [
  {
    title: 'Instant twins',
    description:
      "A twin per branch, built from a verified golden. Agents don't wait for staging, tickets, or manual setup.",
  },
  {
    title: 'Branch everything',
    description:
      'Give every idea its own twin. Agents work in isolated copies of your database, services, and network.',
  },
  {
    title: 'Safe automation',
    description:
      'Fast development requires a verdict. Every change is rehearsed, and no call reaches a real vendor.',
  },
];

const OperateWithAgents = () => (
  <section
    className="operate-with-agents relative mt-40 overflow-clip bg-black-pure safe-paddings text-white 2xl:mt-32 md:mt-28 sm:mt-24"
    id="operate-with-agents"
    aria-labelledby="operate-with-agents-heading"
  >
    <StickyIndex label="OPERATE IT WITH AGENTS" number="01" className="pt-3.25" />
    <Container
      className="grid grid-cols-[22rem_minmax(0,1fr)] gap-y-[70px] xl:grid-cols-[16rem_minmax(0,1fr)] xl:items-center xl:gap-y-14 lg:grid-cols-1 lg:items-start lg:gap-y-10 md:gap-y-8"
      size="1600"
    >
      <div className="invisible pt-3.25 lg:visible lg:pt-0">
        <SectionLabel theme="white">OPERATE IT WITH AGENTS</SectionLabel>
        <span
          className="mt-4.25 block font-mono text-[8rem] leading-none tracking-tighter text-gray-new-10 xl:text-[6rem] md:mt-2 md:text-[5rem]"
          aria-hidden="true"
        >
          01
        </span>
      </div>

      <header className="min-w-0">
        <h2
          className="ml-px max-w-[1182px] indent-24 text-5xl leading-dense font-normal tracking-tighter text-pretty text-gray-new-50 2xl:text-[2.75rem] xl:ml-0 xl:indent-16 xl:text-[2.25rem] lg:indent-0 md:text-[1.75rem]"
          id="operate-with-agents-heading"
        >
          <span className="text-white">Ready for coding agents.</span> Create twins and read
          their verdicts the way you work with PRs, with full access via MCP, CLI, and SDK.
        </h2>
      </header>

      <ul className="flex max-w-64 min-w-0 flex-col gap-12 pt-[50px] lg:grid lg:w-full lg:max-w-none lg:grid-cols-3 lg:gap-x-10 lg:pt-0 md:flex md:max-w-lg md:flex-col md:gap-8">
        {BENEFITS.map(({ title, description }) => (
          <li className="flex flex-col gap-2" key={title}>
            <h3 className="text-base leading-tight font-normal tracking-extra-tight text-white">
              {title}
            </h3>
            <p className="text-base leading-tight font-normal tracking-extra-tight text-gray-new-50">
              {description}
            </p>
          </li>
        ))}
      </ul>

      <div className="pointer-events-none w-full">
        <Animation />
      </div>
    </Container>
  </section>
);

export default OperateWithAgents;


import Container from '@/components/shared/container';
import { cn } from '@/utils/cn';

import ArchitectureScene from '@/components/home/af-anim/architecture-scene';

const Highlight = ({ className, children }) => (
  <mark
    className={cn(
      '-mr-[0.15em] -ml-[0.1em] bg-transparent bg-[linear-gradient(to_bottom,transparent_0.15em,rgba(57,165,125,0.6)_0.15em)] box-decoration-clone pr-[0.15em] pl-[0.1em]',
      className
    )}
  >
    {children}
  </mark>
);

const Architecture = () => (
  <section
    className="architecture scroll-mt-16 overflow-hidden bg-[#E4F1EB] py-40 safe-paddings 2xl:pt-32 2xl:pb-24 xl:pt-24 lg:scroll-mt-0 lg:pt-20 md:pb-20"
    id="architecture"
  >
    <Container className="xl:px-16 md:px-5!" size="1600">
      <h2 className="max-w-320 indent-24 text-[3.5rem] leading-dense font-normal tracking-tighter text-black-pure 2xl:text-[3.25rem] xl:max-w-240 xl:indent-16 xl:text-[2.75rem] lg:max-w-180 lg:text-[2.25rem] md:max-w-full md:indent-0 md:text-[2rem] sm:text-[1.75rem]">
        The way we build software is changing, but the fundamentals remain the same:{' '}
        <Highlight>real data,</Highlight> <Highlight>contained networks,</Highlight>{' '}
        and <Highlight>rehearsed deploys.</Highlight>
      </h2>

      <div className="mt-16 border-t border-gray-new-50 pt-26.5 xl:mt-12 xl:pt-16 lg:mt-10 lg:pt-12 md:mt-8 md:pt-1.25">
        <div className="grid grid-cols-[14rem_minmax(0,1fr)] gap-x-32 xl:grid-cols-1">
          <div aria-hidden="true" className="xl:hidden" />
          <div className="min-w-0">
            <div className="mx-auto xl:max-w-[85%] lg:max-w-[85%] md:-mx-5 md:max-w-none md:overflow-x-auto md:px-5 md:no-scrollbars">
              <div className="md:w-[760px]">
                <ArchitectureScene />
              </div>
            </div>
            <p className="mt-9 max-w-248 text-4xl leading-dense tracking-tighter text-gray-new-40 2xl:max-w-4/5 2xl:text-[2.25rem] xl:text-[2rem] lg:text-[1.75rem] md:mt-8 md:max-w-none md:text-[1.375rem] sm:text-xl">
              The <Highlight className="text-black-new">twin architecture</Highlight> separates a
              masked golden, the branch, and the network, so every pull request meets
              production&apos;s shape safely.
            </p>
          </div>
        </div>
      </div>
    </Container>
  </section>
);

export default Architecture;

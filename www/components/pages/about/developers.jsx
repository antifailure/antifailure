
import Container from '@/components/shared/container';
import { cn } from '@/utils/cn';

/*
 * The source design's about-us "Developers" band: one large statement and a four-up row of
 * dot-matrix icons with titles, separated by hairlines. Drawn light.
 */
const Developers = ({ srTitle, statement, items, children = null }) => (
  <section className="af-about-developers bg-[#f7f7f5] safe-paddings">
    {srTitle && <h2 className="sr-only">{srTitle}</h2>}
    <Container
      size="small"
      className="pt-[153px] pb-[200px] xl:px-32 xl:pt-[136px] xl:pb-[184px] lg:px-8 lg:pt-[108px] lg:pb-[136px] md:px-5 md:pt-[72px] md:pb-[88px]"
    >
      <p className="max-w-[880px] text-[64px] leading-none font-normal tracking-[-0.05em] text-balance text-[#0c0d0d] xl:max-w-[696px] xl:text-[56px] lg:max-w-[600px] lg:text-[44px] md:max-w-full md:text-[30px] md:leading-[1.05]">
        {statement}
      </p>

      <ul
        className={cn(
          'mt-40 grid gap-x-20 xl:mt-[136px] xl:grid-cols-2 xl:gap-[72px] lg:mt-28 lg:gap-16 md:mt-14 md:grid-cols-1 md:gap-y-14',
          items.length === 2 ? 'grid-cols-2' : 'grid-cols-4'
        )}
      >
        {items.map((item, index) => {
          const Icon = item.icon;
          return (
            <li
              key={item.title}
              className={cn(
                'relative flex flex-col',
                {
                  'before:absolute before:top-0 before:-left-6 before:h-full before:w-px before:bg-gray-new-80 md:before:hidden':
                    index > 0,
                },
                {
                  'after:absolute after:-top-7 after:left-0 after:hidden after:h-px after:w-full after:-translate-y-1/2 after:bg-gray-new-80 md:after:block':
                    index > 0,
                },
                { 'xl:before:hidden': index === 0 || index === 2 },
                { 'xl:before:-left-9 xl:before:-translate-x-1/2': index === 1 || index === 3 }
              )}
            >
              {Icon && (
                <Icon
                  className="h-14 w-14 shrink-0 text-[#0c0d0d] xl:h-[52px] xl:w-[52px] lg:h-11 lg:w-11 md:h-9 md:w-9"
                  aria-hidden="true"
                />
              )}
              <h3
                className={cn(
                  'text-[32px] leading-tight font-normal tracking-extra-tight text-[#0c0d0d] xl:text-[28px] lg:text-2xl',
                  Icon && 'mt-6 lg:mt-5 md:mt-[18px]'
                )}
              >
                {item.title}
              </h3>
              {item.meta && (
                <p className="mt-3 font-mono text-sm leading-snug tracking-extra-tight text-gray-new-30">
                  {item.meta}
                </p>
              )}
              <div className="mt-10 grid gap-y-4 text-base leading-normal font-normal tracking-extra-tight text-gray-new-30 xl:mt-9 lg:mt-7 md:mt-5">
                {(Array.isArray(item.description) ? item.description : [item.description]).map(
                  (text, i) => (
                    <p key={i}>{text}</p>
                  )
                )}
              </div>
              {item.action}
            </li>
          );
        })}
      </ul>
      {children}
    </Container>
  </section>
);

export default Developers;

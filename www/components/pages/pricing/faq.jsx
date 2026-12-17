import Container from '@/components/shared/container';
import { cn } from '@/utils/cn';

import { FAQ } from '@/components/pages/pricing/data';
import Item from '@/components/pages/pricing/faq-item';

const Faq = () => (
  <section
    className="af-pricing-faq mt-[200px] bg-[var(--af-paper)] safe-paddings xl:mt-[184px] lg:mt-40 md:mt-[104px]"
    id="faq"
  >
    <Container
      className="flex gap-x-16 xl:gap-x-8 lg:flex-col lg:gap-y-10 md:gap-y-5"
      size="1152"
    >
      <h2
        className={cn(
          'w-80 shrink-0 text-[44px] leading-dense tracking-[-0.05em] text-balance text-[var(--af-ink)]',
          'xl:w-[288px] xl:text-[36px] lg:w-full md:text-[28px]'
        )}
      >
        Your questions, <br className="lg:hidden" />
        answered
      </h2>
      <div className="w-full">
        <ul className="flex w-full flex-col">
          {FAQ.map((item, index) => (
            <Item {...item} key={item.question} index={index} />
          ))}
        </ul>
      </div>
    </Container>
  </section>
);

export default Faq;

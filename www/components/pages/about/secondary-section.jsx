
import Container from '@/components/shared/container';
import { cn } from '@/utils/cn';

/* The source design's SecondarySection: the mint band its about page uses for vision and community. */
const SecondarySection = ({ children, title = null, className = '', wrapperClassName = '', id }) => (
  <section
    id={id}
    className={cn('relative isolate overflow-hidden bg-[#E4F1EB] safe-paddings', wrapperClassName)}
  >
    {title && <h2 className="sr-only">{title}</h2>}
    <Container
      className={cn('py-40 xl:max-w-[1100px]! xl:py-[136px] lg:py-[90px] md:py-14', className)}
      size="small"
    >
      {children}
    </Container>
  </section>
);

export default SecondarySection;


import Container from '@/components/shared/container';
import SectionLabel from '@/components/shared/section-label';
import { cn } from '@/utils/cn';

/*
 * The source design's contact-sales hero: label, headline and lead on the left with a
 * ruled list pinned to the bottom of the column, the form on the right.
 * The source design's list holds compliance badges; Antifailure holds none, so the list
 * carries what is true for the page instead.
 */
/**
 * @param {{
 *   id?: string, label: any, title: any, lead: any, items: any[], form: any,
 *   after?: any, headingTag?: any, className?: string,
 * }} props
 */
const ContactHero = ({
  id = undefined,
  label,
  title,
  lead,
  items,
  form,
  after = null,
  headingTag: Heading = 'h1',
  className = undefined,
}) => (
  <section
    id={id}
    className={cn(
      'af-contact-hero relative z-10 grow scroll-mt-16 overflow-hidden bg-white py-40 xl:pt-32 xl:pb-24 lg:py-24 md:pt-16 md:pb-20',
      className
    )}
  >
    <Container size="1280">
      <div className="flex min-h-[578px] justify-between gap-16 xl:min-h-0 xl:gap-10 lg:flex-col lg:gap-12">
        <div className="flex max-w-[544px] flex-1 flex-col lg:max-w-full">
          <SectionLabel className="mb-5 lg:mb-[18px] md:mb-4">{label}</SectionLabel>
          <Heading className="font-sans text-5xl leading-dense font-normal tracking-tighter text-pretty text-[#0c0d0d] xl:text-[44px] lg:max-w-2xl md:text-[34px] xs:text-[30px]">
            {title}
          </Heading>
          <div className="mt-auto flex flex-col gap-7 pt-12 xl:gap-5 lg:gap-7 lg:pt-0">
            <p className="max-w-[544px] text-lg leading-normal tracking-tight text-pretty text-gray-new-30 xl:text-base lg:mt-[18px] lg:max-w-xl">
              {lead}
            </p>
            {items?.length > 0 && (
              <ul className="flex flex-col gap-y-5 border-t border-gray-new-80 pt-7 xl:gap-y-4 xl:pt-5">
                {items.map(({ title: itemTitle, description, icon: Icon, href }) => (
                  <li className="flex items-start gap-3 lg:gap-2.5" key={itemTitle}>
                    {Icon && (
                      <span
                        className="flex size-9 shrink-0 items-center justify-center rounded-full border border-gray-new-80 text-[#0c0d0d] xl:size-8"
                        aria-hidden="true"
                      >
                        <Icon className="size-[18px]" />
                      </span>
                    )}
                    <p
                      className={cn(
                        'text-lg leading-normal tracking-tight text-gray-new-40 xl:text-base',
                        Icon && 'pt-1 xl:pt-[3px]'
                      )}
                    >
                      <span className="font-medium text-[#0c0d0d]">{itemTitle}</span>{' '}
                      {href ? (
                        <a
                          className="break-words text-gray-new-30 underline decoration-[#0c0d0d]/25 underline-offset-4 hover:decoration-[#0c0d0d]"
                          href={href}
                        >
                          {description}
                        </a>
                      ) : (
                        <span>{description}</span>
                      )}
                    </p>
                  </li>
                ))}
              </ul>
            )}
            {after}
          </div>
        </div>
        <div className="relative max-w-xl min-w-0 flex-1 lg:max-w-full">{form}</div>
      </div>
    </Container>
  </section>
);

export default ContactHero;

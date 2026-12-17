import Button from '@/components/shared/button';
import Container from '@/components/shared/container';
import Link from '@/components/shared/link';
import { cn } from '@/utils/cn';

import { CTA, TABLE } from '@/components/pages/pricing/data';

// Fixed cell heights keep the columns aligned row for row (Neon's table).
const rowClass = {
  1: 'h-[50px]',
  2: 'h-[73px] lg:h-[84px]',
  3: 'h-[92px] xl:h-[108px] lg:h-[118px]',
};

const HIGHLIGHTED = 'team';

const TableHeading = ({ className, label, price, planId, isLabelsColumn, isFeaturedPlan }) => {
  if (isLabelsColumn) {
    return <div className="invisible h-[125px]" aria-hidden />;
  }

  const cta = CTA[planId];

  return (
    <div className={cn('relative z-10 h-[125px] w-[240px] xl:w-[200px] lg:w-[180px]', className)}>
      <h3
        className={cn(
          isFeaturedPlan ? 'text-[#2a9a00] dark:text-green-52' : 'text-[var(--af-ink)]',
          'text-2xl leading-snug font-normal tracking-tighter lg:text-xl'
        )}
      >
        {label}
      </h3>
      <span
        className="mt-3 block truncate leading-snug tracking-extra-tight text-[#61646b] lg:text-[15px] [&_span]:tracking-extra-tight [&_span]:text-[var(--af-ink)]"
        dangerouslySetInnerHTML={{ __html: price }}
      />
      {/* size "sm-new" carries the 14px type itself. "xs" set t-base, and the
          text-[14px]! written beside it to undo that never applied, which is
          the class tools/classcheck refuses. */}
      <Button
        className={cn('mt-5 h-11 w-full', isFeaturedPlan ? 'font-medium' : 'font-normal')}
        size="sm-new"
        theme={isFeaturedPlan ? 'white-filled' : 'outlined'}
        to={cta.url}
      >
        {cta.text}
      </Button>
    </div>
  );
};

const cellTextClass = cn(
  'flex flex-col gap-y-1 leading-snug font-normal tracking-extra-tight text-[#303236] dark:text-gray-new-80',
  '[&_span]:text-sm [&_span]:text-[#61646b]'
);

const Table = () => {
  const tableHeadings = Object.keys(TABLE.headings);
  const rows = TABLE.cols;
  const groupRows = rows.reduce((acc, item, index) => {
    if (typeof item.feature === 'string') acc.push(index);
    return acc;
  }, []);

  return (
    <Container size="1152" className="flex flex-col lg:pr-0 md:pr-0 md:pl-5">
      <ul className="relative no-scrollbars flex w-full px-4.5 pb-2.5 lg:overflow-x-auto lg:overflow-y-hidden lg:pr-8 lg:pl-0 md:pr-5">
        {tableHeadings.map((key, i, arr) => {
          const isHighlightedColumn = key === HIGHLIGHTED;
          const isLabelsColumn = i === 0;
          const heading = TABLE.headings[isLabelsColumn ? arr[1] : key];

          return (
            <li
              className={cn('relative flex flex-col pt-6 xl:pt-4', {
                'z-30 flex-1 bg-[var(--af-paper)] lt:min-w-[200px] lg:sticky lg:top-0 lg:left-0 lg:shadow-[8px_0_16px_-8px_rgba(12,13,13,0.12)] md:min-w-[170px]':
                  isLabelsColumn,
                'basis-[296px] xl:basis-[252px] lg:shrink-0 lg:basis-[240px]': !isLabelsColumn,
                'before:absolute before:top-0 before:-bottom-2.5 before:-left-6 before:z-0 before:w-[288px] before:border before:border-[var(--af-line)] before:bg-[var(--af-off)] xl:before:-left-5 xl:before:w-[248px] lg:before:w-[228px]':
                  isHighlightedColumn,
                'basis-[240px]! xl:basis-[200px]! lg:basis-[240px]! md:basis-[200px]!':
                  i === tableHeadings.length - 1,
              })}
              key={key}
            >
              <TableHeading
                className={cn(i === 1 && 'lg:ml-5')}
                isLabelsColumn={isLabelsColumn}
                isFeaturedPlan={isHighlightedColumn}
                planId={key}
                {...heading}
              />
              <ul className="relative z-10 flex w-full grow flex-col">
                {rows.map((item, index) => {
                  const isGroupTitle = groupRows.includes(index);

                  if (isLabelsColumn) {
                    const { title, subtitle } = isGroupTitle ? {} : item[key];
                    return (
                      <li
                        className={cn(
                          'relative flex flex-col justify-start border-t border-[var(--af-line)]',
                          isGroupTitle
                            ? 'h-[86px] justify-end pb-[18px] lg:h-[66px]'
                            : ['py-[14px] lg:py-2.5', rowClass[item.rows]],
                          index === 0 && 'border-t-0'
                        )}
                        key={index}
                      >
                        {isGroupTitle ? (
                          <span className="text-[18px] leading-snug font-medium tracking-tighter whitespace-nowrap text-[var(--af-ink)]">
                            {item[key]}
                          </span>
                        ) : (
                          <>
                            <span className="relative w-fit pr-3 text-base leading-snug font-normal tracking-extra-tight text-[var(--af-ink)] md:text-[15px]">
                              {title}
                            </span>
                            {subtitle &&
                              (typeof subtitle === 'string' ? (
                                <span className="mt-1 pr-3 text-sm leading-snug font-light tracking-extra-tight text-[#61646b]">
                                  {subtitle}
                                </span>
                              ) : (
                                <Link
                                  to={subtitle.href}
                                  className="mt-1 flex min-h-6 w-fit items-center border-b border-dashed border-[var(--af-line-strong)] text-sm leading-snug font-light tracking-extra-tight text-[#61646b] transition-colors duration-200 hover:border-[var(--af-ink)]"
                                >
                                  {subtitle.text}
                                </Link>
                              ))}
                          </>
                        )}
                      </li>
                    );
                  }

                  const value = item[key];
                  let cell = null;
                  if (typeof value === 'boolean') {
                    cell = value ? (
                      <span className="pricing-check-icon flex size-4 bg-[#2a9a00]">
                        <span className="sr-only">Included</span>
                      </span>
                    ) : (
                      <span className="pricing-cross-icon flex size-[14px] bg-[var(--af-line-strong)]">
                        <span className="sr-only">Not included</span>
                      </span>
                    );
                  } else if (typeof value === 'string') {
                    cell = (
                      <span className={cellTextClass} dangerouslySetInnerHTML={{ __html: value }} />
                    );
                  }

                  return (
                    <li
                      className={cn(
                        'relative flex flex-col justify-start border-t border-[var(--af-line)]',
                        index === 0 && 'border-t-0',
                        isGroupTitle
                          ? 'h-[86px] lg:h-[66px]'
                          : ['py-[14px] lg:py-2.5', rowClass[item.rows]]
                      )}
                      key={index}
                    >
                      <div
                        className={cn(
                          'max-w-[240px] xl:max-w-[200px] lg:max-w-[180px]',
                          i === 1 && 'lg:ml-5'
                        )}
                      >
                        {cell}
                      </div>
                    </li>
                  );
                })}
              </ul>
            </li>
          );
        })}
      </ul>
    </Container>
  );
};

const Plans = ({ className }) => (
  <section id="plans" className={cn('plans bg-[var(--af-paper)] px-safe', className)}>
    <h2 className="sr-only">Compare plans</h2>
    <Table />
  </section>
);

export default Plans;


import Button from '@/components/shared/button';
import Container from '@/components/shared/container';
import Link from '@/components/shared/link';
import SectionLabel from '@/components/shared/section-label';
import LINKS from '@/constants/links';
import { cn } from '@/utils/cn';

import PLATES from '@/components/pages/solutions/plates';
import TableOfContents from '@/components/pages/solutions/table-of-contents';

const slugify = (s) =>
  s
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/(^-|-$)/g, '');

const itemId = (section, item) => `${section.id}-${slugify(item.title)}`;

/* Neon's template IllustratedHero, on paper, with a plate where the SVG was. */
const IllustratedHero = ({ title, subtitle, heroPlate, heroAlt }) => {
  const Plate = PLATES[heroPlate];
  return (
    <section aria-labelledby="page-title" className="border-b border-[var(--af-line)] bg-[var(--af-paper)] text-[var(--af-ink)]">
      <Container
        className="grid grid-cols-2 items-center gap-x-8 py-12 xl:py-10 md:grid-cols-1 md:gap-y-8 md:pt-12 md:pb-10"
        size="1344"
      >
        <div>
          <SectionLabel theme="black">Use cases</SectionLabel>
          <h1
            className="mt-7 text-[clamp(2.5rem,4.35vw,3.875rem)] leading-[1.06] tracking-tighter text-balance md:mt-5 sm:text-[2.25rem] xs:text-[2rem]"
            id="page-title"
          >
            {title}
          </h1>
          <p className="mt-6 max-w-[530px] text-xl leading-normal tracking-extra-tight text-pretty text-gray-new-40 lg:text-lg md:mt-4 sm:text-base">
            {subtitle}
          </p>
          <Button
            className="mt-8 gap-2 lg:h-11 md:mt-6"
            theme="white-filled"
            size="new"
            to={LINKS.requestDemo}
            withArrow
          >
            Request a demo
          </Button>
        </div>
        <figure
          className="min-w-0 border border-[var(--af-line)] bg-[var(--af-off)] p-8 xl:p-6 md:mx-auto md:w-full md:max-w-[560px] md:p-4"
          aria-label={heroAlt}
        >
          {Plate && <Plate />}
        </figure>
      </Container>
    </section>
  );
};

/* The prose-doc measures from Neon's doc-content.css, written out. */
const P = 'mt-[1.125rem] mb-6 text-lg leading-normal tracking-tight text-gray-new-30 md:text-base';
const H2 =
  'anchor-heading mt-14 scroll-mt-20 text-[28px] leading-tight font-medium tracking-tighter text-[var(--af-ink)] md:mt-11 md:text-2xl';
const H3 =
  'mt-8 scroll-mt-20 text-xl leading-snug font-medium tracking-extra-tight text-[var(--af-ink)] md:text-lg';
const A =
  'rounded-sm text-gray-new-20 underline decoration-[rgba(0,0,0,0.40)] decoration-dashed decoration-1 underline-offset-4 transition-all duration-200 hover:decoration-[rgba(0,0,0,0.70)]';

const PlateFigure = ({ plate }) => {
  const Plate = PLATES[plate];
  if (!Plate) return null;
  return (
    <figure className="my-10 border border-[var(--af-line)] bg-[var(--af-off)] p-6 md:my-8 md:p-3">
      <Plate />
    </figure>
  );
};

const SummaryTable = ({ head, items }) => (
  <div className="my-10 overflow-x-auto md:my-8">
    <table className="w-full text-left text-[15px] leading-normal tracking-extra-tight">
      <thead>
        <tr className="border-b border-[var(--af-line)]">
          <th className="w-[34%] py-3 pr-6 font-medium text-[var(--af-ink)] md:w-[38%] md:pr-4">{head[0]}</th>
          <th className="py-3 font-medium text-[var(--af-ink)]">{head[1]}</th>
        </tr>
      </thead>
      <tbody>
        {items.map((item) => (
          <tr key={item.title} className="border-b border-[var(--af-line)] align-top">
            <td className="py-3.5 pr-6 text-[var(--af-ink)] md:pr-4">{item.title}</td>
            <td className="py-3.5 text-gray-new-30">{item.body}</td>
          </tr>
        ))}
      </tbody>
    </table>
  </div>
);

const isInternal = (href) => href.startsWith('/');

const getTableOfContents = (vertical) => [
  ...vertical.sections.map((section) => ({
    id: section.id,
    title: section.title,
    items:
      section.layout === 'table'
        ? []
        : section.items.map((item) => ({ id: itemId(section, item), title: item.title })),
  })),
  { id: 'keep-reading', title: 'Keep reading' },
];

const Post = ({ vertical }) => (
  <article className="col-span-6 col-start-4 ml-7 w-full max-w-[704px] min-w-0 2xl:col-span-7 2xl:col-start-3 xl:col-span-12 xl:col-start-1 xl:mx-auto lg:ml-0 lg:max-w-none md:mx-auto">
    <p className={cn(P, 'mt-0')}>{vertical.intro}</p>

    {vertical.sections.map((section) => (
      <section key={section.id} aria-labelledby={section.id}>
        <h2 id={section.id} className={H2}>
          {section.title}
        </h2>
        {section.lead && <p className={P}>{section.lead}</p>}
        <PlateFigure plate={section.plate} />
        {section.layout === 'table' ? (
          <SummaryTable head={vertical.tableHead} items={section.items} />
        ) : (
          section.items.map((item) => (
            <div key={item.title}>
              <h3 id={itemId(section, item)} className={H3}>
                {item.title}
              </h3>
              <p className={P}>{item.body}</p>
            </div>
          ))
        )}
      </section>
    ))}

    <section aria-labelledby="keep-reading">
      <h2 id="keep-reading" className={H2}>
        Keep reading
      </h2>
      <ul className="mt-6 mb-0 pl-[34px] md:pl-4">
        {vertical.related.map((item) => (
          <li
            key={item.title}
            className="relative my-2.5 text-lg leading-normal tracking-tight text-gray-new-30 before:absolute before:top-0 before:-left-4 before:content-['-'] md:text-base md:before:-left-3.5"
          >
            {isInternal(item.href) ? (
              <Link className={cn(A, 'inline! py-2.5 leading-normal!')} to={item.href}>
                {item.title}
              </Link>
            ) : (
              <a className={cn(A, 'py-2.5')} href={item.href}>
                {item.title}
              </a>
            )}
            . {item.description}
          </li>
        ))}
      </ul>
    </section>
  </article>
);

const VerticalPage = ({ vertical }) => (
  <div className="flex flex-1 flex-col bg-[var(--af-paper)] text-[var(--af-ink)] safe-paddings lg:block">
    <IllustratedHero
      title={vertical.title}
      subtitle={vertical.subtitle}
      heroPlate={vertical.heroPlate}
      heroAlt={vertical.heroAlt}
    />
    <Container
      className="grid w-full flex-1 grid-cols-12 gap-x-8 pt-[88px] pb-[116px] 2xl:gap-x-7 xl:pt-[62px] xl:pb-24 lg:block lg:gap-x-5 lg:pt-12 lg:pb-20 md:pb-[72px]"
      size="1600"
    >
      <Post vertical={vertical} />
      <aside className="relative col-span-2 col-start-11 mt-4 -ml-6 w-full max-w-[312px] min-w-64 justify-self-end 2xl:col-span-3 2xl:col-start-10 2xl:ml-auto xl:hidden">
        <div className="sticky top-[84px] flex max-h-[calc(100vh-84px)] w-full max-w-64 flex-col overflow-y-auto pb-5">
          <TableOfContents items={getTableOfContents(vertical)} />
        </div>
      </aside>
    </Container>
  </div>
);

export default VerticalPage;

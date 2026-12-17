import NextLink from 'next/link';

import { SiteLayout } from '@/components/layout/SiteLayout';
import Container from '@/components/shared/container';
import { PageJsonLd } from '@/lib/jsonld';

import styles from '@/components/pages/legal/legal.module.css';

// Neon's static page template (src/app/[slug]/pages/static-page.jsx): one
// narrow column, a title in the display face, then the document as prose.
// Antifailure's legal pages carry a heading and a lead under the title, which
// sit where Neon's "Last Updated" line sits. `path` is the route, for the
// page's structured data and breadcrumb trail.
export const StaticPage = ({ path, title, heading, lead, children }) => (
  <SiteLayout overlay={false}>
    <PageJsonLd path={path} />
    <article className="bg-white py-48 text-[#0c0d0d] safe-paddings 3xl:py-44 2xl:py-40 xl:py-32 lg:pt-12 lg:pb-24 md:pt-6 md:pb-20">
      <Container size="xs">
        <h1 className="t-5xl font-title leading-normal font-semibold text-balance">{title}</h1>
        {heading && (
          <p className="mt-8 text-2xl leading-snug font-medium tracking-tighter text-balance text-[#0c0d0d] 2xl:mt-7 xl:mt-6 md:text-xl">
            {heading}
          </p>
        )}
        {lead && (
          <p className="mt-4 text-lg leading-normal tracking-tight text-gray-new-30 md:text-base">
            {lead}
          </p>
        )}
      </Container>
      <Container size="xs">
        <div className={`${styles.doc} mt-8 2xl:mt-7 xl:mt-6`}>{children}</div>
      </Container>
    </article>
  </SiteLayout>
);

// Antifailure's SpecTable, set as a definition list in the prose column so it
// stacks on a phone instead of scrolling sideways.
export const Spec = ({ rows }) => (
  <dl className="not-prose my-10 border-t border-gray-new-90 md:my-8">
    {rows.map(([term, detail]) => (
      <div
        key={term}
        className="grid grid-cols-[200px_1fr] gap-x-8 border-b border-gray-new-90 py-5 md:grid-cols-1 md:gap-y-1.5 md:py-4"
      >
        <dt className="text-base leading-snug font-medium tracking-extra-tight text-[#0c0d0d]">
          {term}
        </dt>
        <dd className="text-base leading-normal tracking-extra-tight text-gray-new-30">{detail}</dd>
      </div>
    ))}
  </dl>
);

// Antifailure's Ledger: flat statements, one per row.
export const Ledger = ({ items }) => (
  <ul className="not-prose my-10 border-t border-gray-new-90 md:my-8">
    {items.map((item) => (
      <li
        key={item}
        className="border-b border-gray-new-90 py-4 text-lg leading-snug tracking-tight text-[#0c0d0d] md:text-base"
      >
        {item}
      </li>
    ))}
  </ul>
);

// The counsel notice, drawn as Neon's prose admonition (left rule, tinted ground).
export const CounselNotice = ({ children }) => (
  <div className="not-prose my-9 border-l-2 border-[#8A6A12] bg-gray-new-98 py-4 pr-5 pl-[1.125rem]">
    <p className="text-sm leading-none font-medium tracking-extra-tight text-[#8A6A12] uppercase">
      Drafted, not reviewed by counsel
    </p>
    <p className="mt-2.5 text-base leading-normal tracking-extra-tight text-gray-new-20">
      {children}
    </p>
  </div>
);

// A fact nobody has supplied yet, rendered as an obvious blank.
export const Blank = ({ children }) => (
  <span className="rounded-[4px] border-b border-dashed border-[#8A6A12]/70 bg-[#8A6A12]/[0.08] px-1.5 font-mono text-[0.82em] tracking-snug text-[#8A6A12]">
    {children} to be supplied
  </span>
);

export const Related = ({ items }) => (
  <>
    <h2>Keep reading</h2>
    <ul className="not-prose mt-6 grid grid-cols-3 gap-x-8 gap-y-6 md:grid-cols-1">
      {items.map(({ href, title, description }) => {
        const external = href.startsWith('http');
        const Tag = external ? 'a' : NextLink;
        return (
          <li key={href}>
            <Tag
              href={href}
              {...(external ? {} : { prefetch: false })}
              className="group flex min-h-11 flex-col border-t border-gray-new-90 pt-4"
            >
              <span className="text-lg leading-snug font-medium tracking-extra-tight text-[#0c0d0d]">
                {title}
              </span>
              <span className="mt-1.5 text-base leading-normal tracking-extra-tight text-gray-new-40">
                {description}
              </span>
              <span className="mt-3 text-sm tracking-extra-tight text-gray-new-50 transition-colors duration-200 group-hover:text-[#0c0d0d]">
                Read
              </span>
            </Tag>
          </li>
        );
      })}
    </ul>
  </>
);

export const InternalLink = ({ href, children }) => (
  <NextLink prefetch={false} href={href}>
    {children}
  </NextLink>
);

// Lists the environment variables named in Antifailure's lib/legal-facts.ts,
// rendered the way the privacy page renders them.
export const VariableList = ({ names }) =>
  names.map((name, i, all) => (
    <span key={name}>
      <code>{name}</code>
      {i < all.length - 1 ? (i === all.length - 2 ? ' and ' : ', ') : ''}
    </span>
  ));

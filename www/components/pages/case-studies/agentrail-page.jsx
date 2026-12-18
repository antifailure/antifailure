import ArticleLayout from '@/components/pages/blog/article-layout';
import TableOfContents from '@/components/pages/blog/table-of-contents';
import Link from '@/components/shared/link';

import {
  INTRO,
  NEXT_REQUESTS,
  PROFILE,
  QUOTE,
  ROLLOUT,
  SOURCE_NOTE,
  SPOKESPERSON,
  STARTING_POINT,
  STATS,
  WHY_IT_WORKED,
} from '@/components/pages/case-studies/agentrail-facts';
import AgentrailWordmark from '@/components/pages/case-studies/agentrail-wordmark';

const SECTIONS = [
  { id: 'the-starting-point', title: 'The starting point' },
  { id: 'why-antifailure-worked', title: 'Why Antifailure worked' },
  { id: 'how-the-rollout-went', title: 'How the rollout went' },
  { id: 'what-agentrail-asked-for-next', title: 'What Agentrail asked for next' },
];

const FACTS = [
  ['Industry', PROFILE.industry],
  ['Focus', PROFILE.focus],
  ['Customer since', PROFILE.customerSince],
];

// Neon's BlogQuote (components/shared/blog-quote) in light.
const Quote = () => (
  <figure className="my-10 border-l-2 border-[#39A57D] pl-6 lg:my-8 md:my-6">
    <blockquote className="max-w-[710px] font-mono text-xl leading-snug font-normal tracking-tighter text-[#0c0d0d] sm:text-[18px]">
      “{QUOTE}”
    </blockquote>
    <figcaption className="mt-5 flex items-center gap-2.5 md:mt-4">
      <img
        className="size-8 shrink-0 rounded-full object-cover"
        src={SPOKESPERSON.photo}
        alt=""
        width={32}
        height={32}
      />
      <span className="text-base leading-snug font-medium tracking-tighter text-[#0c0d0d] sm:text-[14px]">
        {SPOKESPERSON.name},{' '}
        <cite className="font-normal text-gray-new-40 not-italic">{SPOKESPERSON.role}</cite>
      </span>
    </figcaption>
  </figure>
);

const Stats = () => (
  <dl className="my-10 grid grid-cols-3 border-y border-gray-new-90 md:my-8 sm:grid-cols-1">
    {STATS.map(({ value, label }, index) => (
      <div
        key={label}
        className={
          index === 0
            ? 'py-6 pr-6 sm:pr-0'
            : 'border-l border-gray-new-90 py-6 pl-6 sm:border-t sm:border-l-0 sm:pl-0'
        }
      >
        <dt className="text-[40px] leading-none tracking-tighter text-[#0c0d0d] tabular-nums lg:text-[32px]">
          {value}
        </dt>
        <dd className="mt-3 text-[15px] leading-snug tracking-extra-tight text-gray-new-40">
          {label}
        </dd>
      </div>
    ))}
  </dl>
);

const Facts = () => (
  <div className="mt-12 border-t border-gray-new-90 pt-8">
    <AgentrailWordmark className="h-[18px] w-auto text-[#0c0d0d]" />
    <dl className="mt-5 flex flex-col gap-4">
      {FACTS.map(([term, value]) => (
        <div key={term}>
          <dt className="font-mono text-[11px] md:text-xs leading-none font-medium tracking-extra-tight text-gray-new-50 uppercase">
            {term}
          </dt>
          <dd className="mt-1.5 text-sm leading-snug tracking-extra-tight text-[#0c0d0d]">
            {value}
          </dd>
        </div>
      ))}
    </dl>
    <Link
      className="mt-6 text-sm font-medium tracking-extra-tight text-[#0c0d0d] underline decoration-black/30 underline-offset-4 transition-colors duration-200 hover:decoration-black"
      to={PROFILE.site}
      isExternal
      withArrow
    >
      {PROFILE.siteLabel}
    </Link>
  </div>
);

const AgentrailPage = () => (
  <ArticleLayout
    backHref="/case-studies"
    backLabel="Case studies"
    category={PROFILE.industry}
    title="How Agentrail ran Antifailure across about 7,000 commits in four weeks"
    description={INTRO}
    metaLeft={
      <>
        <img
          className="size-8 shrink-0 rounded-full object-cover"
          src={SPOKESPERSON.photo}
          alt=""
          width={32}
          height={32}
        />
        <span className="text-[15px] leading-dense font-medium tracking-extra-tight text-[#0c0d0d]">
          {SPOKESPERSON.name}
          <span className="ml-1.5 font-normal text-gray-new-40">{SPOKESPERSON.role}</span>
        </span>
      </>
    }
    metaRight={`Customer since ${PROFILE.customerSince}`}
    aside={
      <>
        <TableOfContents items={SECTIONS} />
        <Facts />
      </>
    }
  >
    <Quote />
    <Stats />

    <h2 id={SECTIONS[0].id}>{SECTIONS[0].title}</h2>
    <p>
      Two codebases share one set of migrations, and nothing in a normal test run puts them
      together.
    </p>
    <ol>
      {STARTING_POINT.map(({ title, body }) => (
        <li key={title}>
          <strong>{title}.</strong> {body}
        </li>
      ))}
    </ol>

    <h2 id={SECTIONS[1].id}>{SECTIONS[1].title}</h2>
    <p>
      Antifailure builds a disposable copy of the stack for a change and rehearses its migrations
      there.
    </p>
    <ol>
      {WHY_IT_WORKED.map(({ title, body }) => (
        <li key={title}>
          <strong>{title}.</strong> {body}
        </li>
      ))}
    </ol>

    <h2 id={SECTIONS[2].id}>{SECTIONS[2].title}</h2>
    <p>From first pilot to paying customer in 54 days.</p>
    <ul>
      {ROLLOUT.map((step) => (
        <li key={step}>{step}.</li>
      ))}
    </ul>
    <p>Agentrail said the first setup took longer than it should.</p>

    <h2 id={SECTIONS[3].id}>{SECTIONS[3].title}</h2>
    <ul>
      {NEXT_REQUESTS.map(([title, body]) => (
        <li key={title}>
          <strong>{title}.</strong> {body}
        </li>
      ))}
    </ul>
    <p>Agentrail became a paying Antifailure customer on December 14, 2026.</p>

    <p className="!mt-12 border-t border-gray-new-90 pt-6 !text-[14px] leading-snug text-gray-new-50">
      {SOURCE_NOTE}
    </p>
  </ArticleLayout>
);

export default AgentrailPage;

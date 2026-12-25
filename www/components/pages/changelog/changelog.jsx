import { Shot } from '@/components/home/stack/Shot';
import { Board, Cell, StackPage, Top } from '@/components/stack/kit';
import Link from '@/components/shared/link';
import LINKS from '@/constants/links';
import { cn } from '@/utils/cn';

import proseStyles from '@/components/pages/blog/prose.module.css';

import s from '@/components/pages/changelog/changelog.module.css';
import { formatDate } from '@/components/pages/blog/utils';

import ChangelogControls from '@/components/pages/changelog/controls';

/**
 * The changelog in Neon's changelog design (components/pages/changelog): one
 * narrow column, each group under a hairline with its date in the gutter.
 *
 * The data is lib/changelog.ts changelogView(), which the route reads at build
 * time from the repository's commits and its frozen .changes fragments. The
 * redesign rendered a JSON copy of that view instead, frozen on the day it was
 * made; this renders whatever the build's git history says.
 *
 * Two readers, and they want different things. One wants to know what changed
 * lately and will scan a few days; the other is looking for one change and
 * wants it in seconds. So the page is a plain list grouped by the day each
 * change landed, newest first, every entry one scannable line headed by its
 * author's own opening sentence, and opening one is a `details` element.
 *
 * Collapsed is not hidden. The prose is in the HTML, which is what a crawler,
 * an answer engine and the markdown twin all read, and what the search here
 * reads too. A reader with no JavaScript gets the whole changelog, because
 * `details` needs no script to open.
 *
 * The outline is h1, a group h3 (a day, or a category under the h2 Earlier
 * changes), then each entry's headline as an h4. scripts/markdown-twins.mjs
 * takes headings and paragraphs out of the built HTML, so a group label drawn
 * as a bare link, or a headline drawn as a span, would drop out of the twin an
 * answer engine reads.
 */

const BLURBS = {
  added: 'Something the product could not do before.',
  changed: 'Behaviour that already existed and now works differently.',
  fixed: 'Something that claimed to work and did not.',
  security: 'A defect with a consequence for the safety of your data or your build.',
};

// Commits are listed in history order, and author dates can interleave, so the
// same day can appear more than once. One group per day, in first-seen order.
const mergeDays = (days) => {
  const byDay = new Map();
  for (const day of days) {
    const key = day.day ?? 'undated';
    if (!byDay.has(key)) byDay.set(key, { day: day.day, entries: [] });
    byDay.get(key).entries.push(...day.entries);
  }
  return [...byDay.values()];
};

const Arrow = () => (
  <svg
    className="block h-3.5 w-3 flex-none text-[#33bf00] md:size-2.5"
    viewBox="0 0 12 14"
    fill="none"
    aria-hidden="true"
  >
    <path d="M12 7L3 12.1962L3 1.80385L12 7Z" fill="currentColor" />
  </svg>
);

const renderSpan = (span, index) => {
  switch (span.kind) {
    case 'code':
      return <code key={index}>{span.text}</code>;
    case 'strong':
      return <strong key={index}>{span.spans.map(renderSpan)}</strong>;
    case 'em':
      return <em key={index}>{span.spans.map(renderSpan)}</em>;
    case 'link':
      return (
        <a key={index} href={span.href}>
          {span.text}
        </a>
      );
    default:
      return <span key={index}>{span.text}</span>;
  }
};

const Block = ({ block }) =>
  block.kind === 'ul' ? (
    <ul>
      {block.items.map((item, index) => (
        <li key={index}>{item.map(renderSpan)}</li>
      ))}
    </ul>
  ) : (
    <p>{block.spans.map(renderSpan)}</p>
  );

const CategoryTag = ({ category }) => (
  <span className={category === 'security' ? s.security : s.tag}>{category}</span>
);

const EntryMeta = ({ entry }) => {
  const date = entry.landed ? formatDate(entry.landed.slice(0, 10)) : null;
  if (!date && entry.categories.length < 2) return null;
  return (
    <span className={s.meta}>
      {date && <time dateTime={entry.landed.slice(0, 10)}>{date}</time>}
      {entry.categories.length > 1 &&
        entry.categories.map((category) => <CategoryTag key={category} category={category} />)}
    </span>
  );
};

// A commit's short hash links to the commit on GitHub. The c-prefixed slug is
// only the element id, so it is never shown as a label. Fragment entries have
// no commit and keep the slug as an anchor to themselves.
const SourceLink = ({ entry }) =>
  entry.source ? (
    <a
      className={s.source}
      href={entry.source.url}
      rel="noopener"
      aria-label={`Commit ${entry.source.short} on GitHub`}
    >
      {entry.source.short}
    </a>
  ) : (
    <a className={s.source} href={`#${entry.slug}`}>
      {entry.slug}
    </a>
  );

const EntryRow = ({ entry, showMeta }) => {
  const hasBody = entry.sections.length > 0 || (entry.blocks?.length ?? 0) > 0;
  const head = (
    <span className={s.main}>
      {showMeta && <EntryMeta entry={entry} />}
      <h4 className={s.headline}>{entry.headline.map(renderSpan)}</h4>
    </span>
  );

  if (!hasBody) {
    return (
      <div id={entry.slug} data-entry className={cn(s.entry, s.row)}>
        {head}
        <span className={s.aside}>
          <SourceLink entry={entry} />
        </span>
      </div>
    );
  }

  return (
    <details id={entry.slug} data-entry className={s.entry}>
      <summary className={cn(s.row, s.summary)}>
        {head}
        <span aria-hidden="true" className={s.chevron} />
      </summary>
      <div className={cn(proseStyles.prose, s.body)}>
        {entry.sections.map((section, sectionIndex) => (
          <div key={sectionIndex} className={sectionIndex === 0 ? undefined : s.section}>
            {entry.sections.length > 1 && (
              <p>
                <CategoryTag category={section.category} />
              </p>
            )}
            {section.blocks.map((block, blockIndex) => (
              <Block key={blockIndex} block={block} />
            ))}
          </div>
        ))}
        {entry.blocks?.map((block, blockIndex) => (
          <Block key={blockIndex} block={block} />
        ))}
      </div>
      <div className={s.foot}>
        <SourceLink entry={entry} />
      </div>
    </details>
  );
};

/** One group under a hairline, its label in the left gutter on wide screens. */
const Group = ({ id, label, dateTime = null, count, noun, blurb = null, children }) => (
  <article data-group={id} className="flex">
    <div className="relative w-full pt-10 pb-24 before:absolute before:top-0 before:-left-40 before:h-px before:w-[calc(100%+160px)] before:bg-gray-new-90 xl:before:left-0 xl:before:w-full md:pt-8 md:pb-12">
      <div className="absolute top-9.5 -left-40 w-32 xl:relative xl:top-0 xl:left-0 xl:w-auto">
        <h3 id={id} className="scroll-mt-24">
          <a
            className="flex min-h-11 items-center gap-1.5 font-mono text-[13px] leading-none font-medium whitespace-nowrap text-gray-new-20 uppercase transition-colors duration-200 hover:text-[#0c0d0d] xl:py-0"
            href={`#${id}`}
          >
            <Arrow />
            {dateTime ? <time dateTime={dateTime}>{label}</time> : <span>{label}</span>}
          </a>
        </h3>
        <p className="mt-0.5 pl-[18px] font-mono text-[12px] leading-none tracking-extra-tight text-gray-new-50 uppercase xl:mt-2.5 xl:pl-[18px]">
          <span data-group-count>{count}</span> <span data-group-noun>{noun}</span>
        </p>
      </div>
      {blurb && (
        <p className="mb-2 text-base leading-snug tracking-extra-tight text-gray-new-40 xl:mt-4">
          {blurb}
        </p>
      )}
      <div className="xl:mt-3">{children}</div>
    </div>
  </article>
);

/** How many days show at once. The rest is one press away, and in the page for a search or a crawler. */
const OPEN_DAYS = 10;

const dayGroup = (day) => {
  const id = day.day ? `day-${day.day}` : 'undated';
  return (
    <Group
      key={id}
      id={id}
      label={day.day ? formatDate(day.day) : 'Undated'}
      dateTime={day.day}
      count={day.entries.length}
      noun={day.entries.length === 1 ? 'change' : 'changes'}
    >
      {day.entries.map((entry) => (
        <EntryRow key={entry.slug} entry={entry} showMeta={false} />
      ))}
    </Group>
  );
};

const Changelog = ({ view, cutoffLabel }) => {
  const days = mergeDays(view.days);
  const { archive, total } = view;

  return (
    <div className="bg-white">
      <StackPage>
        <Top
          title="What is new in Antifailure."
          lead="Features, improvements and fixes, newest first. Every change we ship ends up here by itself."
        >
          <Board>
            <div className="two told seek">
              <Cell>
                {total === 0 ? (
                  <p className="cell-text">
                    Nothing has been recorded yet. The first entry appears here when the first change lands.
                  </p>
                ) : (
                  <ChangelogControls total={total} />
                )}
              </Cell>
              <Cell>
                <Shot first name="changeCrane" alt="A crane puts one more block on a growing stack." sizes="(max-width: 860px) 88vw, 700px" />
              </Cell>
            </div>
          </Board>
        </Top>
      </StackPage>
      <div className="mx-auto w-full max-w-208 pb-40 xl:pb-32 lg:px-8 lg:pb-28 md:px-5 md:pb-20">
        {days.length > 0 && (
          <section data-section className="mt-14" aria-label="Changes by day">
            {days.slice(0, OPEN_DAYS).map(dayGroup)}
            {days.length > OPEN_DAYS && (
              <details data-fold className={s.fold}>
                <summary>Show older changes</summary>
                {days.slice(OPEN_DAYS).map(dayGroup)}
              </details>
            )}
          </section>
        )}

        {archive.length > 0 && (
          <section data-section className="mt-10" aria-labelledby="earlier-changes">
            <h2
              id="earlier-changes"
              className="text-[36px] leading-dense tracking-tighter text-[#0c0d0d] xl:text-[32px] md:text-[28px]"
            >
              Earlier changes
            </h2>
            <p className="mt-4 text-lg leading-snug tracking-extra-tight text-gray-new-40 md:text-base">
              Before commits became the changelog, each entry was a written note. They keep the
              dates they landed.
            </p>
            <nav aria-label="Earlier changes by category" className="mt-6 mb-14">
              <ul className="flex flex-wrap gap-x-6">
                {archive.map((group) => (
                  <li key={group.category}>
                    <a
                      href={`#earlier-${group.category}`}
                      data-chip={`earlier-${group.category}`}
                      aria-label={`${group.category}, ${group.entries.length} entries`}
                      className="flex min-h-11 items-center gap-2 font-mono text-[14px] font-medium tracking-extra-tight text-gray-new-40 uppercase transition-colors duration-200 hover:text-[#0c0d0d] [&[hidden]]:hidden"
                    >
                      <span className={group.category === 'security' ? 'text-[#C43D3D]' : undefined}>
                        {group.category}
                      </span>
                      <span className="text-gray-new-60" data-chip-count>
                        {group.entries.length}
                      </span>
                    </a>
                  </li>
                ))}
              </ul>
            </nav>
            <details data-fold className={s.fold}>
              <summary>Show earlier changes</summary>
            {archive.map((group) => (
              <Group
                key={group.category}
                id={`earlier-${group.category}`}
                label={group.category}
                count={group.entries.length}
                noun="entries"
                blurb={BLURBS[group.category]}
              >
                {group.entries.map((entry) => (
                  <EntryRow key={entry.slug} entry={entry} showMeta />
                ))}
              </Group>
            ))}
            </details>
          </section>
        )}

        <section className="relative pt-10 before:absolute before:top-0 before:-left-40 before:h-px before:w-[calc(100%+160px)] before:bg-gray-new-90 xl:before:left-0 xl:before:w-full">
          <h2 className="text-xl leading-tight font-medium tracking-tight text-[#0c0d0d]">
            How this page is made
          </h2>
          <div className="mt-4 text-base leading-normal tracking-extra-tight text-gray-new-40">
            <p>
              A date here is the day the entry landed on the main branch, read from the commit that
              brought it there. Nothing on this page is typed by hand or backfilled.
            </p>
            <p className="mt-4">
              {cutoffLabel
                ? `Entries from before the cutoff date (${cutoffLabel}) come from the changelog fragments the repository kept before commit-based entries began, and sit under Earlier changes; everything after it is a commit, newest first. `
                : 'Every entry here comes from the changelog fragments the repository kept before commit-based entries began. '}
              Every change that passes its checks on the main branch ships, so there are no
              versions. Each commit is on{' '}
              <Link
                className="text-[#0c0d0d] underline decoration-black/30 underline-offset-4 hover:decoration-black"
                to={LINKS.github}
                isExternal
              >
                GitHub
              </Link>
              .
            </p>
          </div>
        </section>
      </div>
    </div>
  );
};

export default Changelog;

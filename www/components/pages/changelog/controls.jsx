'use client';

import { useCallback, useEffect, useRef, useState } from 'react';

import SearchIcon from '@/icons/search.inline.svg';

/**
 * Antifailure's changelog search (www/app/changelog/Controls.tsx) in the box
 * Neon's changelog uses for its subscribe form. It filters the entries already
 * rendered on the page by their text, so no entry is shipped twice, and it
 * keeps every count on the page true to what is showing.
 */
const ChangelogControls = ({ total }) => {
  const [ready, setReady] = useState(false);
  const [query, setQuery] = useState('');
  const [shown, setShown] = useState(total);
  const [expanded, setExpanded] = useState(false);
  const rows = useRef(null);

  const index = useCallback(() => {
    if (rows.current) return rows.current;
    rows.current = [...document.querySelectorAll('[data-entry]')].map((el) => ({
      el,
      text: (el.textContent ?? '').toLowerCase(),
    }));
    return rows.current;
  }, []);

  useEffect(() => setReady(true), []);

  // A link to one entry opens it, since a fragment does not reliably reach
  // inside a closed details element.
  useEffect(() => {
    const open = () => {
      const id = decodeURIComponent(window.location.hash.replace(/^#/, ''));
      if (!id) return;
      const target = document.getElementById(id);
      let shut = false;
      for (let at = target?.closest('details'); at; at = at.parentElement?.closest('details')) {
        shut ||= !at.open;
        at.open = true;
      }
      if (shut) target.scrollIntoView({ block: 'start' });
    };
    open();
    window.addEventListener('hashchange', open);
    return () => window.removeEventListener('hashchange', open);
  }, []);

  useEffect(() => {
    if (!ready) return;
    const needle = query.trim().toLowerCase();

    let visible = 0;
    for (const row of index()) {
      const matches = needle === '' || row.text.includes(needle);
      row.el.hidden = !matches;
      if (matches) visible += 1;
    }

    for (const group of document.querySelectorAll('[data-group]')) {
      const count = [...group.querySelectorAll('[data-entry]')].filter((e) => !e.hidden).length;
      group.hidden = count === 0;
      const badge = group.querySelector('[data-group-count]');
      if (badge) badge.textContent = String(count);
      const noun = group.querySelector('[data-group-noun]');
      if (noun) noun.textContent = count === 1 ? 'change' : 'changes';

      const anchor = group.getAttribute('data-group');
      const chip = anchor ? document.querySelector(`[data-chip="${anchor}"]`) : null;
      if (chip) {
        chip.hidden = count === 0;
        const chipCount = chip.querySelector('[data-chip-count]');
        if (chipCount) chipCount.textContent = String(count);
        const named = chip.getAttribute('aria-label');
        if (named) {
          chip.setAttribute('aria-label', named.replace(/, \d+ entries$/, `, ${count} entries`));
        }
      }
    }

    for (const section of document.querySelectorAll('[data-section]')) {
      const count = [...section.querySelectorAll('[data-entry]')].filter((e) => !e.hidden).length;
      section.hidden = needle !== '' && count === 0;
    }

    // The older entries are folded away. A search looks there too, so it unfolds them.
    if (needle !== '') for (const fold of document.querySelectorAll('[data-fold]')) fold.open = true;

    setShown(visible);
  }, [ready, query, index]);

  // Only what is showing, so expanding after a search opens the answers.
  const setAllOpen = (open) => {
    for (const row of index()) {
      if (!row.el.hidden && row.el.tagName === 'DETAILS') row.el.open = open;
    }
    setExpanded(open);
  };

  return (
    <section className="relative">
      <div className="relative z-10">
        <h2 className="text-xl leading-tight font-medium tracking-tight text-[#0c0d0d] sm:text-lg/tight">
          Looking for something?
        </h2>
        <p className="cell-text">Type a word, and we look through every change since the beginning, the older ones too.</p>
        <div className="mt-5 flex max-w-[608px] items-start gap-3 sm:max-w-none sm:flex-col">
          <label className="relative block w-full" htmlFor="changelog-search">
            <span className="sr-only">Search the changelog</span>
            <SearchIcon
              className="pointer-events-none absolute top-1/2 left-4 size-4 -translate-y-1/2 text-gray-new-50"
              aria-hidden
            />
            {/* 16px so iOS Safari does not zoom the page when the field takes focus. */}
            <input
              id="changelog-search"
              type="search"
              value={query}
              autoComplete="off"
              disabled={!ready}
              placeholder={`A word in any of the ${total} entries`}
              className="remove-autocomplete-styles m-0 h-11 w-full rounded-none border border-[#CCD6D0] bg-white py-0 pr-4 pl-11 text-base leading-none tracking-tight text-[#0c0d0d] transition-colors duration-200 outline-none placeholder:text-gray-new-50 focus:border-gray-new-50 search-cancel:appearance-none"
              onChange={(event) => setQuery(event.target.value)}
            />
          </label>
          <button
            type="button"
            disabled={!ready}
            className="flex h-11 min-w-[150px] shrink-0 cursor-pointer items-center justify-center rounded-full bg-[#0c0d0d] px-7 text-[15px] leading-none font-medium tracking-tight text-white transition-colors duration-200 hover:bg-[#303236] disabled:cursor-default sm:w-full"
            onClick={() => setAllOpen(!expanded)}
          >
            {expanded ? 'Collapse all' : 'Expand all'}
          </button>
        </div>
        <p
          aria-live="polite"
          className="font-mono text-[12px] tracking-extra-tight text-gray-new-40 uppercase empty:hidden [&:not(:empty)]:mt-4"
        >
          {query.trim() === '' ? null : (
            <>
              {shown === 0 ? 'Nothing matches' : `${shown} of ${total} entries`}
              {' · '}
              <button
                type="button"
                className="-my-3 cursor-pointer py-3 uppercase underline decoration-black/25 underline-offset-4 hover:text-[#0c0d0d] hover:decoration-black"
                onClick={() => setQuery('')}
              >
                Clear
              </button>
            </>
          )}
        </p>
        {shown === 0 && (
          <p className="mt-3 max-w-[608px] text-[15px] leading-snug tracking-extra-tight text-gray-new-40">
            The search reads every word of every entry, the collapsed ones included, so a term it
            cannot find was not written.
          </p>
        )}
      </div>
    </section>
  );
};

export default ChangelogControls;

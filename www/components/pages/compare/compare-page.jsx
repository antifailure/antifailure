import Link from 'next/link';

import LINKS from '@/constants/links';
import { NextStep } from '@/components/home/stack/sections';
import { Board, Go, Section, StackPage, Top } from '@/components/stack/kit';
import { GROUPS, TOOLS } from '@/lib/compare';
import Versus from './versus';
import './compare.css';

const ComparePage = () => (
  <StackPage>
    <Top
      title="How Antifailure compares"
      lead="Most tools look at one part of your app: its code, its pages, its data or its speed. Antifailure tests each change on a temporary copy of your whole app. Each page says what both tools do, and when the other one fits you better."
      actions={<Go to={LINKS.requestDemo}>Book a demo</Go>}
    >
      <Versus slug="index" name="Other tools" back="#e9ecea" them="Most check one part of your app." us="Checks the whole app." />
    </Top>
    {GROUPS.map((group, i) => (
      <Section tint={i % 2 === 1} key={group} id={group.toLowerCase().replaceAll(' ', '-')} title={group}>
        <Board>
          <ul className="vs-tools">
            {TOOLS.filter((tool) => tool.group === group).map(({ slug, name, icon, back, dark, line }) => (
              <li key={slug}>
                <h3>
                  <span className={dark ? 'dark' : undefined} style={{ background: back }}>
                    {/* eslint-disable-next-line @next/next/no-img-element */}
                    <img src={`/home/tools/${icon}`} width="26" height="26" alt="" />
                  </span>
                  <Link href={`/compare/${slug}`} prefetch={false}>
                    {name}
                  </Link>
                </h3>
                <p>{line}</p>
              </li>
            ))}
          </ul>
        </Board>
      </Section>
    ))}
    <Section className="ask-us" id="how-we-compare" title="How we compare">
      <div className="vs-text">
        <p>
          We make Antifailure, so check what matters to you. Each page links to the other company&rsquo;s own pages and says when we looked at them.
          The names belong to their owners.
        </p>
        <p>
          If something is wrong or old, <a href="https://github.com/antifailure/antifailure/issues">tell us</a> and we will fix it.
        </p>
      </div>
    </Section>
    <NextStep />
  </StackPage>
);

export default ComparePage;

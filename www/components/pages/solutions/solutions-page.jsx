import LINKS from '@/constants/links';
import { NextStep } from '@/components/home/stack/sections';
import { HUB, VERTICALS } from '@/components/pages/solutions/data';
import { Board, Fit, Go, StackPage, Top } from '@/components/stack/kit';

const SolutionsPage = () => (
  <StackPage>
    <Top title={HUB.heading} lead={HUB.lead} actions={<Go to={LINKS.requestDemo}>Book a demo</Go>}>
      <Board>
        {[VERTICALS.slice(0, 2), VERTICALS.slice(2)].map((row) => (
          <div className="two" key={row[0].slug}>
            {row.map(({ slug, name, card, cardShot }) => (
              <Fit
                first
                key={slug}
                title={name}
                text={card}
                shot={cardShot}
                more={`See ${name.toLowerCase()}`}
                href={`/solutions/${slug}`}
              />
            ))}
          </div>
        ))}
      </Board>
    </Top>
    <NextStep />
  </StackPage>
);

export default SolutionsPage;

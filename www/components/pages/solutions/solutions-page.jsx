import LINKS from '@/constants/links';
import { NextStep } from '@/components/home/stack/sections';
import { HUB, VERTICALS } from '@/components/pages/solutions/data';
import PLATES from '@/components/pages/solutions/plates';
import { Board, Cell, Go, Points, Section, StackPage, Top } from '@/components/stack/kit';

const SolutionsPage = () => (
  <StackPage>
    <Top title={HUB.heading} lead={HUB.lead} actions={<Go to={LINKS.requestDemo}>Request a demo</Go>}>
      <Points items={HUB.fits.map(({ title, body }) => ({ title, text: body }))} />
      <p className="part-note">{HUB.fitsNote}</p>
    </Top>
    <Section tint id="use-cases" title="Use cases">
      <div className="stories">
        {VERTICALS.map(({ slug, name, card, tags, cardPlate }) => {
          const Plate = PLATES[cardPlate];
          return (
            <Board key={slug}>
              <div className="two lean">
                <Cell good mode={tags.join(', ')} title={name} text={card}>
                  <p className="more">
                    <a href={`/solutions/${slug}`}>
                      Learn more<span className="sr-only"> about {name}</span>
                    </a>
                  </p>
                </Cell>
                <Cell>
                  <div className="plate">{Plate && <Plate />}</div>
                </Cell>
              </div>
            </Board>
          );
        })}
      </div>
    </Section>
    <NextStep />
  </StackPage>
);

export default SolutionsPage;

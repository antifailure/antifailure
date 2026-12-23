import LINKS from '@/constants/links';
import { NextStep } from '@/components/home/stack/sections';
import PLATES from '@/components/pages/solutions/plates';
import { Board, Cell, Go, Section, StackPage, Top } from '@/components/stack/kit';

const slugify = (s) =>
  s
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/(^-|-$)/g, '');

const Plate = ({ name, label = undefined }) => {
  const Drawing = PLATES[name];
  return Drawing ? (
    <figure className="plate" aria-label={label}>
      <Drawing />
    </figure>
  ) : null;
};

const VerticalPage = ({ vertical }) => (
  <StackPage>
    <Top
      id="page-title"
      title={vertical.title}
      lead={vertical.subtitle}
      actions={
        <>
          <Go to={LINKS.requestDemo}>Request a demo</Go>
          <Go line to={LINKS.quickstart}>
            Get started
          </Go>
        </>
      }
    >
      <div className="pane plate-pane">
        <Plate name={vertical.heroPlate} label={vertical.heroAlt} />
      </div>
    </Top>
    {vertical.sections.map((section, index) => (
      <Section
        id={section.id}
        key={section.id}
        lead={section.lead ?? (index === 0 ? vertical.intro : null)}
        tint={index % 2 === 0}
        title={section.title}
      >
        <Board>
          <div className="two lean">
            <Cell>
              <dl className="tools">
                {section.items.map(({ title, body }) => (
                  <div id={`${section.id}-${slugify(title)}`} key={title}>
                    <dt>{title}</dt>
                    <dd>{body}</dd>
                  </div>
                ))}
              </dl>
            </Cell>
            <Cell>
              <Plate name={section.plate} />
            </Cell>
          </div>
        </Board>
      </Section>
    ))}
    <Section id="keep-reading" tint={vertical.sections.length % 2 === 0} title="Keep reading">
      <dl className="points">
        {vertical.related.map(({ href, title, description }) => (
          <div key={title}>
            <dt>
              <a href={href}>{title}</a>
            </dt>
            <dd>{description}</dd>
          </div>
        ))}
      </dl>
    </Section>
    <NextStep />
  </StackPage>
);

export default VerticalPage;

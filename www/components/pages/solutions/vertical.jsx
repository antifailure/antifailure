import LINKS from '@/constants/links';
import { NextStep } from '@/components/home/stack/sections';
import { Board, Fit, Go, Section, StackPage, Top } from '@/components/stack/kit';

const VerticalPage = ({ vertical: { title, subtitle, top, section, related } }) => (
  <StackPage>
    <Top
      id="page-title"
      title={title}
      lead={subtitle}
      actions={
        <>
          <Go to={LINKS.requestDemo}>Book a demo</Go>
          <Go line to={LINKS.quickstart}>
            Get started
          </Go>
        </>
      }
    >
      <Board>
        <div className="two">
          {top.map((cell) => (
            <Fit first key={cell.title} {...cell} />
          ))}
        </div>
      </Board>
    </Top>
    <Section tint id={section.id} title={section.title} lead={section.lead}>
      <Board>
        {[section.cells.slice(0, 2), section.cells.slice(2)].map((row) => (
          <div className="two" key={row[0].title}>
            {row.map((cell) => (
              <Fit key={cell.title} {...cell} />
            ))}
          </div>
        ))}
      </Board>
    </Section>
    <Section id="keep-reading" title="Read more">
      <dl className="points">
        {related.map(({ href, title: name, description }) => (
          <div key={name}>
            <dt>
              <a href={href}>{name}</a>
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

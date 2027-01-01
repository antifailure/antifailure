import LINKS from '@/constants/links';
import { NextStep } from '@/components/home/stack/sections';
import { QUOTE, SPOKESPERSON } from '@/components/pages/case-studies/agentrail-facts';
import { Board, Cell, Fit, Go, Points, Section, StackPage, Top } from '@/components/stack/kit';
import Questions from '@/components/stack/questions';
import { FaqJsonLd } from '@/lib/jsonld';

import { QUESTIONS } from '@/components/pages/product/faq-items';

const [CAUGHT] = QUOTE.split(/(?<=\.)\s/);

const Hero = () => (
  <Top
    title="Try every change on a copy of your app first."
    lead="Antifailure copies your app, tries your change on the copy and tells you what broke. Your customers never see it."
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
        <Fit
          first
          title="It starts on GitHub."
          text="Share a code change there and the tests start by themselves. There is nothing to remember."
          shot="github"
          alt="A line of code changes. A second line leaves it and passes through a gate before it joins again."
        />
        <Fit
          first
          title="It ends with one answer."
          text="One comment on the same page: safe to ship, or what broke and how to see it again."
          shot="tried"
          alt="A change is tried on the copy of an app."
        />
      </div>
    </Board>
  </Top>
);

const Copy = () => (
  <Section
    id="architecture"
    title="The copy works like the real thing."
    lead="Your app, your database and your background jobs run together, built from the change you want to ship."
  >
    <Board>
      <div className="two">
        <Fit
          id="production-shape"
          title="Your real data, with fake names."
          text="Names, emails and card numbers are replaced. Then the copy is scanned, and one that fails the scan cannot be used."
          shot="database"
          alt="Data moving from one database into a copy of it, changing color on the way."
          more="How names are replaced"
          href="/docs/concepts/masking"
        />
        <Fit
          id="containment"
          title="Nothing gets out."
          text="Calls to other companies are blocked unless you allow them. No real card is charged. No real email is sent."
          shot="closed"
          alt="The copy of an app behind closed walls."
          more="How calls are blocked"
          href="/docs/concepts/egress"
        />
      </div>
    </Board>
    <Points
      items={[
        { title: 'A new copy each time', text: 'Two changes never share a copy, so one cannot spoil the other.' },
        { title: 'It stays with you', text: 'By default the copy runs on your own machines, and your data does not leave them.' },
        { title: 'It cleans up', text: 'The copy is deleted after the tests, with everything that was made for it.' },
      ]}
    />
  </Section>
);

const Tested = () => (
  <Section
    tint
    id="conditions"
    title="Then it gets used the way your customers use it."
    lead="Turn on the checks you need. They all run on the same copy."
  >
    <Board>
      <div className="two">
        <Fit
          id="agents"
          title="AI agents click around."
          text="Describe a task in one sentence. An agent does it in a real browser, and you get a video."
          shot="pages"
          more="How agents test"
          href={LINKS.agents}
        />
        <Fit
          title="A crowd shows up."
          text="We send the kind of traffic your real app gets and show you what slows down."
          shot="speed"
          more="How speed is tested"
          href={LINKS.load}
        />
      </div>
      <div className="two">
        <Fit
          id="rehearsal"
          title="Your database changes."
          text="Some changes make every customer wait while they run. You see which ones, and for how long."
          shot="data"
          more="How data changes are tested"
          href={LINKS.insights}
        />
        <Fit
          title="Your code gets checked."
          text="Your own tests run. We also look for leaked keys and for users who can see each other’s data."
          shot="code"
          more="What we look for"
          href={LINKS.securityChecks}
        />
      </div>
    </Board>
  </Section>
);

const Answer = () => (
  <Section
    id="verdicts"
    title="You always know where you stand."
    lead="Every change gets one of three answers. When a check could not finish, we say so. We never call it a pass."
  >
    <Board>
      <div className="three">
        <Cell tone="with" mode="Passed" title="Ship it." text="Your checks passed. You can see everything that was tried." />
        <Cell tone="stop" mode="Failed" title="Fix it first." text="Something broke. You see what, and the steps to make it happen again." />
        <Cell tone="open" mode="Not sure" title="Look again." text="A check could not finish. You see why, so you can run it again." />
      </div>
    </Board>
  </Section>
);

const Agent = () => (
  <Section
    tint
    id="mcp"
    title="Your coding agent can use it too."
    lead="It tests its own work and fixes what it broke, before it asks you to look."
  >
    <Board>
      <div className="two">
        <Fit
          title="Connect it once."
          text="Works with Claude Code, Cursor and Codex. After that, just ask: is this change safe to ship?"
          shot="machine"
          alt="Code changes go into a machine with the Antifailure logo. One is turned away with a cross, the others leave with a check mark."
          more="Connect your agent"
          href={LINKS.mcp}
        />
        <Fit
          title="You stay in charge."
          text="Your agent cannot bring back real names, open the network or make a test easier to pass."
          shot="agent"
          alt="An AI agent at a desk, writing code."
        />
      </div>
    </Board>
  </Section>
);

const Customer = () => (
  <section className="sec said" id="customer">
    <div className="pane face">
      <span>
        <img src={SPOKESPERSON.photo} width={720} height={720} alt={SPOKESPERSON.name} loading="lazy" />
      </span>
    </div>
    <div>
      <h2 className="kicker">What a customer says.</h2>
      <figure>
        <blockquote>“{CAUGHT}”</blockquote>
        <figcaption>
          {SPOKESPERSON.name}, {SPOKESPERSON.role}
        </figcaption>
      </figure>
      <div className="who">
        <p>
          Antifailure ran across about 7,000 Agentrail commits in four weeks. All four problems from the first run
          were fixed and released the same day. <a href={LINKS.agentrailCaseStudy}>Read the case study</a>
        </p>
      </div>
    </div>
  </section>
);

const ProductPage = () => (
  <StackPage>
    <Hero />
    <Copy />
    <Tested />
    <Answer />
    <Agent />
    <Customer />
    <Section tint className="ask-us" id="faq" title="Your questions, answered.">
      <FaqJsonLd path="/product" entries={QUESTIONS} />
      <Questions items={QUESTIONS} />
    </Section>
    <NextStep />
  </StackPage>
);

export default ProductPage;

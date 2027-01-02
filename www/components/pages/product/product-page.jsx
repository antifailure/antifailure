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
    lead="Antifailure tests your change on a separate copy of your app. The report shows what passed, what failed and what it could not check."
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
          title="Open a pull request."
          text="Once you set up Antifailure on GitHub, opening a pull request starts the tests."
          shot="github"
          alt="A line of code changes. A second line leaves it and passes through a gate before it joins again."
        />
        <Fit
          first
          title="Read the results on GitHub."
          text="A comment on the pull request shows what ran and how to repeat a failure."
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
    title="What runs on the copy?"
    lead="Your app, your database and your background jobs run together, built from the change you want to ship."
  >
    <Board>
      <div className="two">
        <Fit
          id="production-shape"
          title="Check the copy for personal details."
          text="Antifailure replaces data according to your rules, then checks a sample. Both the rules and the sample check can miss personal details."
          shot="database"
          alt="Data moving from one database into a copy of it, changing color on the way."
          more="How personal details are replaced"
          href="/docs/concepts/masking"
        />
        <Fit
          id="containment"
          title="Outside connections are blocked by default."
          text="Requests to outside services are blocked unless you allow them. Use test accounts for payments and email."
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
    title="What can you test?"
    lead="Turn on the checks you need. They all run on the same copy."
  >
    <Board>
      <div className="two">
        <Fit
          id="agents"
          title="Try a task in a browser."
          text="Describe a task, like adding a teammate. An AI agent tries it in a browser and records a video."
          shot="pages"
          more="How agents test"
          href={LINKS.agents}
        />
        <Fit
          title="Test busy periods."
          text="We send the kind of traffic your real app gets and show you what slows down."
          shot="speed"
          more="How speed is tested"
          href={LINKS.load}
        />
      </div>
      <div className="two">
        <Fit
          id="rehearsal"
          title="Check for database delays."
          text="Some changes make every customer wait while they run. You see which ones, and for how long."
          shot="data"
          more="How data changes are tested"
          href={LINKS.insights}
        />
        <Fit
          title="Run your tests and security checks."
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
    title="How to read the results."
    lead="A check that could not finish does not count as a pass."
  >
    <Board>
      <div className="three">
        <Cell tone="with" mode="Passed" title="Your checks passed." text="Review what the tests covered before you decide to release the change." />
        <Cell tone="stop" mode="Failed" title="Fix it first." text="Something broke. You see what, and the steps to make it happen again." />
        <Cell tone="open" mode="Not sure" title="Check why the test stopped." text="A check could not finish. You see why, so you can run it again." />
      </div>
    </Board>
  </Section>
);

const Agent = () => (
  <Section
    tint
    id="mcp"
    title="Your coding agent can use it too."
    lead="Ask your coding agent to test a change, read the results and try a fix."
  >
    <Board>
      <div className="two">
        <Fit
          title="Connect your coding agent."
          text="In Claude Code, Cursor or Codex, ask: Which checks failed on my change?"
          shot="machine"
          alt="Code changes go into a machine with the Antifailure logo. One is turned away with a cross, the others leave with a check mark."
          more="Connect your agent"
          href={LINKS.mcp}
        />
        <Fit
          title="Your rules still apply."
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

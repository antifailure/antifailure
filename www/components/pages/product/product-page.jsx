import LINKS from '@/constants/links';
import { NextStep } from '@/components/home/stack/sections';
import { QUOTE, SPOKESPERSON } from '@/components/pages/case-studies/agentrail-facts';
import { Board, Cell, Go, PauseMotion, Picture, Points, Section, Spec, StackPage, Top } from '@/components/stack/kit';
import Questions from '@/components/stack/questions';
import { FaqJsonLd } from '@/lib/jsonld';

import { QUESTIONS } from '@/components/pages/product/faq-items';

const [CAUGHT] = QUOTE.split(/(?<=\.)\s/);

const Hero = () => (
  <Top
    title="See how your change behaves before you deploy."
    lead="Antifailure makes a temporary copy of your app for each pull request. It runs your migrations, uses your app like a customer would, and tells you what broke before you merge."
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
      <div className="two lean">
        <Cell mode="Your pull request" title="Three changed files.">
          <Spec
            rows={[
              ['antifailure.yaml', '+4'],
              ['migrations/0042.sql', '+6 −1'],
              ['src/billing/checkout.ts', '+9 −3'],
            ]}
          />
          <p className="mode after">What gets tested</p>
          <Spec
            rows={[
              ['User flows', 'tried by agents'],
              ['Migrations', 'locks measured'],
              ['Network', 'blocked by default'],
              ['Cleanup', 'everything deleted'],
            ]}
          />
          <PauseMotion />
        </Cell>
        <Cell good mode="The twin" title="A copy of your app." text="Your services are built from the pull request. Your Postgres data is masked and checked.">
          <Picture name="copy" />
        </Cell>
      </div>
      <div className="line end">
        <b>One twin per pull request.</b>
        <span>It is deleted after the tests.</span>
      </div>
    </Board>
  </Top>
);

const Architecture = () => (
  <Section
    tint
    id="architecture"
    title="Every pull request gets a full test environment."
    lead="Antifailure builds it from your change, tests it, then deletes it. Your services, data and test traffic run together in one place, just for your change."
  >
    <Board>
      <ol className="steps">
        {['Read', 'Build', 'Copy data', 'Test', 'Report', 'Delete'].map((step) => (
          <li key={step}>{step}</li>
        ))}
      </ol>
      <div className="three">
        <Cell title="What goes in">
          <Spec
            rows={[
              ['Repository', 'your change and settings'],
              ['Your cloud', 'runs on your infrastructure'],
            ]}
          />
        </Cell>
        <Cell title="The twin">
          <Spec
            rows={[
              ['Your services', 'built from the change'],
              ['Postgres', 'your data, masked'],
              ['Workers', 'background jobs'],
              ['Traffic', 'realistic requests'],
              ['Outside calls', 'blocked unless you allow them'],
            ]}
          />
        </Cell>
        <Cell title="What comes out">
          <Spec
            rows={[
              ['Report', 'videos and steps'],
              ['Pull request check', 'pass or fail'],
              ['Cleanup log', 'everything the run created'],
            ]}
          />
        </Cell>
      </div>
    </Board>
    <Points
      items={[
        { title: 'Twin', text: 'A temporary copy of your app, separate from everything else.' },
        { title: 'Data', text: 'Your Postgres data, with personal details masked.' },
        { title: 'Safety', text: 'Outside calls are blocked, so tests do not charge cards or email customers.' },
      ]}
    />
  </Section>
);

const Migrations = () => (
  <Section
    id="rehearsal"
    title="Run your migrations on production-sized data."
    lead="A migration can be fast on an empty database and slow on a full one. See the locks, table rewrites and slower queries before your users do."
  >
    <Board>
      <div className="two">
        <Cell mode="Lock held" title="The table was locked for 27.4 seconds.">
          <div className="trace">
            <div>
              <p>
                <b>Migration</b>
                <span>ACCESS EXCLUSIVE on subscriptions</span>
              </p>
              <i className="time" style={{ '--t': 1 }} aria-hidden="true" />
            </div>
            <div>
              <p>
                <b>Your app</b>
                <span>query waiting</span>
              </p>
              <i className="waits" aria-hidden="true" />
              <p className="scale">
                <span>0 s</span>
                <span>27.4 s</span>
              </p>
            </div>
          </div>
        </Cell>
        <Cell mode="Plan changed" title="The events query stopped using its index.">
          <div className="plans">
            <div>
              <b>Index Scan</b>
              <span>before, on the base branch</span>
            </div>
            <div>
              <b>Seq Scan</b>
              <span>after the migration</span>
            </div>
          </div>
          <p className="small">Antifailure compares query plans before and after.</p>
        </Cell>
      </div>
      <div className="line end">
        <b>This is an example report.</b>
        <span>The values are samples.</span>
      </div>
    </Board>
    <Points
      items={[
        { title: 'Every statement is timed', text: 'You see which line of the migration is slow.' },
        {
          title: 'Every lock is measured',
          text: 'You see which tables were locked, for how long, and whether other queries had to wait.',
        },
        {
          title: 'Table rewrites are reported',
          text: 'Postgres itself reports when a statement rewrites a whole table.',
        },
      ]}
    />
  </Section>
);

const Conditions = () => (
  <Section tint id="conditions" title="Test your change with real data, a safe network, and people using the app.">
    <Board>
      <div className="two" id="production-shape">
        <Cell
          mode="Real data"
          title="Test with your real data, without the personal details."
          text="Antifailure replaces names, emails and card numbers, then scans the copy. A copy that fails the scan cannot be used."
        />
        <Cell>
          <Spec
            rows={[
              ['Production Postgres', 'read only'],
              ['Masking', 'replaces personal data'],
              ['Scanner', 'looks for leaks in a sample'],
              ['Masked copy', 'one database per pull request'],
            ]}
          />
          <p className="small">
            The same customer gets the same fake name in every table, so your joins still work.
          </p>
        </Cell>
      </div>
      <div className="two" id="containment">
        <Cell
          mode="Safe network"
          title="Outside calls are blocked by default."
          text="You choose which APIs to allow or mock, so a test does not charge a card or email a customer."
        >
          <Spec
            rows={[
              ['api.stripe.com', 'mock'],
              ['your email provider', 'capture'],
              ['object storage', 'emulate'],
              ['everything else', 'block'],
            ]}
          />
          <p className="small">Seven modes, one per host: block, allow, sandbox, capture, mock, emulate and synth.</p>
        </Cell>
        <Cell>
          <Picture name="out" />
        </Cell>
      </div>
      <div className="two" id="agents">
        <Cell
          mode="User flows"
          title="Describe a task in one sentence. An agent tries it in a real browser."
          text="You get a result, a video and the steps to repeat it."
        >
          <Spec
            rows={[
              ['Signs in with', 'password, magic link, one time code or TOTP'],
              ['Answers', 'pass, fail, flaky, blocked or unverified'],
            ]}
          />
        </Cell>
        <Cell>
          <Picture name="agent" />
        </Cell>
      </div>
    </Board>
    <Points
      items={[
        { title: 'Keep the odd cases', text: 'Your copy has the unusual records that test fixtures leave out.' },
        { title: 'One database per pull request', text: 'Two pull requests never share test data.' },
        {
          title: 'Data stays in your cloud',
          text: 'Database copies, secrets and recorded requests stay on your infrastructure by default.',
        },
      ]}
    />
  </Section>
);

const COMMANDS = [
  ['af init', 'reads your repo, writes antifailure.yaml'],
  ['af up', 'starts a twin'],
  ['af test', 'tests your change'],
  ['af down', 'deletes the twin'],
];

const Agents = () => (
  <Section id="mcp" title="Let your coding agent test its own changes." lead="It connects over MCP.">
    <Board>
      <div className="two">
        <pre className="shell">
          <code>
            {COMMANDS.map(([command, does]) => (
              <span className="cmd-row" key={command}>
                <b>$ {command}</b>
                {'\n'}
                <span>  # {does}</span>
                {'\n'}
              </span>
            ))}
            {'\n'}
            <b>$ claude mcp add antifailure -- af mcp</b>
          </code>
        </pre>
        <Cell>
          <dl className="tools">
            <div>
              <dt>
                <code>rehearse_migration_safety</code>
              </dt>
              <dd>
                Runs your migrations on a masked copy of your data. Reports slow statements, table rewrites and locks.
              </dd>
            </div>
            <div>
              <dt>
                <code>inspect_egress_firewall</code>
              </dt>
              <dd>Shows which outside hosts your app called, and which calls were blocked.</dd>
            </div>
            <div>
              <dt>Your rules stay in place</dt>
              <dd>Your agent cannot turn off masking, open the network or lower your pass criteria.</dd>
            </div>
          </dl>
        </Cell>
      </div>
    </Board>
  </Section>
);

const Verdicts = () => (
  <Section
    tint
    id="verdicts"
    title="Know what passed and what needs attention."
    lead="You get one comment on the pull request, kept up to date."
  >
    <Board>
      <div className="three">
        <Cell good mode="PASS" title="Ship" text="Your checks passed. The report lists what was tested." />
        <Cell mode="FAIL" title="Do not merge" text="Something broke. The report shows what, and how to repeat it." />
        <Cell
          mode="UNVERIFIED"
          title="We could not tell"
          text="A check could not finish. The report says why, so you can run it again."
        />
      </div>
      <div className="line end">
        <b>Then the twin is deleted.</b>
        <span>Antifailure logs everything it creates, so it can remove all of it.</span>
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
      <h2 className="kicker">Tested on a copy, before it shipped.</h2>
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
    <Architecture />
    <Migrations />
    <Conditions />
    <Agents />
    <Verdicts />
    <Customer />
    <Section tint className="ask-us" id="faq" title="Your questions, answered.">
      <FaqJsonLd path="/product" entries={QUESTIONS} />
      <Questions items={QUESTIONS} />
    </Section>
    <NextStep />
  </StackPage>
);

export default ProductPage;

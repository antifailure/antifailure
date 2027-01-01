import LINKS from '@/constants/links';
import { Board, Cell, Fit, Go, Section, StackPage, Top } from '@/components/stack/kit';

// SECURITY.md in plain words. Antifailure holds no certifications, so the page
// claims none.
//
// Every claim was checked against the repository when this page was written,
// and where SECURITY.md had drifted from it the page says what the repository
// does rather than what the file says:
// - npm audit covers nine lockfiles, not eight (sdk/typescript was added
//   later), so the page says "every lockfile" instead of a count.
// - tools/release/reproducible.sh runs in the nightly workflow, not on every
//   pull request.
// - .github/workflows/check.yml calls the repository's own action by its
//   moving v1 tag, so only third-party actions are all pinned to a commit.
// - the release workflow's tamper check appends one byte to checksums.txt.
// - the key-rotation runbook removes the old key, then re-verifies as its
//   last step.
// The Dependabot alert history, and the per-release file inventory read off
// GitHub on 2026-09-11, are left out: neither can be checked from the repo.

const REPORT_URL = `${LINKS.github}/security/advisories/new`;
const SECURITY_MD = `${LINKS.github}/blob/main/SECURITY.md`;
const INCIDENTS_URL = `${LINKS.github}/tree/main/docs/security/incidents`;

const Rows = ({ items }) => (
  <dl className="rows">
    {items.map(([title, body]) => (
      <div key={title}>
        <dt>{title}</dt>
        <dd>{body}</dd>
      </div>
    ))}
  </dl>
);

const INCLUDE = [
  ['Where it is', 'For example the command line tool, the rules for outside connections, the code that replaces personal details or our hosted service.'],
  [
    'Which version',
    <>
      Run <code>af version</code> to see it.
    </>,
  ],
  ['What an attacker could do', 'What they would be able to see, change or stop.'],
  ['How to make it happen', 'Ideally a failing test or a short script.'],
  ['Who knows', 'Tell us if it is already public.'],
];

const TARGETS = [
  ['72 hours', 'to tell you we have your report'],
  ['5 business days', 'to tell you how serious we think it is'],
  ['30 days', 'to fix a critical or high problem, or publish a way to stay safe until we do'],
  ['7 days', 'after the fix is out, we publish what happened'],
];

const PROMISES = [
  [
    'While it is open',
    'We write to you at least once a week and tell you before we publish. We credit you, unless you would rather we did not.',
  ],
  [
    'We are a small team',
    'Nobody is on call for reports. One sent on a Friday evening will most likely be read on Monday. Business days are Monday to Friday, London time.',
  ],
  [
    'Less serious problems',
    'We answer and assess them just as fast, but there is no deadline for the fix. We tell you which release should have it, and tell you if that changes.',
  ],
  [
    'If we miss a target',
    'Reply on the same report. If you hear nothing for a week, open a public issue that says only when you filed a private report and that you have had no reply. Leave the finding out of it.',
  ],
  [
    'If you want to publish',
    'Our default is 90 days from your first message, whether or not a fix is out. Tell us if you need it sooner and we will agree a date. If people are already being attacked, publish when you think it is right and let us know.',
  ],
  [
    'Legal protection for good faith reports',
    'We will not pursue or support legal action against anybody reporting in good faith under this policy, as long as you stay inside the scope below, stop at the point you have shown impact, and do not access, change or keep another person’s data. There is no bug bounty. We offer credit and a real answer.',
  ],
];

const SCOPE = [
  [
    'What counts',
    'The engine and command line tool, the rules for outside connections, the code that replaces personal details, the test runner, the hosted service, our container images, releases and installer, and the Terraform and Helm files in our repository.',
  ],
  [
    'What does not',
    'Findings that need a computer that is already taken over, or an attacker who already holds your cloud passwords. Flooding a copy you run yourself with traffic. Reports from a scanner that do not show any harm.',
  ],
  ['Which versions', 'The latest 1.x release gets security fixes. Releases before v1.0.0 get none.'],
];

const CONTROLS = [
  [
    'We look for leaked passwords and keys.',
    <p key="a">
      Every pull request and every push to <code>main</code> is scanned. The scan covers the current files. It does not
      cover old commits, or a branch with no pull request.
    </p>,
  ],
  [
    'Your AI keys are encrypted.',
    <>
      <p>
        Anthropic and OpenAI keys are encrypted with AES-256-GCM. The key that opens them is kept outside the database,
        so a stolen copy of the database cannot be used to read them. A key saved for one organization cannot be opened
        by another.
      </p>
      <p>
        That key can be changed while the service runs. We have not yet practiced this on our live service.
      </p>
    </>,
  ],
  [
    'Other people’s code cannot change without review.',
    <p key="a">
      Go packages are pinned by <code>go.sum</code>. GitHub Actions from other people are pinned to an exact commit.
    </p>,
  ],
  [
    'We check for known problems every day.',
    <>
      <p>
        Go and npm packages are checked on every pull request and every morning. If we accept a finding, we write down
        the reason and an end date in <code>.govulncheck.yaml</code> or <code>.npmaudit.yaml</code>. The build fails when
        the date passes.
      </p>
      <p>
        We cannot update Docker on your machine, so please keep it current. Antifailure needs version 19.03 or newer, and{' '}
        <code>af doctor</code> checks it.
      </p>
    </>,
  ],
  [
    'You can build our releases yourself.',
    <p key="a">
      Two builds of the same code give identical files. We test this every night. The{' '}
      <a href="/docs/security/releases">releases page</a> shows how to check it yourself.
    </p>,
  ],
  [
    'Every release is signed.',
    <p key="a">
      Releases are signed with cosign, and we check the signature before publishing. Each one lists the packages inside
      it, in <code>sbom.spdx.json</code>. Releases before v1.0.0 may not have these files.
    </p>,
  ],
];

const SecurityContent = () => (
  <StackPage>
    <Top
      title="Found a security problem? Tell us."
      lead="Antifailure handles a copy of your real data, so we take every report seriously. We would rather hear about a suspicion than miss a real problem."
      actions={
        <>
          <Go to={REPORT_URL}>Report it privately</Go>
          <Go line to={SECURITY_MD}>
            Full policy on GitHub
          </Go>
        </>
      }
    >
      <Board>
        <div className="two">
          <Fit
            first
            title="Use the private form."
            text="Only you and the people who maintain Antifailure can see it. Please do not open a public issue."
            shot="secLetter"
            alt="A closed letter beside a green padlock."
            more="Open the form"
            href={REPORT_URL}
          />
          <Fit
            first
            title="Please do not email it."
            text="No address here is watched for security reports, so the deadlines below would not apply."
            shot="secMail"
            alt="A mailbox marked with a cross. The letters lie on the ground."
          />
        </div>
      </Board>
    </Top>
    <Section tint id="commitments" title="What you can expect from us." lead="These are targets we hold ourselves to. We are a small team, so they are not a round-the-clock service.">
      <Board>
        <div className="four">
          {TARGETS.map(([time, what]) => (
            <Cell key={time} title={time} text={what} />
          ))}
        </div>
      </Board>
    </Section>
    <Section id="report" title="What to put in your report." lead="As much as you can. A short report is better than none.">
      <Rows items={INCLUDE} />
    </Section>
    <Section tint id="promises" title="What happens after you report a problem.">
      <Rows items={PROMISES} />
    </Section>
    <Section id="scope" title="What this covers.">
      <Rows items={SCOPE} />
    </Section>
    <Section
      tint
      id="controls"
      title="How we keep Antifailure safe."
      lead={
        <>
          You can check each of these in the <a href={LINKS.github}>source code</a>.
        </>
      }
    >
      <Rows items={CONTROLS} />
    </Section>
    <Section id="network-test" title="How we test blocked connections.">
      <Rows
        items={[
          [
            'We test internet access',
            'We run code inside a copy that tries to reach the internet. The test passes only if every attempt fails. The same code also runs on an open network, where it must succeed, so we know the attempts are real.',
          ],
          [
            'What we do not know yet',
            <>
              On Kubernetes, we have tested this on one single node k3s cluster with one network policy controller. We have
              not tested other network plugins or managed Kubernetes. Our tests also cannot rule out a one way message that
              never gets a reply. The details are in <code>docs/security/pentest-readiness.md</code>.
            </>,
          ],
          [
            'Past incidents',
            <>
              Each one gets its own file in <a href={INCIDENTS_URL}>a public folder</a>. If the folder has only a README,
              there have been none.
            </>,
          ],
        ]}
      />
    </Section>
  </StackPage>
);

export default SecurityContent;

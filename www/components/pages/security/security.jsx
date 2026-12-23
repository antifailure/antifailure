import Button from '@/components/shared/button';
import Container from '@/components/shared/container';
import LINKS from '@/constants/links';
import { cn } from '@/utils/cn';

import BugIcon from '@/components/pages/security/icons/bug.inline.svg';
import CircuitIcon from '@/components/pages/security/icons/circuit.inline.svg';
import CrosshairIcon from '@/components/pages/security/icons/crosshair.inline.svg';
import TodoIcon from '@/components/pages/security/icons/todo.inline.svg';
import WarningIcon from '@/components/pages/security/icons/warning.inline.svg';

// Antifailure's SECURITY.md, laid out on Neon's security page (src/app/security):
// hero, cards, a two column "Trust Center" block, and the uppercase ruled group
// titles of its features section. Antifailure holds no certifications, so the
// compliance and sub-processor sections have no counterpart here.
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

const h2Class =
  'font-title text-[44px] leading-[0.9] font-medium tracking-extra-tight text-[#0c0d0d] xl:text-4xl lg:text-[36px] md:text-[28px]';
const bodyClass =
  'leading-snug tracking-extra-tight text-pretty text-gray-new-30 lg:text-[15px] [&_a]:border-b [&_a]:border-gray-new-30/40 [&_a]:text-[#0c0d0d] [&_a]:transition-colors [&_a]:duration-200 hover:[&_a]:border-[#0c0d0d] [&_strong]:font-medium [&_strong]:text-[#0c0d0d]';

const Code = ({ children }) => (
  <code className="rounded-sm bg-gray-new-94 px-1 py-px font-mono text-[0.88em] wrap-anywhere text-[#0c0d0d]">
    {children}
  </code>
);

const Hero = () => (
  <section className="hero relative bg-white pt-40 safe-paddings xl:pt-[150px] lg:pt-12 md:pt-10">
    <Container className="relative z-10 flex flex-col items-center text-center" size="960">
      <h1 className="mx-auto font-title text-6xl leading-[0.9] font-medium tracking-extra-tight text-[#0c0d0d] xl:text-[56px] lg:text-5xl md:text-4xl">
        Security policy
      </h1>
      <p className="mx-auto mt-4 max-w-[714px] text-lg leading-snug tracking-extra-tight text-gray-new-30 xl:max-w-[772px] lg:mt-3.5 lg:max-w-[580px] lg:text-base sm:mt-3">
        Antifailure handles the most sensitive thing a team owns: a copy of production data. We
        treat every report seriously and we would rather hear about a suspicion than miss a real
        problem.
      </p>
      <div className="mt-8 flex flex-wrap items-center justify-center gap-3 lg:mt-7 sm:flex-col sm:self-stretch">
        <Button
          to={REPORT_URL}
          theme="white-filled"
          size="new"
          className="sm:h-11 sm:w-full"
          target="_blank"
          rel="noopener noreferrer"
        >
          Open a private vulnerability report
        </Button>
        <Button
          to={SECURITY_MD}
          theme="outlined-new"
          size="new"
          className="sm:h-11 sm:w-full"
          target="_blank"
          rel="noopener noreferrer"
        >
          SECURITY.md on GitHub
        </Button>
      </div>
    </Container>
  </section>
);

const INCLUDE = [
  {
    title: 'The component',
    description: 'Engine, network proxy, masking, test runner, hosted service, infrastructure.',
    icon: CircuitIcon,
  },
  { title: 'The version', description: <>From <Code>af version</Code>.</>, icon: TodoIcon },
  { title: 'What an attacker gains', icon: CrosshairIcon },
  { title: 'A reproduction', description: 'Ideally a failing test or a short script.', icon: BugIcon },
  { title: 'Whether the finding is already public', icon: WarningIcon },
];

const Reporting = () => (
  <section className="relative bg-white pt-40 safe-paddings xl:pt-[136px] lg:pt-[120px] md:pt-[104px]">
    <Container className="relative z-10" size="960">
      <div className="flex gap-[72px] lg:gap-9 md:flex-col md:gap-10">
        <div className="w-[400px] shrink-0 lg:w-[360px] md:w-full">
          <h2 className={h2Class}>Reporting a vulnerability</h2>
          <div className={cn('mt-5 flex flex-col gap-3', bodyClass)}>
            <p>
              Open a{' '}
              <a href={REPORT_URL} target="_blank" rel="noopener noreferrer">
                <strong>private vulnerability report</strong>
              </a>
              . Only you and the maintainers can see it. Please do not open a public issue for a security problem.
            </p>
            <p>
              Please do not send reports by email. No address here is watched for security reports,
              so the deadlines below would not apply.
            </p>
            
          </div>
        </div>
        <div className="mt-3 grow md:mt-0">
          <p className="text-lg leading-snug font-medium tracking-extra-tight text-[#0c0d0d] sm:text-base">
            Include, as far as you can:
          </p>
          <ul className="mt-6 grid grid-cols-1 gap-y-7 lg:mt-5 lg:gap-y-6">
            {INCLUDE.map(({ title, description, icon: Icon }) => (
              <li key={title}>
                <div className="flex items-start gap-2.5">
                  <Icon className="size-[22px] shrink-0 text-primary-2" aria-hidden />
                  <h3 className="text-lg leading-snug font-medium tracking-extra-tight text-[#0c0d0d] sm:text-base">
                    {title}
                  </h3>
                </div>
                {description && (
                  <p className="mt-1.5 pl-[32px] leading-snug tracking-extra-tight text-pretty text-gray-new-40 sm:text-[15px]">
                    {description}
                  </p>
                )}
              </li>
            ))}
          </ul>
        </div>
      </div>
    </Container>
  </section>
);

const Card = ({ title, children, className }) => (
  <div
    className={cn(
      'relative overflow-hidden rounded-xl border border-gray-new-90 bg-[#f7f7f5] p-6 lg:p-5 md:p-[18px]',
      className
    )}
  >
    <h3 className="text-[18px] leading-snug font-medium tracking-extra-tight text-[#0c0d0d] lg:text-base">
      {title}
    </h3>
    <div className="mt-2.5 leading-snug tracking-extra-tight text-pretty text-gray-new-30 lg:mt-2 lg:text-[15px] md:text-sm">
      {children}
    </div>
  </div>
);

const TARGETS = [
  ['Acknowledgement', '72 hours'],
  ['Initial assessment with a severity', '5 business days'],
  ['Fix or documented mitigation for critical and high findings', '30 days'],
  ['Public advisory after a fix ships', '7 days'],
];

const Commitments = () => (
  <section className="relative bg-white pt-40 safe-paddings xl:pt-[136px] lg:pt-[120px] md:pt-[104px]">
    <Container className="relative z-10" size="960">
      <h2 className={cn(h2Class, 'text-center')}>What we commit to</h2>
      <ul className="mt-11 grid grid-cols-4 gap-5 lg:mt-8 lg:grid-cols-2 lg:gap-4 md:mt-6 sm:grid-cols-1">
        {TARGETS.map(([stage, target]) => (
          <li
            key={stage}
            className="flex flex-col rounded-xl border border-gray-new-90 bg-[#f7f7f5] p-6 lg:p-5 md:p-[18px]"
          >
            <span className="font-title text-[32px] leading-none font-medium tracking-extra-tight text-[#0c0d0d] tabular-nums lg:text-[28px]">
              {target}
            </span>
            <span className="mt-auto pt-6 leading-snug tracking-extra-tight text-pretty text-gray-new-30 lg:text-[15px] sm:pt-4">
              {stage}
            </span>
          </li>
        ))}
      </ul>
      <div className={cn('mx-auto mt-10 flex max-w-[714px] flex-col gap-3 text-center lg:mt-8 sm:text-left', bodyClass)}>
        <p>
          We will keep you updated at least weekly while a report is open, credit you in the
          advisory unless you prefer otherwise, and tell you before we publish.
        </p>
        <p>
          We are a small team and nobody is on call for reports. A report sent on a Friday evening
          will most likely be read on Monday. Business days are Monday to Friday, London time.
        </p>
      </div>
      <div className="mt-11 grid grid-cols-2 gap-5 lg:mt-8 lg:gap-4 md:mt-6 sm:grid-cols-1">
        <Card title="Findings below high.">
          We acknowledge and assess them on the same schedule, but there is no deadline for the fix.
          We will tell you which release should have it, and tell you if that changes.
        </Card>
        <Card title="If we miss a target.">
          Reply on the same report. If you hear nothing for a week, open a public issue that says only
          when you filed a private report and that you have had no reply. Leave the finding out of it.
        </Card>
        <Card title="If you want to publish.">
          Our default is 90 days from your first message, whether or not a fix has shipped. Tell us if
          you need it sooner and we will agree a date. If people are already being attacked, publish
          when you think it is right and let us know.
        </Card>
        <Card title="Safe harbour.">
          We will not pursue or support legal action against anybody reporting in good faith under
          this policy, as long as you stay inside the scope below, stop at the point you have shown
          impact, and do not access, change or keep another person&rsquo;s data. There is no bug bounty. We offer credit and a real answer.
        </Card>
      </div>
    </Container>
  </section>
);

const Scope = () => (
  <section className="relative bg-white pt-40 safe-paddings xl:pt-[136px] lg:pt-[120px] md:pt-[104px]">
    <Container className="relative z-10" size="960">
      <div className="grid grid-cols-2 gap-16 lg:gap-9 md:grid-cols-1 md:gap-14">
        <div>
          <h2 className={h2Class}>Supported versions</h2>
          <div className={cn('mt-5 flex flex-col gap-3', bodyClass)}>
            <p>
              The latest 1.x release gets security fixes. Releases before v1.0.0 get none.
            </p>
          </div>
        </div>
        <div>
          <h2 className={h2Class}>Scope</h2>
          <div className={cn('mt-5 flex flex-col gap-3', bodyClass)}>
            <p>
              <strong>In scope:</strong> the engine and command line tool, the network proxy, masking, the test runner,
              the hosted service, our container images, releases and installer, and the Terraform
              and Helm files in this repository.
            </p>
            <p>
              <strong>Out of scope:</strong> findings that require a compromised workstation or an
              attacker who already holds the operator&rsquo;s cloud credentials, denial of service
              through sheer volume against a self-hosted instance the reporter controls, and
              reports generated by a scanner with no demonstrated impact.
            </p>
          </div>
        </div>
      </div>
    </Container>
  </section>
);

// Neon's features group title: uppercase, gray, with a hairline running out to the edge.
const GroupTitle = ({ children }) => (
  <div className="relative mb-8 w-full overflow-hidden lg:mb-6 sm:mb-[18px]">
    <h2
      className={cn(
        'w-fit text-lg leading-none text-gray-new-50 uppercase lg:text-[13px]',
        'after:pointer-events-none after:absolute after:top-1/2 after:ml-5 after:h-px after:w-full after:-translate-y-full after:bg-gray-new-90'
      )}
    >
      {children}
    </h2>
  </div>
);

const Row = ({ title, children }) => (
  <li className="grid grid-cols-[280px_1fr] gap-x-12 border-t border-gray-new-90 py-8 first:border-t-0 first:pt-0 lg:grid-cols-[220px_1fr] lg:gap-x-8 lg:py-7 md:grid-cols-1 md:gap-y-3 md:py-6">
    <h3 className="text-lg leading-snug font-medium tracking-extra-tight text-[#0c0d0d] sm:text-base">
      {title}
    </h3>
    <div className={cn('flex flex-col gap-3', bodyClass)}>{children}</div>
  </li>
);

const Controls = () => (
  <section className="relative bg-white pt-40 safe-paddings xl:pt-[136px] lg:pt-[120px] md:pt-[104px]">
    <Container className="relative z-10" size="960">
      <GroupTitle>Our own controls</GroupTitle>
      <p className="max-w-[714px] text-lg leading-snug tracking-extra-tight text-pretty text-gray-new-30 lg:text-base">
        This is what we do to keep Antifailure safe. You can check each one in the{' '}
        <a href={LINKS.github} target="_blank" rel="noopener noreferrer">
          <strong>source code</strong>
        </a>
        .
      </p>
      <ul className="mt-12 lg:mt-10 md:mt-8">
        <Row title="We scan for leaked passwords and keys.">
          <p>
            Every pull request and every push to <Code>main</Code> is scanned. The scan covers the
            current files. It does not cover old commits, or a branch with no pull request.
          </p>
        </Row>
        <Row title="Your AI provider keys are encrypted.">
          <p>
            Anthropic and OpenAI keys are encrypted with AES-256-GCM. The encryption key is kept
            outside the database, so a stolen database copy cannot be used to read them. A key saved
            for one organization cannot be opened by another.
          </p>
          <p>
            The encryption key can be changed while the service runs. We have not yet practiced this
            on our live service.
          </p>
        </Row>
        <Row title="Dependencies cannot change without review.">
          <p>
            Go packages are pinned by <Code>go.sum</Code>. GitHub Actions are pinned to an exact
            commit.
          </p>
        </Row>
        <Row title="We check for known vulnerabilities every day.">
          <p>
            Go and npm packages are checked on every pull request and every morning. If we accept a
            finding, we write down the reason and an end date in <Code>.govulncheck.yaml</Code> or{' '}
            <Code>.npmaudit.yaml</Code>. The build fails when the date passes.
          </p>
          <p>
            We cannot update Docker on your machine. Please keep Docker Engine current. Antifailure
            needs version 19.03 or newer, and <Code>af doctor</Code> checks it.
          </p>
        </Row>
        <Row title="You can rebuild our releases.">
          <p>
            Two builds of the same commit give identical files. We test this every night. The{' '}
            <a href="/docs/security/releases">
              <strong>releases page</strong>
            </a>{' '}
            shows how to check it yourself.
          </p>
        </Row>
        <Row title="Every release is signed and lists its contents.">
          <p>
            Releases are signed with cosign, and we check the signature before publishing. Each one
            includes a list of the packages inside it, in <Code>sbom.spdx.json</Code>. Releases
            before v1.0.0 may not have these files.
          </p>
        </Row>
      </ul>
    </Container>
  </section>
);

const Expectations = () => (
  <section className="relative bg-white pt-24 safe-paddings lg:pt-20 md:pt-16">
    <Container className="relative z-10" size="960">
      <GroupTitle>How we test the network block</GroupTitle>
      <div className={cn('flex max-w-[714px] flex-col gap-3', bodyClass)}>
        <p>
          We run code inside a test environment that tries to reach the internet. The test passes
          only if every attempt fails. The same code also runs on an open network, where it must
          succeed, so we know the attempts are real.
        </p>
        <p>
          <strong>Known limits on Kubernetes.</strong> We have tested this on one single node k3s
          cluster with one network policy controller. We have not tested other network plugins or
          managed Kubernetes. Our tests also cannot rule out a one way message that never gets a
          reply. The details are in <Code>docs/security/pentest-readiness.md</Code>.
        </p>
      </div>
    </Container>
  </section>
);

const Incidents = () => (
  <section className="relative bg-white pt-40 pb-40 safe-paddings xl:pt-[136px] xl:pb-[136px] lg:pt-[120px] lg:pb-[120px] md:pt-[104px] md:pb-[104px]">
    <Container className="relative z-10 flex flex-col items-center text-center" size="960">
      <h2 className={h2Class}>Incident history</h2>
      <p className="mx-auto mt-4 max-w-[714px] text-lg leading-snug tracking-extra-tight text-gray-new-30 lg:text-base">
        Recorded in{' '}
        <a
          className="border-b border-gray-new-30/40 text-[#0c0d0d] transition-colors duration-200 hover:border-[#0c0d0d]"
          href={`${LINKS.github}/tree/main/docs/security/incidents`}
          target="_blank"
          rel="noopener noreferrer"
        >
          <code className="font-mono text-[0.88em]">docs/security/incidents/</code>
        </a>
        . Each incident has its own file. If the folder has only a README, there have been none.
      </p>
      <div className="mt-8 flex justify-center lg:mt-7 sm:self-stretch">
        <Button
          to={REPORT_URL}
          theme="white-filled"
          size="new"
          className="sm:h-11 sm:w-full"
          target="_blank"
          rel="noopener noreferrer"
        >
          Open a private vulnerability report
        </Button>
      </div>
    </Container>
  </section>
);

const SecurityContent = () => (
  <div className="bg-white text-[#0c0d0d]">
    <Hero />
    <Reporting />
    <Commitments />
    <Scope />
    <Controls />
    <Expectations />
    <Incidents />
  </div>
);

export default SecurityContent;

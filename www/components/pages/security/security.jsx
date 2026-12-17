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
    description: 'Engine, sidecar proxy, masking, runner, control plane, infrastructure.',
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
              . It goes to the maintainers and is not a public issue. Please do not open a public
              issue for a security problem. Blank issues are disabled and the issue chooser offers
              a security link that points here instead of a form.
            </p>
            <p>
              There is no security mailbox, and that is stated rather than left to be discovered.
              The antifailure.dev domain does now accept mail, so this is a choice rather than a
              limitation: no address on it is monitored for security reports, nothing routes one to
              the maintainers, and a report sent to a person there would miss every commitment made
              below. The domain also authorises no sender from its root, <Code>v=spf1 -all</Code>{' '}
              with DMARC <Code>p=reject</Code>, so mail that claims to come from it is refused
              rather than merely suspected.
            </p>
            <p>
              A private vulnerability report is already confidential between you and the
              maintainers, so there is no key to exchange and nothing to encrypt.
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
          These are the numbers a small team can hold, and it is worth being exact about what that
          means. Nobody here is on call for these reports. The 72 hours is a working commitment and
          not a pager, so a report sent on a Friday evening is most likely read on Monday. Business
          days are Monday to Friday, London time.
        </p>
      </div>
      <div className="mt-11 grid grid-cols-2 gap-5 lg:mt-8 lg:gap-4 md:mt-6 sm:grid-cols-1">
        <Card title="Findings below high.">
          They get the same acknowledgement and the same assessment, and no fix deadline. We will
          tell you which release we expect to carry the fix, and tell you again if that changes.
        </Card>
        <Card title="If we miss a target.">
          Reply on the same thread and say so. If a week passes with no answer at all, open a public
          issue saying only that you filed a private report on a date and have had no reply. Do not
          put the finding in it. Silence is a failure of ours and you should not have to sit on a
          finding because of it.
        </Card>
        <Card title="If you want to publish.">
          Our default is 90 days from your first message, whether or not a fix has shipped, and we
          would rather agree a date with you than have one imposed. Tell us if you need it sooner.
          If a finding is already being exploited, publish whenever you judge is right and tell us
          you are doing it; none of the above outranks people being attacked.
        </Card>
        <Card title="Safe harbour.">
          We will not pursue or support legal action against anybody reporting in good faith under
          this policy, as long as you stay inside the scope below, stop at the point you have shown
          impact, and do not access, change or keep another person&rsquo;s data. There is no bug
          bounty. We can offer credit and a real answer, and it is worth saying that plainly rather
          than letting a reporter find out after the work.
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
              The latest minor release of the current major line receives security fixes. The
              current major line is 1.x, so that is the latest 1.x release. Releases before v1.0.0
              receive no fixes.
            </p>
          </div>
        </div>
        <div>
          <h2 className={h2Class}>Scope</h2>
          <div className={cn('mt-5 flex flex-col gap-3', bodyClass)}>
            <p>
              <strong>In scope:</strong> the engine and CLI, the sidecar proxy and policy engine,
              the masking and verification pipeline, the agent runner, the control plane, the
              published container images, the release artifacts and installer, and the Terraform
              and Helm assets in this repository.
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
        Each of these names something you can go and look at. A security policy that lists controls
        it does not have is worse than one that lists fewer, because it tells a researcher not to
        bother checking.
      </p>
      <ul className="mt-12 lg:mt-10 md:mt-8">
        <Row title="Credential scanning.">
          <p>
            Every pull request, and every push to <Code>main</Code>, runs <Code>tools/scanrepo</Code>{' '}
            over the working tree. It uses the engine&rsquo;s own live-credential detector, so the
            thing that refuses a secret at runtime and the thing that refuses one at review time
            cannot drift apart. Two limits, said rather than implied: it scans the tree and not the
            full history, and a push to a topic branch with no pull request open runs nothing,
            because there is no pre-push hook.
          </p>
        </Row>
        <Row title="A customer's provider key is sealed, and the key that seals it can be rotated.">
          <p>
            Anthropic and OpenAI keys are stored as ciphertext under AES-256-GCM, with the sealing
            key supplied by the environment and never written to Postgres, so a database dump on its
            own decrypts nothing. The associated data binds each ciphertext to the organization, the
            provider and the sealing key version it was sealed for, so a row copied between tenants
            does not open.
          </p>
          <p>
            The control plane holds a SET of sealing keys addressed by version rather than one, and{' '}
            <Code>af-control-plane-backup reseal</Code> moves every stored credential from an old
            key to a new one while the application serves. That is a gap this file used to carry:
            replacing the sealing secret made every stored key stop opening, permanently, and
            silently, because a value that will not decrypt looks exactly like one somebody altered.
            A row whose version is not held now raises a distinct error naming the missing version
            and no key material. The procedure is in{' '}
            <Code>docs/src/content/docs/self-hosting/rotating-secrets.md</Code> and it ends by
            removing the old key, which is what distinguishes a completed rotation from one that only
            appears complete. It has not been rehearsed against the live deployment.
          </p>
        </Row>
        <Row title="Dependency pinning.">
          <p>
            Go dependencies are pinned by <Code>go.sum</Code>. Every third-party GitHub Action the
            workflows use is pinned to a commit rather than a tag, because a tag is mutable and <Code>@v4</Code> is a promise the
            publisher can change after it was reviewed.
          </p>
        </Row>
        <Row title="Known vulnerabilities, Go.">
          <p>
            <Code>tools/vulncheck</Code> runs govulncheck on every pull request and again every
            morning, and holds the result to <Code>.govulncheck.yaml</Code>: anything reachable from
            our code must be matched by an entry saying why it cannot hurt us and when that judgement
            expires. An expired entry fails the build, and so does an entry that no longer matches a
            real finding. The file is short and it is meant to be read.
          </p>
        </Row>
        <Row title="What govulncheck does not answer.">
          <p>
            It asks whether a vulnerable symbol is reachable from our code. GitHub&rsquo;s Dependabot
            asks whether a vulnerable version is in the module graph at all. Those are different
            questions, and they can give different answers.
          </p>
        </Row>
        <Row title="Neither manifest requires github.com/docker/docker any more.">
          <p>
            Moby split its API client and its API types into modules of their own,{' '}
            <Code>github.com/moby/moby/client</Code> and <Code>github.com/moby/moby/api</Code>. The
            engine moved to them, and <Code>github.com/docker/docker</Code> left{' '}
            <Code>engine/go.mod</Code> and <Code>ee/engine/go.mod</Code> and their{' '}
            <Code>go.sum</Code> files, which is the path the Moby advisories against it matched.{' '}
            <Code>.govulncheck.yaml</Code> is empty as a result.
          </p>
        </Row>
        <Row title="That changed the module graph and not the daemon.">
          <p>
            Those advisories are bugs in <Code>dockerd</Code>, which whoever runs it installs and
            upgrades, and its version is not decided by our module graph. Keep Docker Engine
            current; nothing in this repository can do that for you. Moby&rsquo;s daemon package is
            not linked into this engine.
          </p>
          <p>
            The move has one consequence a user can see. The new client negotiates no lower than
            Docker API 1.40, which is Docker Engine 19.03, where the old one fell back as far as
            1.24. <Code>af doctor</Code> reads the daemon&rsquo;s API version and fails its Docker
            check below that floor, naming the version it found, so a daemon that old is told so
            before anything is created rather than partway through an environment.
          </p>
          <p>
            The call sites, and the one residual exposure worth naming, are written out in{' '}
            <Code>docs/security/pentest-readiness.md</Code>. The residual is real and the module
            move did not touch it.
          </p>
        </Row>
        <Row title="Known vulnerabilities, npm.">
          <p>
            <Code>tools/npmaudit</Code> runs <Code>npm audit</Code> over every lockfile in the
            repository, in the same workflow and on the same schedule, and holds the result to{' '}
            <Code>.npmaudit.yaml</Code> under the same three rules. It exists because govulncheck
            reads Go modules and stops there, and every <Code>npm ci</Code> in CI passes{' '}
            <Code>--no-audit</Code>, so the half of this repository that faces the internet had no
            advisory check at all. One caveat that is not true of the Go scanner: npm audit has no
            reachability analysis, so an entry in <Code>.npmaudit.yaml</Code> argues from how a
            package is used rather than from a call graph. Every lockfile is covered, including the
            runner&rsquo;s.
          </p>
          <p>
            Four workers audit independent lockfiles concurrently. Each npm process has five minutes
            and the scan has eleven minutes, leaving time for setup and diagnostics inside the
            fifteen minute CI job. Results print as they arrive, with the project and elapsed time. A
            deadline or registry refusal is an inconclusive scan that fails the gate, never a clean
            dependency tree. Queued projects that miss the overall deadline are named as not
            started. Policy decisions run only after every lockfile returns an audit report.
          </p>
        </Row>
        <Row title="Release artifacts.">
          <p>
            Built with <Code>-trimpath</Code> and CGO disabled from the tagged commit, by{' '}
            <Code>tools/release/build.sh</Code>, which is the one copy of the build that both the
            release workflow and <Code>just build-release</Code> call.
          </p>
        </Row>
        <Row title="Reproducible archives.">
          <p>
            Two builds of one commit produce the same release archive, byte for byte, and{' '}
            <Code>tools/release/reproducible.sh</Code> proves it every night by building twice in two
            directories with two caches. This used to compare the binary only. The
            binaries always matched and all four archives always differed, because <Code>tar</Code>{' '}
            takes each entry&rsquo;s timestamp from the filesystem and <Code>gzip</Code> writes
            another into its own header. <Code>tools/reltar</Code> writes the archive now. You can
            rebuild a release and compare hashes yourself, and the instructions are on the releases
            page.
          </p>
        </Row>
        <Row title="Bill of materials.">
          <p>
            Each release carries an SPDX document read out of the built binaries, so it describes
            what shipped rather than what was requested. <Code>tools/sbomcheck</Code> validates it
            against the SPDX 2.3 schema and then requires it to record the SHA256 of every binary in
            the release. That second half is not decoration: the document this pipeline produced
            before the check existed was valid SPDX listing one package, because the generator was
            pointed at a directory of archives it does not open.
          </p>
        </Row>
        <Row title="Signing, and checking the signature.">
          <p>
            <Code>checksums.txt</Code> and the bill of materials are both signed with cosign keyless
            signing. There is no signing key to steal: cosign proves to Sigstore that this workflow
            in this repository produced the files and the certificate expires immediately. The
            release workflow then verifies both signatures, and separately requires that a copy of{' '}
            <Code>checksums.txt</Code> with one byte appended is REJECTED. A release does not publish unless both happen.
            Verification instructions are in the release notes and on the releases page.
          </p>
        </Row>
        <Row title="Attribution.">
          <p>
            <Code>THIRD_PARTY_NOTICES.md</Code> is generated at release time from what is actually
            linked, not maintained by hand.
          </p>
        </Row>
      </ul>
    </Container>
  </section>
);

const Expectations = () => (
  <section className="relative bg-white pt-24 safe-paddings lg:pt-20 md:pt-16">
    <Container className="relative z-10" size="960">
      <p className="max-w-[714px] text-lg leading-snug font-medium tracking-extra-tight text-pretty text-[#0c0d0d] lg:text-base">
        Two things people reasonably expect, said plainly rather than left to be discovered.
      </p>
      <div className="mt-8 grid grid-cols-2 items-start gap-5 lg:mt-7 lg:gap-4 md:grid-cols-1">
        <div className="rounded-xl border border-gray-new-90 bg-[#f7f7f5] p-6 lg:p-5 md:p-[18px]">
          <div className={cn('flex flex-col gap-3', bodyClass)}>
            <p>
              Whether the SPDX bill of materials and the cosign signing above have run against a
              real release is a question you can settle yourself rather than take on trust: a
              release that carries <Code>checksums.txt.sigstore.json</Code> and{' '}
              <Code>sbom.spdx.json</Code> ran them, and a release that carries neither did not. It
              is a check you can repeat against any release.
            </p>
          </div>
        </div>
        <div className="rounded-xl border border-gray-new-90 bg-[#f7f7f5] p-6 lg:p-5 md:p-[18px]">
          <div className={cn('flex flex-col gap-3', bodyClass)}>
            <p>
              Two adversarial suites try to get out, and every attack in them asserts that it
              failed. <Code>engine/internal/runtime/local/containment_test.go</Code> runs against a
              real Docker daemon: an escape script from inside a live environment, with a control
              that must reach an allowed host through the sidecar in the same container, so a
              container that can reach nothing fails the suite rather than passing it; the
              identical script on a network built without containment, where it must get out,
              which is what shows the script attacks anything; a live credential over plain HTTP;
              the metadata endpoint under a default allow policy; and an inspection of every
              container for a path to the daemon or the host.{' '}
              <Code>engine/cmd/af-proxy/adversarial_test.go</Code> attacks the sidecar directly,
              with redirects, confusable hosts, a <Code>Host</Code> header choosing the port, a DNS
              tunnel, a name that resolves to the metadata address, and a TLS connection with no
              server name.
            </p>
            <p>
              Neither suite reaches the Kubernetes runtime, which has a gate of its own. A
              NetworkPolicy is programmed some time after the API server accepts a pod, and a run
              once caught a service reaching out inside that window. Each customer pod now starts
              with a trusted init container, built from the engine&rsquo;s own proxy image rather
              than the application&rsquo;s, that holds customer code until it has observed its own
              escape routes denied three times over. An isolated single node k3s run measured 37 of
              38 runtime conformance behaviours and the immediate startup proof with zero skipped;
              the behaviour added last came after that run. What that does not settle is in{' '}
              <Code>docs/security/pentest-readiness.md</Code>: one cluster and one policy
              controller, nothing about other CNIs or managed Kubernetes, and no response based
              probe can prove the absence of a one way packet to a receiver that never answers.
            </p>
          </div>
        </div>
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
        . One file per incident; a directory holding only its README means there has not been
        one.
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

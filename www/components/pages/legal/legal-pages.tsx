import { MeasurementSwitch } from "@/components/MeasurementSwitch";
import { ApplicationRemoval } from "@/components/pages/careers/application-removal";
import {
  Blank,
  CounselNotice,
  InternalLink,
  Ledger,
  Related,
  Spec,
  StaticPage,
  VariableList,
} from "@/components/pages/legal/legal-kit";
import { CONDITIONAL_PROCESSORS } from "@/lib/legal-facts";
import { BUSINESS_ADDRESS, CONTACT_EMAIL } from "@/lib/site";

/**
 * The four legal pages, in the redesign's static page template.
 *
 * Only the presentation changed when these moved here from
 * components/pages/company/Legal.tsx. Every sentence is the text those pages
 * published, word for word; the section kickers of the old layout ("Trust
 * boundary", "Scope") are gone with the layout, because the redesign's
 * document column has no eyebrow above a heading.
 */

const NOT_CLAIMED = [
  "Zero rollback. No deployment can ever fail.",
  "Perfect clones of every cloud topology.",
  "Open source as a substitute for compliance.",
  "A generally available production control plane.",
];

/**
 * The environment variables that switch one conditional processor on, as the
 * page reads them out loud.
 *
 * Typed into the prose by hand until legal-facts.ts lost its last importer and
 * tools/gatecheck said so. A published claim naming a variable, beside a list a
 * test holds to the code that reads it, is two copies of the same fact, and the
 * page was the copy nothing checked. Now there is one copy and the page renders
 * it, so renaming the variable moves the sentence with it.
 */
function switchedOnBy(vendor: string): string[] {
  return CONDITIONAL_PROCESSORS.find((p) => p.vendor === vendor)?.variables ?? [];
}

export function PrivacyPage() {
  return (
    <StaticPage
      path="/privacy"
      title="Privacy Notice"
      heading="Production data stays in the customer boundary."
      lead="The hosted control plane holds organizations, policy, aggregated reports, and plan limits. Raw snapshots, secrets, and captured request bodies stay in your cloud by default."
    >
      <h2>Two planes. Evidence can leave. Records of production should not.</h2>
      <Spec
        rows={[
          [
            "Control plane",
            "Organization metadata, account names and emails, GitHub identifiers, the users and identifiers your company directory sends if you connect one, session records including IP address and browser user agent, policy configuration, aggregated reports, historical comparisons, audit entries, and the plan that sets an organization's limits.",
          ],
          [
            "Your boundary",
            "Raw snapshots, secrets, captured request bodies until redacted, raw logs and traces, sanitization, provisioning, egress enforcement, and cleanup.",
          ],
          [
            "Careers applications",
            <>
              We keep your name, email, chosen role, introduction, any work link you share and your confirmation
              that you understand the pay terms. Only staff with permission to read applications can see them.
              We keep applications separate from customer data and out of analytics and mailing lists.
              The application record doesn’t include your IP address or browser details.
            </>,
          ],
          [
            "Deleting an application",
            <>
              We delete applications during the next cleanup after 180 days, even if nobody has read them.{" "}
              <ApplicationRemoval /> Copies in backups remain until those backups expire.
              If staff mark an application as reviewed or delete it, the log keeps the reference,
              who took each action and when, not your answers.
            </>,
          ],
          [
            "This site",
            "Contact and demo forms store the details you submit, the source page, and the submission time in the control plane database. Public requests cannot read stored leads. Website measurement is described separately below.",
          ],
        ]}
      />

      <h2>Sanitization happens where the data already lives.</h2>
      <Spec
        rows={[
          [
            "Customer-hosted data plane",
            "Masking, subsetting, and credential deletion execute inside your cloud.",
          ],
          [
            "Outbound-only agent",
            "Communication leaves the customer agent where possible, with short-lived credentials.",
          ],
          [
            "No snapshots in the host",
            "The hosted control plane is not a backup target for production-derived state.",
          ],
        ]}
      />

      <h2>Payments are handled by Stripe.</h2>
      <p>
        Checkout and the billing portal are hosted by Stripe. Card details entered there are sent
        directly to Stripe.
      </p>
      <p>
        Stripe billing is enabled for a deployment when{" "}
        <VariableList names={switchedOnBy("Stripe")} /> are configured. Stripe then processes
        payments and stores customer, subscription, and invoice records for that deployment.
        Billing is unavailable when Stripe is not configured.
      </p>

      <h2>Website analytics and your privacy controls.</h2>
      <p>
        Website measurement uses an internal page counter, PostHog for interaction analytics and
        session replay, and Agentrail to see how AI agents find and use Antifailure. PostHog&rsquo;s
        recorder loads through our endpoint, and Agentrail&rsquo;s code is served from this site
        rather than from theirs. The contact page also loads a Cal.com booking widget, which uses
        its own Sentry error reporting.
      </p>
      <p>
        Five things leave your browser for the counter: a page shape from a closed list, a channel
        from a closed list, a random identifier for one browsing session, a timestamp, and a
        campaign tag when you followed a link carrying one. The referrer and the URL are turned into
        those bounded values <em>in your browser</em>, so the address you came from is never put on
        the network at all.
      </p>
      <p>
        PostHog sees more, and this is the whole of it: the address and title of the page you are
        on including its query string, the page you arrived from, each route you move to, how far
        down each one you got before leaving it, the clicks and form submissions you make along with
        the tag, classes and visible label of what you clicked, your browser, operating system,
        device type, screen and window size, browser language and timezone, and a recording of the
        pages you visit. A recording holds their structure and styling, your cursor, your clicks and
        your scrolling. Not your raw browser identification string, which is stripped before
        anything is sent, and not your address.
      </p>
      <p>
        <strong>
          Typed form values are masked in session recordings before those recordings leave your
          browser.
        </strong>{" "}
        A recording shows masked fields rather than the values you entered. Submitting a form
        separately sends the details needed to process that request.
      </p>
      <p>
        Agentrail sees less than PostHog: the address of each page you load without its query
        string, the time, your browser identification string, and the method, path, status and
        duration of this site&rsquo;s requests to itself. Never what you type, click or scroll,
        never the content of the page, and never a recording. Agentrail keeps a keyed hash of your
        IP address and an approximate location rather than the address itself. Unlike the other
        two, it also records a browser that software is driving, because an AI agent using this site
        is what it is there to see.
      </p>
      <p>
        Agentrail sets one cookie, <code>agentrail_session</code>, holding a random identifier that
        ends after thirty minutes without a page load or a day after it began. It is the only cookie
        this site sets. The counter and PostHog set none, and their identifiers are scoped to the
        current browser tab.
      </p>
      <p>
        PostHog, Inc. receives and processes this website analytics data in the United States
        through PostHog Cloud US. Requests go through our endpoint at{" "}
        <code>app.antifailure.dev</code>, which forwards the analytics to PostHog without forwarding
        your IP address. Agentrail receives its events directly at <code>api.agentrail.co</code>.
      </p>
      <p>
        The hosted control plane reports to Agentrail too, when{" "}
        <VariableList names={switchedOnBy("Agentrail")} /> are configured, and only for signing in
        and for the hosted MCP endpoint: the path, status and browser identification string of
        those requests, a keyed hash of the account that signed in, and the name of each MCP tool
        called with the client that called it. Never a tool&rsquo;s arguments or results, never a
        request body, and never a request about your organization, repositories or environments.
      </p>
      <p>
        One claim is unaffected and it is a different claim: your production data never leaves your
        own boundary. That is about the engine and the runner, neither of which has an analytics
        client to leave with. This section is about a website you are reading.
      </p>
      <p>
        Global Privacy Control and Do Not Track are honoured by all three, without asking. The
        switch below is for everybody else, and it takes effect on the page you are reading rather
        than on the next one: anything PostHog captured and not yet sent is thrown away with it, and
        the recording ends. Agentrail stops too and its cookie is deleted, but it sends the page
        loads it already queued, which is at most the last few seconds. If you arrive with any of
        those already set, neither PostHog&rsquo;s code nor Agentrail&rsquo;s is fetched at all, so
        there is no recorder that read this page before something told it not to.
      </p>
      {/* The real switch, not a picture of one. It reads this browser's
          measurement state after mounting and changes it, which is the control
          the paragraph above promises. */}
      <MeasurementSwitch />

      <p className="mt-14!">
        Signing in creates a session record and grants membership of the organization the GitHub App
        was installed on. That record, the organization and its policy are what the control plane
        keeps. Everything this notice calls production data stays in your cloud.
      </p>

      <Related
        items={[
          {
            href: "/terms",
            title: "Terms of Use",
            description: "What the product is allowed to do to your database.",
          },
          {
            href: "/docs/security/data-boundary",
            title: "The data boundary",
            description: "Which plane holds what, and what can cross.",
          },
          {
            href: "/acceptable-use",
            title: "Acceptable Use",
            description: "The few things you may not point this at.",
          },
        ]}
      />
    </StaticPage>
  );
}

export function TermsPage() {
  return (
    <StaticPage
      path="/terms"
      title="Terms of Use"
      heading="A proving ground, not a guarantee."
      lead="The product reports whether a deployment is safe to ship under the conditions it could observe and reproduce. It does not mathematically guarantee that a deployment cannot fail."
    >
      <h2>Evidence, with its limits stated. You remain responsible for the permissions you grant.</h2>
      <Spec
        rows={[
          [
            "The promise",
            "Reproduce the highest-risk production conditions we can observe, measure how the proposed system behaves, and expose dangerous differences with concrete evidence.",
          ],
          [
            "Your cloud",
            "You remain responsible for the cloud permissions you grant the agent, the policies you approve, and the production systems those permissions can reach.",
          ],
          [
            "Accounts",
            "Anybody can create one. Signing in with GitHub creates an organization on the free plan, owned by that account, and installing the GitHub App creates or adopts one the same way. The free plan's limits are enforced against it: reaching one refuses the next creation and tears nothing down.",
          ],
          [
            "Paying",
            "Paid plans use Stripe-hosted checkout and its customer portal. Card details are entered directly with Stripe. Purchases are governed by the applicable written agreement; this draft page is not a paid-service agreement.",
          ],
          [
            "The enterprise edition",
            "The source under ee/ is public to read and audit. Running it in production requires a written agreement with Antifailure and a valid licence, which is arranged through the contact form. Its licence used to accept this page as that agreement; it no longer names it, because this page says it is not one.",
          ],
          ["Availability", "Nothing here is a service level commitment, and there is none."],
        ]}
      />

      <h2>What these terms do not say.</h2>
      <Ledger items={NOT_CLAIMED} />

      <h2>What the software is allowed to touch, and what decides that.</h2>
      <p>
        The honest version of a liability section starts here rather than at a cap, because what the
        software can reach is a fact about the code and a cap is a guess about a court. Each row
        below is a limit the engine enforces, not a promise it intends to keep.
      </p>
      <Spec
        rows={[
          [
            "Your production database",
            "Named by the variable in source_url_env and read, never written. The golden refresh reaches it only through pg_dump, and the subsetting path opens it inside a transaction Postgres has marked read only, so a connection string with more rights than it needs still cannot be written through.",
          ],
          [
            "Your cloud permissions",
            "You remain responsible for the credentials you give the agent and for everything those credentials can reach. Nothing here can narrow a permission you granted.",
          ],
          [
            "Containers and branches",
            "Teardown removes only resources carrying Antifailure's own labels, and refuses anything else by name. A database branch is created and destroyed through the provider's API under a reserved prefix.",
          ],
          [
            "Masking",
            "Runs on every golden. There is no setting that disables it, and a project with no rules file still gets the built-in set. A golden whose verification scan finds real data is never published, so it can never be branched.",
          ],
        ]}
      />
      <p>
        The limit worth stating next to that last row, because a reader would otherwise assume more
        than is true: the verification scan reads every column it can read as text, names in its
        report the ones it cannot and their types, and samples rows rather than reading every row. A
        column it cannot read, that no masking rule covers, and whose name says it holds a secret
        fails the scan rather than passing it. It is a check that a masking rule missed a column
        entirely, which is the failure it is built for. It is not a proof that no personal data
        survives anywhere in a schema, and it is not offered as one.
      </p>

      <h2>The software is provided as it is. A pass is evidence, not insurance.</h2>
      <p>
        To the extent the law allows, the software is provided without warranty of any kind, express
        or implied, including any implied warranty of merchantability, fitness for a particular
        purpose, or non infringement. A run reports what it could observe and reproduce under the
        conditions it created. It does not certify that a deployment is correct, and a passing report
        is not a representation that production will not fail.
      </p>
      <p>
        Some of that exclusion is unenforceable in some places, and against consumers it is
        unenforceable in most. Which parts survive where is a question for counsel and is marked as
        such below rather than asserted here.
      </p>

      <h2>Business details and applicable terms.</h2>
      <p>
        Business address: {BUSINESS_ADDRESS}. Contact:{" "}
        <a href={`mailto:${CONTACT_EMAIL}`}>{CONTACT_EMAIL}</a>.
      </p>
      <p>
        The contracting entity is <Blank>entity name</Blank>. The proposed governing law is
        Delaware. Venue and the liability cap remain subject to the applicable written agreement and
        legal review.
      </p>
      <Spec
        rows={[
          [
            "Excluded, intended",
            "Indirect, incidental, special and consequential loss, and loss of profit, revenue, goodwill or data, to the extent the law allows.",
          ],
          [
            "Capped, intended",
            "Everything else, at a figure tied to what was paid over a stated period. Both the figure and the period are unset.",
          ],
          [
            "Never excluded",
            "Death or personal injury caused by negligence, fraud and fraudulent misrepresentation, and anything else a governing law refuses to let a contract exclude. This carve out is not a courtesy and cannot be drafted away.",
          ],
          [
            "Not addressed here",
            "Whether any of the above is enforceable against a given customer in a given place, which depends on the jurisdiction, on whether the customer is a business or a consumer, and on whether the harm was caused by our own negligence.",
          ],
        ]}
      />

      <CounselNotice>
        This page states product limits so that nobody signing up is sold a zero-failure guarantee.
        It is not a substitute for a counsel-reviewed agreement, and it is not an order form.
      </CounselNotice>
      <p>
        When a hosted control plane is generally available, these pages will be replaced with dated
        legal documents that name a contracting entity and a governing law. The{" "}
        <InternalLink href="/acceptable-use">acceptable use policy</InternalLink> and the{" "}
        <InternalLink href="/developer-policy">developer policy</InternalLink> are drafted already,
        because both describe what the software does rather than what a company has decided. Until
        then, treat every safety report as evidence about the conditions the run actually reproduced,
        a pass or a fail, not as insurance.
      </p>

      <Related
        items={[
          {
            href: "/acceptable-use",
            title: "Acceptable use",
            description: "What the product may not be pointed at.",
          },
          {
            href: "/developer-policy",
            title: "Developer policy",
            description: "The API, the MCP surface, and the tokens that reach them.",
          },
        ]}
      />
    </StaticPage>
  );
}

/**
 * The two lists this page is built from.
 *
 * Kept as data rather than prose because an acceptable use policy is read by
 * somebody checking whether one specific thing is allowed, and a paragraph is
 * the wrong shape for that. The first list is what the product may not be
 * pointed at. The second is the half most acceptable use policies leave out:
 * what we will not do to a customer, which is the only part of the document
 * that costs us anything to write.
 */
const NOT_PERMITTED = [
  "Pointing the agent at a system you are not authorised to test. The product exists to exercise an application until it breaks, and doing that to somebody else's is an attack however it is labelled.",
  "Naming a production database in source_url_env that you do not have the right to copy, including one holding another company's data under a contract that does not allow it.",
  "Using a golden as a way to move production data somewhere it is not allowed to go. A masked copy is still derived from the original, and masking is a reduction of risk rather than a change of jurisdiction.",
  "Running the load generator against a third party you do not control. Containment holds inside the environment; a host you allow through it is a host you are sending real traffic to.",
  "Feeding the product data you are prohibited from processing, including special category personal data, payment card data, and anything under an export control you have not cleared.",
  "Reselling access, or running the hosted control plane as a service for others, without a written agreement that says you may.",
];

const WE_WILL_NOT = [
  "Read your production database. The engine reaches a source only through pg_dump and a read only transaction, and no part of the hosted control plane holds a source connection string.",
  "Use your data to train a model. Nothing in this product sends customer data to a model provider for training, and there is no path that would.",
  "Take a snapshot of production into the hosted control plane. It is not a backup target, and the trust boundary is drawn so that it cannot become one.",
  "Enforce this policy by reading your environments. Enforcement is a conversation, because the alternative is a surveillance capability nobody asked for.",
];

export function AcceptableUsePage() {
  return (
    <StaticPage
      path="/acceptable-use"
      title="Acceptable Use"
      heading="It rehearses failure. Point it only at systems you are allowed to break."
      lead="A short policy, because a long one is a policy nobody reads before doing the thing it prohibits. The product's whole purpose is to drive an application into its worst conditions, which makes where you aim it the only question that matters."
    >
      <h2>What the product may not be pointed at.</h2>
      <Ledger items={NOT_PERMITTED} />

      <h2>What we will not do, which is the half worth writing down.</h2>
      <Ledger items={WE_WILL_NOT} />

      <h2>What happens if this is broken.</h2>
      <Spec
        rows={[
          [
            "How we would find out",
            "A report, a bill, or a provider telling us. There is no monitoring of what an environment contains, and building one to enforce this policy would cost more privacy than the policy protects.",
          ],
          [
            "What we would do",
            "Ask first. An organization can be suspended, which stops new work and leaves the data in place, and that mechanism exists in the control plane today.",
          ],
          [
            "Immediate suspension",
            "Reserved for an active attack on somebody else, or a legal demand we have to act on. Everything else gets a conversation before anything stops.",
          ],
          [
            "Appeal",
            "Write to the contact on this site. There is no formal appeal process yet and pretending otherwise would be worse than saying so.",
          ],
        ]}
      />

      <CounselNotice>
        No lawyer has read this. It describes what the software does and what we intend, and it has
        not been checked for whether it is enforceable or complete. It must be reviewed before the
        product takes money.
      </CounselNotice>

      <Related
        items={[
          { href: "/terms", title: "Terms of Use", description: "Scope, warranty, and liability." },
          {
            href: "/developer-policy",
            title: "Developer policy",
            description: "The API, the MCP surface, and the tokens that reach them.",
          },
          {
            href: "/privacy",
            title: "Privacy Notice",
            description: "What we collect and never take.",
          },
        ]}
      />
    </StaticPage>
  );
}

const MAY_BUILD = [
  "Build whatever you like against the API for your own organization, including things we did not anticipate. That is what an API is.",
  "Automate the CLI in your own pipelines. The exit codes and the report format are the contract, and the report is versioned so that a parser does not break silently.",
  "Do not use the API to work around a limit on your plan, including by spreading one workload across organizations.",
  "Do not present output from this product as a certification, an audit, or a guarantee of correctness to a third party. It is evidence about one run under conditions that run created.",
  "Interfaces marked internal or undocumented may change without notice. The documented API and the report schema will not change incompatibly without a version.",
];

export function DeveloperPolicyPage() {
  return (
    <StaticPage
      path="/developer-policy"
      title="Developer Policy"
      heading="Two programmable interfaces, and what each one is allowed to do."
      lead="The control plane has an HTTP API, and the engine serves its tools to a model over the Model Context Protocol. They have different threat models, so they get different rules rather than one paragraph covering both."
    >
      <h2>Tokens, limits, and what a token can reach.</h2>
      <Spec
        rows={[
          [
            "Authentication",
            "A token belongs to one organization and carries a role. Nothing in the API is reachable without one, and a token is stored as a hash, so a leaked database does not yield a working credential.",
          ],
          [
            "Rate limits",
            "Every public endpoint has one, declared in a single registry that the middleware reads. An endpoint added without a limit is a build failure rather than an endpoint with no limit, which is the usual way this goes wrong.",
          ],
          [
            "Scope",
            "A token reaches its own organization and no other. This is enforced by row level policy in the database rather than only by a check in the application.",
          ],
          [
            "If a token leaks",
            "Revoke it. Revocation is immediate for the API. A token already inside a running engine keeps working until that run finishes, and this is stated because the opposite would be assumed.",
          ],
        ]}
      />

      <h2>A model driving the engine is still you, for every purpose in these terms.</h2>
      <p>
        The engine can serve its tools to a model over the Model Context Protocol, which means a
        model can create environments, run workloads and tear them down. The rule that follows is
        the one worth stating plainly: an action a model takes through your engine is your action.
        The acceptable use policy applies to it unchanged, and a model misreading an instruction is
        not a defence any more than a script with a bug would be.
      </p>
      <p>
        The MCP server runs on your machine and speaks over a local transport rather than a network
        port. It has whatever access your shell has. Granting a model that surface is a decision
        with the same weight as giving it your terminal, and it should be made the same way.
      </p>

      <h2>What you may do with the interfaces.</h2>
      <Ledger items={MAY_BUILD} />

      <CounselNotice>
        No lawyer has read this. It is drafted from the code, so it is accurate about what the
        interfaces do and silent on whether it is enforceable. It must be reviewed before the
        product takes money.
      </CounselNotice>

      <Related
        items={[
          { href: "/terms", title: "Terms of Use", description: "Scope, warranty, and liability." },
          {
            href: "/acceptable-use",
            title: "Acceptable use",
            description: "What the product may not be pointed at.",
          },
        ]}
      />
    </StaticPage>
  );
}

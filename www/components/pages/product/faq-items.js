/*
 * Every answer here is a claim this repository already makes somewhere else:
 * the trust boundary from the privacy notice, the seven egress modes and the
 * five verdicts from the README, the provider list from "Where it runs", and
 * the licence split from the licence section. Nothing is invented for the
 * page, because an answer engine quoting a page is quoting it as fact.
 *
 * Phrased the way the questions are actually asked, and each answer is
 * self-contained so it survives being lifted out of the page on its own. The
 * FAQPage markup is rendered from this same array, so the structured data can
 * never describe an answer a reader cannot see.
 */
export const QUESTIONS = [
  {
    question: 'Does production data leave my infrastructure?',
    answer:
      'No, not by default. Database copies, secrets and recorded requests stay in your cloud. Our hosted service stores your organization, settings, report summaries and billing.',
  },
  {
    question: 'How do I know the masking actually worked?',
    answer:
      'Antifailure scans a sample of rows after masking. It looks for emails, card numbers, phone numbers and keys, and saves a signed report of what it checked. A copy that fails the scan cannot be used.',
  },
  {
    question: 'What stops a test run from emailing real customers or charging a real card?',
    answer:
      'All outside calls go through a gateway, and it blocks every host you have not listed. For the ones you list, you can use a mock, a test account or a local emulator. Emails can be caught so you can read them.',
  },
  {
    question: 'Can a run complete with no network access at all?',
    answer:
      'Yes. For example, the offline Stripe mock covers checkout, subscriptions, renewals, cancellations and signed webhooks.',
  },
  {
    question: 'What happens when a check fails because the tooling broke, not my code?',
    answer:
      'The report says so. It separates bugs in your app from checks that were flaky or could not finish, and gives the reason.',
  },
  {
    question: 'Which databases and platforms does it support?',
    answer:
      'It supports Postgres, including Docker, Neon, Supabase, RDS, Aurora, Cloud SQL and Azure. It runs on your laptop with Docker, in GitHub Actions, or on your own Kubernetes.',
  },
  {
    question: 'Is it open source?',
    answer:
      'Yes, under the MIT license. The ee/ directory is the exception. It holds the enterprise features and has its own license.',
  },
  {
    question: 'Is it production ready?',
    answer:
      'The settings file, commands and error codes are stable in version 1. Some database providers have only been tested on a simulated service. Our docs list which ones.',
  },
];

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
    question: 'Does my customers’ data leave my company?',
    answer:
      'No, not by default. The copies of your database, your passwords and keys, and recorded traffic stay on your own machines. Our hosted service stores your organization, settings, report summaries and billing.',
  },
  {
    question: 'Can personal details remain in the copy?',
    answer:
      'Yes. Replacement rules and sample checks can miss personal details. For example, a name in a category column can look like a label. Add a rule for that column. Antifailure blocks use of a copy that fails the scan, but a passing scan does not prove every row is safe.',
  },
  {
    question: 'Could a test email a real customer or charge a real card?',
    answer:
      'Only if you allow requests to reach a live service. Use a test account for payments. Choose which messages to save in the test inbox instead of sending them. Blocking a request alone doesn’t save its contents.',
  },
  {
    question: 'Does it work without internet access?',
    answer:
      'Yes. For example, the built-in stand-in for Stripe works offline. It covers checkout, subscriptions, renewals, cancellations and signed webhooks.',
  },
  {
    question: 'What if the test broke, and not my code?',
    answer:
      'The report says so. It separates bugs in your app from checks that were unreliable or could not finish, and gives the reason.',
  },
  {
    question: 'Which databases does it work with, and where does it run?',
    answer:
      'It supports Postgres, including Docker, Neon, Supabase, RDS, Aurora, Cloud SQL and Azure. It runs on your laptop with Docker, in GitHub Actions, or on your own Kubernetes.',
  },
  {
    question: 'Is it open source?',
    answer:
      'Yes, under the MIT license. The ee/ directory is the exception. It holds the enterprise features and has its own license.',
  },
  {
    question: 'Is it ready for real use?',
    answer:
      'The settings file, commands and error codes are stable in version 1. Some database providers have only been tested on a simulated service. Our docs list which ones.',
  },
];

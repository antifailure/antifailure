import type { Post } from "@/lib/blog";

export const EGRESS_MODES: Post = {
  slug: "five-answers-to-an-outbound-call",
  title: "What a test should do when your app calls another company",
  dek: "Apps send emails and charge cards through other companies. Here is how to test that without reaching a real customer.",
  summary: "The seven ways Antifailure can answer when your app calls an outside service, and when to use each one.",
  published: "2026-08-27",
  updated: "2026-12-27",
  tags: ["Testing", "Outside services"],
  body: (
    <>
      <p>Your app does not work alone. It asks one company to send an email and another to charge a card. It still does that while you test it.</p>
      <p>So you have to decide what each of those calls should do in a test. In Antifailure you set this for each service. One run can catch the emails, use a stand-in for payments and block everything else.</p>
      <h2>Seven ways to answer a call</h2>
      <ul>
        <li><strong>Block.</strong> The call is stopped and written down. This happens to every service you did not list.</li>
        <li><strong>Allow.</strong> The call goes through, up to a limit you set.</li>
        <li><strong>Sandbox.</strong> The call uses a test account. If Antifailure finds a live key in it, the call is stopped.</li>
        <li><strong>Capture.</strong> Emails and texts land in a test inbox. An AI agent can open the sign-in link in one and carry on.</li>
        <li><strong>Mock.</strong> A stand-in gives the answer you chose. The one for Stripe comes with Antifailure.</li>
        <li><strong>Emulate.</strong> The call goes to a copy of the service that runs next to your app, such as LocalStack.</li>
        <li><strong>Synth.</strong> An AI model makes up an answer. Checks that rely on it are marked as not proven.</li>
      </ul>
      <h2>Payments need a stand-in with a memory</h2>
      <p>One fixed answer is enough to test one call. A subscription needs more. After a customer cancels, the next call has to say that the plan is cancelled.</p>
      <p>The Stripe stand-in remembers. It handles checkout, subscriptions, renewals and cancellations, and it sends your app the same kind of signed messages that Stripe does.</p>
      <h2>One way out</h2>
      <p>The copy of your app has one way out, and Antifailure stands in it. A part of your app that ignores the usual network settings cannot go around it.</p>
      <p>When you start using a new service, its calls are blocked until you list it. A blocked call is written down. It does not always mean that the test failed.</p>
      <h2>See what happened</h2>
      <p>After a run, you can read which calls were allowed, caught, answered by a stand-in or stopped. A call that tries to go around the way out is stopped too, but it does not show up in this list.</p>
      <p><a href="/docs/concepts/egress">Read how to set this up</a>.</p>
    </>
  ),
};

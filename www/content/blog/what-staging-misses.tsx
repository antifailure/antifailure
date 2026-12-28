import type { Post } from "@/lib/blog";

export const MIGRATION_LOCKS: Post = {
  slug: "what-staging-misses-about-migrations",
  title: "Why a quick database change can freeze your app",
  dek: "A change can take a moment on a small test database and block a big one for much longer. Try it on data the size of yours first.",
  summary: "Why the same Postgres change is quick on a small database and slow on a big one, and how to find out before you ship it.",
  published: "2026-08-29",
  updated: "2026-12-27",
  tags: ["Postgres", "Testing"],
  body: (
    <>
      <p>Some database changes are one line long. They pass every test, and then your app stops answering when you ship them. Often the difference is how much data you have.</p>
      <p>Postgres, a popular database, sometimes has to copy a whole table to make a change. While it does that, nobody can read the table or write to it. This is called a lock. With five orders, it is over before you notice. With millions, your customers wait.</p>

      <h2>What to ask about a change</h2>
      <p>First, does it need a lock that makes people wait? A tool can often tell from the text of the change.</p>
      <p>Then, how long does the lock last? The text cannot tell you that. It depends on your data, your machine and what else is running.</p>

      <h2>How to try it first</h2>
      <ul>
        <li><strong>Use enough rows.</strong> Copying a big table takes much longer than copying a small one.</li>
        <li><strong>Use data like yours.</strong> A few very big accounts or many empty fields can change how Postgres does the work.</li>
        <li><strong>Remember the traffic.</strong> On your live app, other work can make the change wait, or wait for it. A quiet copy does not show that.</li>
        <li><strong>Remember the machine.</strong> A faster or slower computer gives a different time. Your result is a guide for your live app, and it can be off.</li>
      </ul>

      <h2>What Antifailure does</h2>
      <p>Antifailure runs your change on a throwaway copy of your database with made-up names. It measures how long each step takes, which tables were locked, and for at least how long. It shows whether anything had to wait, which tables were copied whole, and which database questions may now take longer. It also suggests safer ways to make the change.</p>
      <p>We recorded one run on our demo shop. The change made the <code>total_cents</code> column of the orders table bigger. The table was locked for at least 9.5 seconds. Your own database will give a different number.</p>

      <h2>A safer way to change a column</h2>
      <p>Do it in small steps. Add a new column. Fill it a few rows at a time. Switch your app to it. Remove the old column last, when nothing uses it any more.</p>
      <p>Try the steps on a copy too, and check that the last version of your app still works with the changed database. Going back to old code does not bring back data that you deleted.</p>

      <p><a href="/docs/concepts/insights">Read how to test your database changes</a>.</p>
    </>
  ),
};

import type { Post } from "@/lib/blog";

export const MASKING_ATTESTATION: Post = {
  slug: "proving-the-masking-worked",
  title: "Replaced the names in your data? Check it again",
  dek: "Real names and emails hide in places you forget. So look at the copy again after you replace them, before a test uses it.",
  summary: "Where personal details hide in a database, how Antifailure replaces them, and how it checks the result.",
  published: "2026-08-28",
  updated: "2026-12-27",
  tags: ["Postgres", "Privacy"],
  body: (
    <>
      <p>You replace the email address in your customer table. The same address may still be on an invoice, in an old support note or in a message from another company.</p>
      <p>So there are two jobs. Replace the personal details, then look at the result. Antifailure does both on your own machines.</p>
      <h2>Where personal details hide</h2>
      <ul>
        <li><strong>Copies.</strong> An invoice may keep the address from the day of the sale.</li>
        <li><strong>Saved answers.</strong> What other companies sent to your app can hold details deep inside.</li>
        <li><strong>Notes.</strong> People type phone numbers, addresses and keys into free text.</li>
        <li><strong>History.</strong> Old records can keep a value that was changed everywhere else.</li>
        <li><strong>New columns.</strong> Your app grows, and your data rules may not cover the new parts yet.</li>
      </ul>
      <h2>The same person gets the same fake name</h2>
      <p>If one customer gets two different fake emails, your app cannot match the customer to their orders. The test then breaks for the wrong reason.</p>
      <p>Antifailure gives the same value the same replacement in every table, each time you refresh the copy. It works in small steps, so it can carry on if something stops it.</p>
      <h2>Then look again</h2>
      <p>After that, a scan looks at every table and column for things that look like emails, card numbers, phone numbers or keys. It reads up to 2,000 rows of each column unless you change that.</p>
      <p>That number matters. The scan can find a column you forgot. It reads a sample, so it is no proof about every single row. The signed report says how many rows were read and what was found.</p>
      <h2>A copy that fails is not used</h2>
      <p>A copy that passes the scan is called a safe database copy, and your tests start from it. If the scan finds something, no test can use the copy until you fix your data rules.</p>
      <p>Keep the report with your test results. It helps your team decide whether the data is ready.</p>
      <p><a href="/docs/concepts/masking">See how names are replaced</a> or read <a href="/docs/security/data-boundary">where your data goes</a>.</p>
    </>
  ),
};

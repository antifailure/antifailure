/* What the drawings and the SQL box quote from one recorded run on the demo
   orders app. Every value is on screen in public/home/antifailure-demo.mp4. */
export const RUN = {
  sql: "ALTER TABLE orders ALTER COLUMN total_cents TYPE bigint;",
  // table or index, and how long the lock on it was seen to be held, in seconds
  locks: [
    ["orders", 9.5],
    ["orders_pkey", 4.8],
    ["orders_customer_id_idx", 1.8],
  ],
  // the demo app's own made-up customers, and what masking turned them into
  production: [["Samuel Iyer"], ["Sofia Petrova"], ["Daniel Novak"], ["Hana Dubois"], ["Owen Rossi"]],
  twin: [["Wade Osgood"], ["Piet Carrowmore"], ["Dane Mardale"], ["Xena Stanmore"], ["Mira Osgood"]],
};

export const INSTALL = "curl -fsSL https://antifailure.dev/install.sh | sh";

export const AGENT_PROMPT =
  "Set up Antifailure in this repository. Install it with `curl -fsSL https://antifailure.dev/install.sh | sh`, then run `af start` and do the one step it names until `af test` passes. Connect its MCP server with `claude mcp add antifailure -- af mcp`. Then test the migrations on this branch and tell me what they lock, for how long, and what failed. Docs: https://antifailure.dev/docs";

// A copied command is no use on a phone, so the box can also mail it to its reader.
export const MAILTO = `mailto:?subject=${encodeURIComponent("Install Antifailure")}&body=${encodeURIComponent(
  `Install Antifailure on macOS or Linux:\n${INSTALL}\n\nRead the script first: https://antifailure.dev/install.sh\nQuickstart: https://antifailure.dev/docs/getting-started/quickstart`,
)}`;

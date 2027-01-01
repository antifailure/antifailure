/**
 * Every schema change that a page under /answers/postgres reports on, as the exact SQL that is run.
 *
 * measure.mjs runs these against real servers and writes measured/<case>.json. The pages print the SQL from here and
 * the numbers from there, so a page can never show a statement that is not the one that was measured. The test
 * compares the two and fails when a case was edited and not measured again.
 *
 * A case:
 *   label    how the tables name it
 *   setup    SQL that runs before the clock starts
 *   steps    the statements, in order, each timed by itself
 *   why      what each step is for, when the page walks through them
 *   since    the first Postgres version that knows the syntax
 *   fails    the statement is supposed to be refused, and the page shows the message
 *   rewrites, reads, writes
 *            what the page says in words. The measurement has to agree on every version.
 *            reads and writes are "go on" or "wait".
 */

/** The tables that every case starts from. `rows` is the number of orders; there is one customer for ten orders. */
export const SCHEMA = (rows) => `
CREATE TABLE customers (
  id         integer PRIMARY KEY,
  email      text NOT NULL,
  created_at timestamptz NOT NULL
);
CREATE TABLE orders (
  id          integer PRIMARY KEY,
  customer_id integer NOT NULL,
  status      varchar(50) NOT NULL,
  quantity    integer NOT NULL,
  amount      numeric(10,2) NOT NULL,
  reference   text NOT NULL,
  email       text,
  metadata    text NOT NULL,
  created_at  timestamp NOT NULL,
  updated_at  timestamptz NOT NULL
);
INSERT INTO customers
SELECT n, 'person' || n || '@example.com', timestamptz '2024-01-01 00:00+00' + n * interval '1 minute'
FROM generate_series(1, ${rows / 10}) n;
INSERT INTO orders
SELECT n, 1 + (n * 7919::bigint) % ${rows / 10}, (ARRAY['pending','paid','shipped','returned'])[1 + n % 4], 1 + n % 9,
       (n % 50000) / 100.0, 'ORD-' || lpad(n::text, 9, '0'), 'person' || n || '@example.com',
       '{"source":"web","note":"' || md5(n::text) || '"}',
       timestamp '2024-01-01' + n * interval '5 seconds', timestamptz '2024-01-01 00:00+00' + n * interval '5 seconds'
FROM generate_series(1, ${rows}) n;
CREATE INDEX orders_customer_id_idx ON orders (customer_id);
CREATE SEQUENCE orders_id_seq OWNED BY orders.id;
SELECT setval('orders_id_seq', ${rows});
ALTER TABLE orders ALTER COLUMN id SET DEFAULT nextval('orders_id_seq');
`;

/** Fills a column a few thousand rows at a time, with a commit after each batch, so no row stays locked for long. */
const batches = (set, where) => `DO $$
DECLARE
  last integer := (SELECT max(id) FROM orders);
BEGIN
  FOR batch IN 1..last BY 10000 LOOP
    UPDATE orders SET ${set}
    WHERE id >= batch AND id < batch + 10000${where ? ` AND ${where}` : ""};
    COMMIT;
  END LOOP;
END $$;`;

const quick = { rewrites: false, reads: "go on", writes: "go on" };

export const CASES = {
  // add-column-with-default
  "add-column-plain": { label: "No default", steps: ["ALTER TABLE orders ADD COLUMN region text;"], ...quick },
  "add-column-constant": { label: "Constant default", steps: ["ALTER TABLE orders ADD COLUMN region text NOT NULL DEFAULT 'eu';"], ...quick },
  "add-column-now": { label: "DEFAULT now()", steps: ["ALTER TABLE orders ADD COLUMN imported_at timestamptz NOT NULL DEFAULT now();"], ...quick },
  "add-column-clock": { label: "DEFAULT clock_timestamp()", steps: ["ALTER TABLE orders ADD COLUMN imported_at timestamptz NOT NULL DEFAULT clock_timestamp();"], rewrites: true, reads: "wait", writes: "wait" },
  "add-column-no-default-not-null": { label: "NOT NULL without a default", steps: ["ALTER TABLE orders ADD COLUMN region text NOT NULL;"], fails: true },

  // add-uuid-column
  "add-uuid-direct": { label: "In one statement", steps: ["ALTER TABLE orders ADD COLUMN public_id uuid NOT NULL DEFAULT gen_random_uuid();"], rewrites: true, reads: "wait", writes: "wait" },
  "add-uuid-v7": { label: "In one statement, uuidv7()", since: 18, steps: ["ALTER TABLE orders ADD COLUMN public_id uuid NOT NULL DEFAULT uuidv7();"], rewrites: true, reads: "wait", writes: "wait" },
  "add-uuid-safe": {
    label: "In steps",
    why: ["Add the column empty. Nothing is written to the rows.", "Give new rows a value. Rows that are there already stay empty.", "Fill the old rows, 10,000 at a time. A row that is being filled is locked until its batch commits.", "Promise that the column is never empty, without checking the old rows yet.", "Check the old rows. Reads and writes go on meanwhile.", "Make the promise part of the column. Postgres sees the checked constraint and does not read the table again.", "Remove the constraint, which has done its work."],
    steps: [
      "ALTER TABLE orders ADD COLUMN public_id uuid;",
      "ALTER TABLE orders ALTER COLUMN public_id SET DEFAULT gen_random_uuid();",
      batches("public_id = gen_random_uuid()", "public_id IS NULL"),
      "ALTER TABLE orders ADD CONSTRAINT public_id_set CHECK (public_id IS NOT NULL) NOT VALID;",
      "ALTER TABLE orders VALIDATE CONSTRAINT public_id_set;",
      "ALTER TABLE orders ALTER COLUMN public_id SET NOT NULL;",
      "ALTER TABLE orders DROP CONSTRAINT public_id_set;",
    ],
    ...quick,
  },

  // set-not-null
  "not-null-direct": { label: "SET NOT NULL", steps: ["ALTER TABLE orders ALTER COLUMN email SET NOT NULL;"], rewrites: false, reads: "wait", writes: "wait" },
  "not-null-check-first": {
    label: "CHECK first, then SET NOT NULL",
    why: ["Promise that new rows have a value. Old rows are not checked yet.", "Check the old rows. Reads and writes go on meanwhile.", "Set `NOT NULL`. Postgres sees the checked constraint and does not read the table again.", "Remove the constraint, which has done its work."],
    steps: [
      "ALTER TABLE orders ADD CONSTRAINT email_set CHECK (email IS NOT NULL) NOT VALID;",
      "ALTER TABLE orders VALIDATE CONSTRAINT email_set;",
      "ALTER TABLE orders ALTER COLUMN email SET NOT NULL;",
      "ALTER TABLE orders DROP CONSTRAINT email_set;",
    ],
    ...quick,
  },
  "not-null-not-valid": {
    label: "NOT NULL ... NOT VALID (18 and newer)",
    since: 18,
    why: ["Add the `NOT NULL` constraint for new rows only.", "Check the old rows. Reads and writes go on meanwhile."],
    steps: ["ALTER TABLE orders ADD CONSTRAINT email_set NOT NULL email NOT VALID;", "ALTER TABLE orders VALIDATE CONSTRAINT email_set;"],
    ...quick,
  },
  "not-null-has-nulls": { label: "A row is still null", setup: "UPDATE orders SET email = NULL WHERE id = 4711;", steps: ["ALTER TABLE orders ALTER COLUMN email SET NOT NULL;"], fails: true },

  // change-integer-to-bigint
  "bigint-plain": { label: "A column without an index", steps: ["ALTER TABLE orders ALTER COLUMN quantity TYPE bigint;"], rewrites: true, reads: "wait", writes: "wait" },
  "bigint-key": { label: "The primary key", steps: ["ALTER TABLE orders ALTER COLUMN id TYPE bigint;"], rewrites: true, reads: "wait", writes: "wait" },
  "bigint-key-safe": {
    label: "The primary key, in steps",
    why: ["Add the new column, empty.", "Write a small function that copies the old value to the new column.", "Run it for each row that is added or changed from now on.", "Copy the old rows, 10,000 at a time. A row that is being copied is locked until its batch commits.", "Build the index of the new primary key while the table stays in use.", "Promise that the new column is never empty, without checking the old rows yet.", "Check the old rows. Reads and writes go on meanwhile.", "Swap the two columns in one transaction. Everything slow is done, so this only changes the catalog."],
    steps: [
      "ALTER TABLE orders ADD COLUMN id_new bigint;",
      `CREATE FUNCTION orders_copy_id() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.id_new := NEW.id;
  RETURN NEW;
END $$;`,
      "CREATE TRIGGER orders_copy_id BEFORE INSERT OR UPDATE ON orders\n  FOR EACH ROW EXECUTE FUNCTION orders_copy_id();",
      batches("id_new = id", "id_new IS NULL"),
      "CREATE UNIQUE INDEX CONCURRENTLY orders_id_new_idx ON orders (id_new);",
      "ALTER TABLE orders ADD CONSTRAINT id_new_set CHECK (id_new IS NOT NULL) NOT VALID;",
      "ALTER TABLE orders VALIDATE CONSTRAINT id_new_set;",
      `BEGIN;
DROP TRIGGER orders_copy_id ON orders;
ALTER TABLE orders ALTER COLUMN id_new SET NOT NULL;
ALTER TABLE orders DROP CONSTRAINT id_new_set;
ALTER TABLE orders DROP CONSTRAINT orders_pkey;
ALTER TABLE orders ALTER COLUMN id DROP DEFAULT;
ALTER TABLE orders ALTER COLUMN id DROP NOT NULL;
ALTER TABLE orders RENAME COLUMN id TO id_old;
ALTER TABLE orders RENAME COLUMN id_new TO id;
ALTER TABLE orders ADD CONSTRAINT orders_pkey PRIMARY KEY USING INDEX orders_id_new_idx;
ALTER SEQUENCE orders_id_seq AS bigint OWNED BY orders.id;
ALTER TABLE orders ALTER COLUMN id SET DEFAULT nextval('orders_id_seq');
COMMIT;`,
    ],
    ...quick,
  },

  // change-varchar-length
  "varchar-longer": { label: "varchar(50) to varchar(100)", steps: ["ALTER TABLE orders ALTER COLUMN status TYPE varchar(100);"], ...quick },
  "varchar-text": { label: "varchar(50) to text", steps: ["ALTER TABLE orders ALTER COLUMN status TYPE text;"], ...quick },
  "varchar-shorter": { label: "varchar(50) to varchar(20)", steps: ["ALTER TABLE orders ALTER COLUMN status TYPE varchar(20);"], rewrites: true, reads: "wait", writes: "wait" },
  "varchar-shorter-check": {
    label: "A CHECK on the length instead",
    why: ["Limit the length for new rows. Old rows are not checked yet.", "Check the old rows. Reads and writes go on meanwhile."],
    steps: [
      "ALTER TABLE orders ADD CONSTRAINT status_length CHECK (length(status) <= 20) NOT VALID;",
      "ALTER TABLE orders VALIDATE CONSTRAINT status_length;",
    ],
    ...quick,
  },
  "varchar-too-long": { label: "A value does not fit", steps: ["ALTER TABLE orders ALTER COLUMN status TYPE varchar(5);"], fails: true },

  // create-index
  "index-direct": { label: "CREATE INDEX", steps: ["CREATE INDEX orders_created_at_idx ON orders (created_at);"], rewrites: false, reads: "go on", writes: "wait" },
  "index-concurrently": { label: "CREATE INDEX CONCURRENTLY", steps: ["CREATE INDEX CONCURRENTLY orders_created_at_idx ON orders (created_at);"], ...quick },
  "index-in-transaction": { label: "CONCURRENTLY in a transaction", steps: ["BEGIN;\nCREATE INDEX CONCURRENTLY orders_created_at_idx ON orders (created_at);\nROLLBACK;"], fails: true },
  "index-invalid": {
    label: "A build that failed leaves an index behind",
    setup: "UPDATE orders SET reference = 'ORD-000000001' WHERE id = 2;",
    steps: ["CREATE UNIQUE INDEX CONCURRENTLY orders_reference_idx ON orders (reference);"],
    after: "SELECT indexrelid::regclass AS index, indisvalid AS valid FROM pg_index WHERE NOT indisvalid;",
    fails: true,
  },

  // add-foreign-key
  "fk-direct": { label: "ADD FOREIGN KEY", steps: ["ALTER TABLE orders ADD CONSTRAINT orders_customer_fk\n  FOREIGN KEY (customer_id) REFERENCES customers (id);"], rewrites: false, reads: "go on", writes: "wait" },
  "fk-not-valid": {
    label: "NOT VALID, then VALIDATE",
    why: ["Add the foreign key for new rows only.", "Check the old rows. Reads and writes go on in both tables."],
    steps: [
      "ALTER TABLE orders ADD CONSTRAINT orders_customer_fk\n  FOREIGN KEY (customer_id) REFERENCES customers (id) NOT VALID;",
      "ALTER TABLE orders VALIDATE CONSTRAINT orders_customer_fk;",
    ],
    ...quick,
  },
  "fk-orphan": {
    label: "A row points at nothing",
    setup: "UPDATE orders SET customer_id = 999999999 WHERE id = 4711;",
    steps: ["ALTER TABLE orders ADD CONSTRAINT orders_customer_fk\n  FOREIGN KEY (customer_id) REFERENCES customers (id);"],
    fails: true,
  },

  // add-check-constraint
  "check-direct": { label: "ADD CHECK", steps: ["ALTER TABLE orders ADD CONSTRAINT quantity_positive CHECK (quantity > 0);"], rewrites: false, reads: "wait", writes: "wait" },
  "check-not-valid": {
    label: "NOT VALID, then VALIDATE",
    why: ["Add the rule for new rows only.", "Check the old rows. Reads and writes go on meanwhile."],
    steps: ["ALTER TABLE orders ADD CONSTRAINT quantity_positive CHECK (quantity > 0) NOT VALID;", "ALTER TABLE orders VALIDATE CONSTRAINT quantity_positive;"],
    ...quick,
  },
  "check-one-transaction": {
    label: "Both steps in one transaction",
    steps: ["BEGIN;\nALTER TABLE orders ADD CONSTRAINT quantity_positive CHECK (quantity > 0) NOT VALID;\nALTER TABLE orders VALIDATE CONSTRAINT quantity_positive;\nCOMMIT;"],
    rewrites: false, reads: "wait", writes: "wait",
  },
  "check-violated": { label: "A row breaks the rule", setup: "UPDATE orders SET quantity = 0 WHERE id = 4711;", steps: ["ALTER TABLE orders ADD CONSTRAINT quantity_positive CHECK (quantity > 0);"], fails: true },

  // add-unique-constraint
  "unique-direct": { label: "ADD UNIQUE", steps: ["ALTER TABLE orders ADD CONSTRAINT orders_reference_key UNIQUE (reference);"], rewrites: false, reads: "wait", writes: "wait" },
  "unique-using-index": {
    label: "Index first, then USING INDEX",
    why: ["Build the unique index while the table stays in use. This cannot run inside a transaction.", "Turn the index into the constraint. The index is there already, so nothing is built."],
    steps: [
      "CREATE UNIQUE INDEX CONCURRENTLY orders_reference_key ON orders (reference);",
      "ALTER TABLE orders ADD CONSTRAINT orders_reference_key\n  UNIQUE USING INDEX orders_reference_key;",
    ],
    ...quick,
  },
  "unique-duplicate": { label: "Two rows are the same", setup: "UPDATE orders SET reference = 'ORD-000000001' WHERE id = 2;", steps: ["ALTER TABLE orders ADD CONSTRAINT orders_reference_key UNIQUE (reference);"], fails: true },

  // change-timestamp-to-timestamptz
  "timestamptz-utc": { label: "Session set to UTC", steps: ["SET timezone = 'UTC';\nALTER TABLE orders ALTER COLUMN created_at TYPE timestamptz;"], ...quick },
  "timestamptz-local": { label: "Session set to Europe/Berlin", steps: ["SET timezone = 'Europe/Berlin';\nALTER TABLE orders ALTER COLUMN created_at TYPE timestamptz;"], rewrites: true, reads: "wait", writes: "wait" },
  "timestamptz-using": { label: "UTC, with USING ... AT TIME ZONE", steps: ["SET timezone = 'UTC';\nALTER TABLE orders ALTER COLUMN created_at TYPE timestamptz\n  USING created_at AT TIME ZONE 'UTC';"], rewrites: true, reads: "wait", writes: "wait" },
  "timestamptz-indexed": {
    label: "UTC, and the column has an index",
    setup: "CREATE INDEX orders_created_at_idx ON orders (created_at);",
    steps: ["SET timezone = 'UTC';\nALTER TABLE orders ALTER COLUMN created_at TYPE timestamptz;"],
    rewrites: false, reads: "wait", writes: "wait",
  },
};

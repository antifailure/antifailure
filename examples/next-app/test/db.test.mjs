import assert from "node:assert/strict";
import { test } from "node:test";

import { db } from "../lib/db.ts";

const url = process.env.DATABASE_URL;

test("without an address it says which variable is missing", () => {
  delete process.env.DATABASE_URL;
  try {
    assert.throws(() => db(), /DATABASE_URL is not set/);
  } finally {
    if (url) process.env.DATABASE_URL = url;
  }
});

test("every order still belongs to a customer", { skip: !url && "needs DATABASE_URL" }, async () => {
  const pool = db();
  try {
    const { rows } = await pool.query(
      "SELECT count(*)::int AS orders, count(c.id)::int AS owned FROM orders o LEFT JOIN customers c ON c.id = o.customer_id",
    );
    assert.ok(rows[0].orders > 0, "the migration puts orders here");
    assert.equal(rows[0].owned, rows[0].orders);
  } finally {
    await pool.end();
  }
});

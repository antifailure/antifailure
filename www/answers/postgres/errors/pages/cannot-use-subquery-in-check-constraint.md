---
title: cannot use subquery in check constraint
description: A CHECK can only look at the row itself. Use a foreign key to ask whether a value exists in another table, and a trigger for the other cases.
message: cannot use subquery in check constraint | cannot use subquery in DEFAULT expression | cannot use subquery in index predicate | cannot use subquery in column generation expression
kind: migration
related: check-constraint-is-violated-by-some-row, cannot-use-column-reference-in-default-expression, no-unique-constraint-matching-on-conflict
---
**A `CHECK` may only use the columns of the row that is written. It cannot ask another table.** If the value has to exist somewhere else, you want a foreign
key. For anything more, use a trigger.

```sql setup
CREATE TABLE countries (code text PRIMARY KEY, open boolean);
INSERT INTO countries VALUES ('DE', true), ('FR', false);
```

```sql fails
CREATE TABLE orders (id integer, country text CHECK (country IN (SELECT code FROM countries)));
```

```sql works
CREATE TABLE orders (id integer PRIMARY KEY, country text REFERENCES countries (code));
```

The foreign key also does what a check never could. It stops you from deleting a country that is still in use.

## The function trick

A function in a `CHECK` is accepted, and inside it you can write any query. Do not do it. Postgres only checks when the row of `orders` changes. If the country
changes later, the row is wrong and nobody notices. A restore can even fail, because it fills the tables in an order that the function does not know.

## A rule that needs the other table

"Only countries that are open" depends on a column over there. A trigger looks at the time of the write:

```sql works
CREATE FUNCTION country_is_open() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NOT (SELECT open FROM countries WHERE code = new.country) THEN
    RAISE EXCEPTION 'we do not deliver to %', new.country;
  END IF;
  RETURN new;
END $$;
CREATE TRIGGER country_is_open BEFORE INSERT OR UPDATE OF country ON orders
FOR EACH ROW EXECUTE FUNCTION country_is_open();
INSERT INTO orders VALUES (1, 'DE');
```

This is honest about what it promises. It holds at the moment of writing, and not for ever.

## In a default or an index

Both follow the same rule:

```sql fails
CREATE TABLE tickets (id integer, place integer DEFAULT (SELECT count(*) FROM orders));
```

```sql fails
CREATE INDEX open_orders ON orders (id) WHERE country IN (SELECT code FROM countries WHERE open);
```

For numbers that count up, use an identity column. For an index, the condition has to be about the row itself.

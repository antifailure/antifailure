// Queries fetch one extra row to tell us whether another page exists.
// Start the next page after the last visible row, not after that extra row.
export function pageOf<Row, Out>(
  rows: Row[],
  limit: number,
  cursorOf: (row: Row) => string,
  map: (row: Row) => Out,
): { rows: Out[]; nextCursor: string | null } {
  const more = rows.length > limit
  const visible = more ? rows.slice(0, limit) : rows
  return {
    rows: visible.map(map),
    nextCursor: more && visible.length > 0 ? cursorOf(visible[visible.length - 1]!) : null,
  }
}

// Keep Postgres timestamps intact. Rounding to milliseconds with a JS Date
// can skip rows that fall within the same millisecond as the last row.
export function cursorTime(value: Date | string): string {
  return typeof value === 'string' ? value : value.toISOString()
}

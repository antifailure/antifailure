// Raw timestamps from db.execute can be strings even when the query declares
// a Date. Keep both shapes explicit at the boundary.
export function asDate(value: Date | string): Date {
  return value instanceof Date ? value : new Date(value)
}

export function asIso(value: Date | string): string {
  return asDate(value).toISOString()
}

export function nullableIso(value: Date | string | null): string | null {
  return value == null ? null : asIso(value)
}

// A SQL date is already a calendar day. Parsing it as an instant could move it
// to a different day. Actual instants are counted in UTC.
export function asDay(value: Date | string): string {
  return (value instanceof Date ? value.toISOString() : String(value)).slice(0, 10)
}

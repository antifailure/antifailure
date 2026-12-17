/**
 * Which database providers have been exercised against the real service, and
 * which only against a fake.
 *
 * The home page says "5 of 9" in large type. A ratio like that is exactly the
 * number figurecheck exists to refuse when nobody can say where it came from,
 * so it is not typed anywhere: it is counted from this list. The list is the
 * one the previous home page published, row for row, plus `xata`, which was
 * added after it and which docs/src/content/docs/providers/xata.md says has
 * only ever run against a fake. docs/src/content/docs/providers/ is where each
 * verdict is argued at length, and databases.md names every provider the
 * engine accepts: a provider added there belongs here too.
 * When a provider is proven, or a new one is written, change the row here and
 * the count follows.
 *
 * `proven` means exercised end to end against the real service. `written`
 * means it passes its tests against a fake and has never talked to the real
 * one, or has talked to it once, which is not the same thing.
 */
type ProviderStatus = "proven" | "written";

export interface Provider {
  /** The provider's full name. */
  name: string;
  /**
   * The short form a list of hosts in running copy uses, or null for a
   * provider that is not a place Postgres runs. pgurl takes any connection
   * string, so naming it in "wherever your Postgres runs" says nothing.
   */
  short: string | null;
  status: ProviderStatus;
  note: string;
}

const PROVIDERS: readonly Provider[] = [
  { name: "Docker", short: "Docker", status: "proven", note: "A real daemon and a real Postgres, nothing left behind across repeated runs. Runs in CI." },
  { name: "Neon", short: "Neon", status: "proven", note: "The real Neon API. Found three bugs a fake would have agreed with." },
  { name: "Supabase", short: "Supabase", status: "proven", note: "The real Management API, zero skips. All three bugs it found were orderings, not states." },
  { name: "DBLab", short: "DBLab", status: "proven", note: "A real Database Lab Engine over a ZFS pool." },
  { name: "pgurl", short: null, status: "proven", note: "A real Postgres server, which is the whole of this provider's service. Runs in CI." },
  { name: "RDS for PostgreSQL", short: "RDS", status: "written", note: "A fake control plane, plus one live run on AWS: a branch restored in 389 s." },
  { name: "Azure Database for PostgreSQL", short: "Azure", status: "written", note: "A fake ARM plane, plus one private run: golden, mask and verify in 420.3 s." },
  { name: "Aurora", short: "Aurora", status: "written", note: "A fake RDS control plane with a real Postgres behind it. Nobody here has an Aurora account." },
  { name: "Xata", short: "Xata", status: "written", note: "A fake Xata control plane over a real local Postgres. No account was used and no branch was made on Xata." },
  { name: "Cloud SQL", short: "Cloud SQL", status: "written", note: "A fake Cloud SQL Admin API with a real Postgres behind it." },
];

/** How many providers are proven against the real service, and out of how many. */
export const PROVEN = {
  count: PROVIDERS.filter((provider) => provider.status === "proven").length,
  total: PROVIDERS.length,
} as const;

/** Every place a provider runs Postgres, as a list: "Docker, Neon, ... and Cloud SQL." */
export const PROVIDER_LIST = new Intl.ListFormat("en", { style: "long", type: "conjunction" }).format(
  PROVIDERS.flatMap((provider) => (provider.short ? [provider.short] : [])),
);

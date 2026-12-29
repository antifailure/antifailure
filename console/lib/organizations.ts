export interface Organization {
  id: string;
  name: string;
  slug: string;
  role: string;
  current: boolean;
}

export function decodeOrganizations(value: unknown): Organization[] {
  if (!Array.isArray(value)) return [];
  const seen = new Set<string>();
  return value.filter((row): row is Organization => {
    if (!row || typeof row !== "object" || typeof row.current !== "boolean") return false;
    if (![row.id, row.name, row.slug, row.role].every((s) => typeof s === "string" && s.trim())) return false;
    if (seen.has(row.id)) return false;
    seen.add(row.id);
    return true;
  });
}

/** The slug is added only where two organizations have the same name. */
export function organizationLabel(org: Organization, all: Organization[]): string {
  return all.some((o) => o.id !== org.id && o.name === org.name) ? `${org.name} (${org.slug})` : org.name;
}

export function organizationDestination(
  location: Pick<Location, "pathname" | "search">,
  choosing: boolean,
): string {
  if (!choosing) return "/";
  const here = location.pathname + location.search;
  if (!here.startsWith("/") || here.startsWith("//") || here.includes("\\")) return "/";
  if (/[\r\n\t]/.test(here)) return "/";
  return here;
}

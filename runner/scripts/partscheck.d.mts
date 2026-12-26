export interface PartReport { part: number; of: number; status: number; seconds: Record<string, number> }
export function problems(reports: readonly PartReport[], files: readonly string[]): string[];

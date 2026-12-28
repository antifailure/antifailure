export function readPart(text: string): { part: number; of: number };
export function filesOf(patterns: readonly string[]): string[];
export function deal(files: readonly string[], seconds: Readonly<Record<string, number>>, of: number): {
  parts: { files: string[]; seconds: number }[];
  unknown: string[];
  gone: string[];
  average: number;
};
export const company: (platform: string) => string[];

// A provider may allow an empty copy. Only the attestation records the sample.
export function scanStatus(
  verified: boolean | null,
  report?: { columns?: number; rows_sampled?: number },
) {
  if (verified === null) return { tone: "neutral", label: "no record" } as const;
  if (!verified) return { tone: "warn", label: "not approved" } as const;
  if (report?.columns === 0) return { tone: "neutral", label: "no text columns" } as const;
  if (report?.rows_sampled === 0) return { tone: "neutral", label: "no rows sampled" } as const;
  if ((report?.columns ?? 0) > 0 && (report?.rows_sampled ?? 0) > 0) {
    return { tone: "pass", label: "passed" } as const;
  }
  return { tone: "neutral", label: "approved" } as const;
}

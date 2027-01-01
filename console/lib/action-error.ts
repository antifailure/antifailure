export function saidWrong(err: unknown): string {
  return err instanceof Error ? err.message : "That did not work.";
}

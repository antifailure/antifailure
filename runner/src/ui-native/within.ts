/** within gives something a time to answer in. What it was doing is left to
 *  end with the application. */
export async function within<T>(ms: number, act: Promise<T>, what: string): Promise<T> {
  let timer: NodeJS.Timeout | undefined;
  const late = new Promise<never>((_, no) => { timer = setTimeout(() => no(new Error(`${what} took longer than ${Math.round(ms / 1_000)} seconds`)), ms); });
  try { return await Promise.race([act, late]); } finally { clearTimeout(timer); }
}

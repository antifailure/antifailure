export const RETRY = "To avoid a duplicate, retry on this page without reloading or changing your answers.";

export async function applicationError(response: Response): Promise<string> {
  if (response.status === 429) return `Wait a minute before trying again. ${RETRY}`;
  if (response.status >= 500) return `We couldn’t confirm your application. ${RETRY}`;

  const body = await response.json().catch(() => null);
  return typeof body?.error === "string" && body.error.trim()
    ? body.error
    : "Check your application fields and try again.";
}

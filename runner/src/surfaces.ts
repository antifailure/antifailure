// The inspections of what is not a page.
//
// The job names its surface, and one run of the runner inspects one surface. The
// pages are inspected where the browser workflows are run, because they share a
// sign in. Every other surface is added here.

import type { JobDocument } from './jobdoc.ts';
import { inspectTerminal } from './ui-terminal/inspect.ts';
import type { TerminalReport } from './ui-terminal/types.ts';

export type SurfaceReport = TerminalReport;

/** inspectSurface answers undefined when this job does not ask for one of these.
 *  A surface that is asked for and that nothing here can inspect is refused: an
 *  inspection that quietly did not happen would read as one that found nothing. */
export async function inspectSurface(doc: JobDocument): Promise<SurfaceReport | undefined> {
  const surface = doc.surface ?? 'web';
  if (!doc.ui || surface === 'web') return undefined;
  if (surface === 'terminal') {
    return inspectTerminal({ baseURL: doc.base_url, workDir: doc.work_dir ?? process.cwd(), workflows: doc.terminal ?? [], doc: doc.ui, ...(doc.af ? { af: doc.af } : {}), secrets: [...(doc.secrets ?? []), ...(doc.personas ?? []).flatMap((p) => [p.password, p.totpSecret].filter((x) => x !== undefined))] });
  }
  throw new Error(`the ${surface} surface has no inspection in this runner`);
}

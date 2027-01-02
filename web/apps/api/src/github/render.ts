// What a person reads: one comment, one check, both about one commit.
//
// THE FIRST LINE OF THE COMMENT IS A FENCE, not decoration. It carries the
// commit the comment is about, and every writer compares it before writing.
// Without that, the ordering that breaks this is ordinary rather than exotic:
// somebody pushes, the first run is cancelled, the cancellation finishes AFTER
// the second run started, and the comment ends up reporting the commit that is
// no longer the head. The reader has no way to tell, because a comment does not
// say which commit it is about unless somebody puts it there.
//
// A LINK THAT 404s OR LANDS ON A SIGN-IN SCREEN WITH NO WAY BACK IS A DEFECT.
// Two kinds of dead link were already reachable here. An address like
// http://127.0.0.1:46001 is the environment as seen from the runner that built
// it, and GitHub-flavoured Markdown auto-links a bare URL, so the comment
// offered every reader a link to their own machine. And `Trace:` names a file
// on that runner's disk, which is gone the moment the job ends unless the
// workflow uploaded it. Both are rewritten below so they read as what they are.

import type { CheckOutput } from './api.ts'
import type { CheckShape, GenerationState, ReportCounts } from './states.ts'
import { checkShapeFor } from './states.ts'
import { trimTrailingSlashes } from '../trailingslash.ts'

/** The marker that identifies the comment this control plane maintains.
 *
 *  Deliberately NOT the engine's own `<!-- antifailure:report -->`. The
 *  workflow's fallback step writes that one, and two writers sharing one
 *  comment means the one with no SHA fence overwrites the one with it. They are
 *  separate comments and only one of them is ever created, because the workflow
 *  step is skipped when the control plane accepted the report. */
export const COMMENT_MARKER = '<!-- antifailure:pull-request'

/** The check's name. A repository makes THIS string required, so changing it
 *  silently un-requires the check everywhere and every branch protection rule
 *  naming the old one starts waiting for a check that will never arrive. */
export const CHECK_NAME = 'Antifailure'

export type TeardownState = 'none' | 'pending' | 'leased' | 'acknowledged' | 'abandoned'

export interface CommentInput {
  state: GenerationState
  /** True when the state is unverified because the deadline passed rather than
   *  because the run said so. */
  timedOut: boolean
  approvalHold?: string | null
  headSha: string
  attempt: number
  /** One sentence saying why this state, when there is one. */
  detail: string | null
  /** The report `af ci --report` produced, when a run got that far. */
  reportMarkdown: string | null
  /** The engine's own name for the environment, for the console link. The
   *  ADDRESS it came up on is deliberately not a field: the engine's report
   *  already carries it, `reachable` rewrites it so it is not offered as a link
   *  to the reader's own machine, and a second copy here would be a second
   *  place to forget that. */
  envId: string | null
  teardown: TeardownState
  /** Where the console lives, so a self-hosted installation links to its own.
   *  Absent means no console link is offered, which is honest: a link to a
   *  console that is not there is worse than no link. */
  consoleBase: string | null
  /** Set when the check could not be published, so the comment says why rather
   *  than leaving somebody looking for a check that is not coming. */
  checksUnavailable: string | null
  /** The check passed, and something failed or was not checked that the
   *  project's policy lets through. */
  accepted?: boolean
  /** Workflows that passed on one try and failed on another, when nothing else
   *  is the reason that the check is not green. */
  comesAndGoes?: number
  /** Something passed, and nothing failed. What has no answer is then a part of
   *  the run and not all of it. */
  somePassed?: boolean
}

/** "Every check passed" is not true when the policy let something through. */
export const ACCEPTED_TITLE = 'Passed, with something your policy accepts'

/** "Nothing was verified" and "Blocked before anything could be checked" are not
 *  true above a report that says 19 workflows passed. */
export const PARTLY_TITLE = 'Nothing failed, but some checks have no answer'

function shapeOf(input: CommentInput): CheckShape {
  const shape = checkShapeFor(input.state, input.timedOut)
  if (shape.passes && input.approvalHold) {
    return { status: 'completed', conclusion: 'action_required', passes: false, title: input.approvalHold }
  }
  const n = input.comesAndGoes ?? 0
  if (input.state === 'unverified' && !input.timedOut && n > 0) {
    return { ...shape, title: n === 1 ? 'One workflow comes and goes' : `${n} workflows come and go` }
  }
  if ((input.state === 'unverified' || input.state === 'blocked') && !input.timedOut && input.somePassed) {
    return { ...shape, title: PARTLY_TITLE }
  }
  return shape.passes && input.accepted ? { ...shape, title: ACCEPTED_TITLE } : shape
}

/** The first seven characters, which is what everybody reads a commit as. */
export function shortSha(sha: string): string {
  return sha.slice(0, 7)
}

/**
 * Reads the commit a comment says it is about.
 *
 * Null for a comment written before this fence existed, or by anything else.
 * The caller treats null as "not ours to compare", which is the safe direction:
 * it writes, rather than declining forever over a comment it cannot read.
 */
export function shaOfComment(body: string): string | null {
  const match = /<!-- antifailure:pull-request sha=([0-9a-f]{7,40}) /.exec(body)
  return match ? match[1]! : null
}

function fence(headSha: string, attempt: number): string {
  // The attempt is in the fence as well as the SHA, because pressing Re-run
  // produces a second answer about the SAME commit and the comment has to be
  // allowed to change for it.
  //
  // The marker is the OPENING of the comment rather than a whole HTML comment,
  // so that the string findComment searches for is genuinely present in the
  // body it is searching. A closed marker plus a separate fenced line looks
  // right and finds nothing, and finding nothing here means posting a second
  // comment on every push.
  return `${COMMENT_MARKER} sha=${headSha} attempt=${attempt} -->`
}

const READY = 'Ready to merge'
const ADAPTER = 'Merge checks rely on adapter-reported effects'

/** The answers engine/internal/report/readiness.go writes. A report from an
 *  older engine has another heading, and then the state's own title leads. */
const ANSWERS = [READY, ADAPTER, 'Not ready to merge', 'Could not tell if this is ready to merge']

const WORDS = { [READY]: 'ready', [ADAPTER]: 'ready', 'Not ready to merge': 'not_ready' } as const

/** The answer in the comment that came with a report. Undefined for an engine so
 *  old that its first line is not a known answer. */
export function answerInComment(markdown: string | null | undefined): ReportCounts['answer'] {
  const answer = answerOf(stripEngineMarker(markdown ?? ''))
  return answer === null ? undefined : (WORDS[answer as keyof typeof WORDS] ?? 'could_not_tell')
}

function answerOf(report: string): string | null {
  const first = report.split('\n', 1)[0]!.trim()
  return ANSWERS.find((answer) => first === `### Antifailure: ${answer}`) ?? null
}

function reportFor(input: CommentInput): string {
  const report = input.reportMarkdown ? stripEngineMarker(input.reportMarkdown) : ''
  if (!input.approvalHold || answerOf(report) !== READY) return report
  return report.split('\n').slice(1).join('\n').trimStart()
}

export function commentBody(input: CommentInput): string {
  const shape = shapeOf(input)
  const lines: string[] = [fence(input.headSha, input.attempt), '']

  // The report opens with its own answer, and it knows more than the state does:
  // a run can pass its check while part of it never ran. "Every check passed"
  // above "Could not tell" left the reader to choose. So the report's answer is
  // the heading, except when it is better than the check's own conclusion, which
  // is then the one to believe.
  const report = reportFor(input)
  const answer = answerOf(report)
  const reportLeads =
    answer !== null && shape.status === 'completed' && (shape.passes || (answer !== READY && answer !== ADAPTER))

  if (reportLeads) {
    lines.push(reachable(report), '')
    lines.push(
      `This is about commit \`${shortSha(input.headSha)}\`. ` +
        (shape.passes
          ? input.accepted
            ? 'The Antifailure check is green, because your policy accepts what failed or was not checked.'
            : 'The Antifailure check is green, so it does not hold the merge.'
          : 'The Antifailure check is not green, so a branch rule requiring it will hold the merge.'),
      '',
    )
  } else {
    lines.push(`### Antifailure: ${shape.title}`)
    lines.push('')
    lines.push(
      `This is about commit \`${shortSha(input.headSha)}\`. ` +
        (shape.status === 'completed'
          ? shape.passes
            ? 'Nothing here blocks the merge.'
            : 'This does not pass, so a branch rule requiring Antifailure will hold the merge.'
          : 'It is not finished, so nothing below is final.'),
    )
    lines.push('')

    if (input.detail) {
      lines.push(input.detail)
      lines.push('')
    }
  }

  if (input.checksUnavailable) {
    lines.push(`> There is no check run for this commit. ${input.checksUnavailable}`, '')
  }

  const environment = environmentLine(input)
  if (environment) {
    lines.push(environment, '')
  }

  if (report && !reportLeads) {
    lines.push(reachable(report))
    lines.push('')
  }

  lines.push(teardownLine(input.teardown))
  lines.push('')
  lines.push(
    '<details><summary>Run this commit yourself</summary>',
    '',
    '```sh',
    `git fetch origin ${input.headSha}`,
    `git checkout ${input.headSha}`,
    'af ci --report report.md',
    '```',
    '',
    '</details>',
  )
  return lines.join('\n') + '\n'
}

/**
 * The environment, as a link somebody can actually follow.
 *
 * The console link is the one that works: it is served by this control plane,
 * it is behind the reader's own session, and the sign-in path carries the
 * return address so following it while signed out comes back here rather than
 * dumping the reader on a dashboard. The preview address is not offered as a
 * link at all when it is on a runner, because it is not reachable from the
 * reader's machine and a link that is not is worse than a sentence.
 */
function environmentLine(input: CommentInput): string | null {
  if (!input.envId) return null
  const name = `\`${input.envId}\``
  if (!input.consoleBase) {
    return `Environment ${name}.`
  }
  const href = `${trimTrailingSlashes(input.consoleBase)}/environments?env=${encodeURIComponent(input.envId)}`
  return `Environment [${input.envId}](${href}), with its runs, verdicts and evidence.`
}

function teardownLine(state: TeardownState): string {
  switch (state) {
    case 'none':
      return 'Teardown: nothing to remove.'
    case 'pending':
      return (
        'Teardown: asked for, not confirmed yet. Antifailure removes the environment when its ' +
        'own job ends, and does not cancel your workflow run.'
      )
    case 'leased':
      return 'Teardown: in progress.'
    case 'acknowledged':
      return 'Teardown: done. The environment is gone.'
    case 'abandoned':
      return (
        'Teardown: **gave up**. Something may still be running on the runner. ' +
        'Run `af down` against this branch, or `af env prune` on the machine that built it.'
      )
  }
}

/** The engine writes its own marker at the top of the report so the workflow's
 *  own comment step can find it. Two markers in one comment is one too many:
 *  the workflow would then find THIS comment and update it, and the SHA fence
 *  would be gone on the next push. */
function stripEngineMarker(markdown: string): string {
  return markdown.replace(/^<!--\s*antifailure:report\s*-->\s*\n?/, '').trim()
}

const LOOPBACK =
  /\bhttps?:\/\/(?:127(?:\.\d{1,3}){3}|localhost|0\.0\.0\.0|\[::1\]|10(?:\.\d{1,3}){3}|192\.168(?:\.\d{1,3}){2}|172\.(?:1[6-9]|2\d|3[01])(?:\.\d{1,3}){2})(?::\d+)?(?:\/\S*)?/g

/** A whole code span or fence, or a runner address outside one. The span comes
 *  first, so an address inside it is consumed with it. */
const CODE_OR_LOOPBACK = new RegExp(
  '(?<![\\\\`])(`+)(?!`)[^]*?(?<!`)\\1(?!`)|' + LOOPBACK.source,
  'g',
)

/**
 * Turns the addresses and paths that only exist on the runner into text.
 *
 * Two rewrites, and both are about the reader rather than about tidiness.
 *
 * A bare URL is auto-linked by GitHub-flavoured Markdown, so
 * `http://127.0.0.1:46001` in a comment is a clickable link to the reader's own
 * machine. Wrapping it in backticks stops the auto-link, and the sentence after
 * it says whose machine it was.
 *
 * `Trace: ` names a Playwright trace on the runner's disk. That file exists for
 * as long as the job does. Saying so is the difference between a reader
 * wondering why the path does not open and a reader knowing to upload it.
 */
export function reachable(markdown: string): string {
  // A runner address is wrapped wherever it stands in the text. Inside a command
  // or a query it is left alone, because more backticks would end the code span
  // and GitHub makes no link there. The environment line is the one code span
  // that offers its address to the reader, so it gets the same label.
  let out = markdown.replace(
    /^(Environment `[a-z0-9-]+` is at )`(https?:\/\/[^\s`]+)`$/gm,
    (line, prefix: string, url: string) => (url.match(LOOPBACK) ? prefix + url : line),
  )
  out = out.replace(CODE_OR_LOOPBACK, (found) =>
    found.startsWith('`') ? found : `\`${found}\` (on the runner)`,
  )
  out = out.replace(
    /^Trace: `([^`]+)`$/gm,
    'Trace: `$1` on the runner, which keeps it only for the length of the job. ' +
      'Add an upload-artifact step to bring it back.',
  )
  return out
}

/**
 * The check run's output.
 *
 * Deliberately shorter than the comment. A check's summary is read in a list
 * beside the other checks, and the long half is behind a click, so the summary
 * says what happened and where to read more and nothing else.
 */
export function checkOutputFor(input: CommentInput): CheckOutput {
  const shape = shapeOf(input)
  const summary: string[] = [`Commit \`${shortSha(input.headSha)}\`.`]
  if (input.detail) summary.push(input.detail)
  if (!shape.passes && shape.status === 'completed') {
    summary.push('This does not pass a branch rule that requires Antifailure.')
  }
  const text = reachable(reportFor(input))
  return {
    title: shape.title,
    summary: summary.join(' '),
    ...(text ? { text } : {}),
  }
}

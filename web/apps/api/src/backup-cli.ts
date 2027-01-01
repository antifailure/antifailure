#!/usr/bin/env node
// The command an operator runs, at three in the morning or on a schedule.
//
// Separate from main.ts on purpose. The server process is long lived and holds
// a pool; this one does a single job with a privileged connection and exits.
// Putting them in one binary would mean a backup could only be taken by
// something that was also willing to start a web server.
//
// Everything is an argument rather than an environment variable, so that a
// backup taken during an incident does not depend on the shell it was taken in
// being configured the way the deployment is. The one exception is the password
// in the connection string, which has nowhere else to live.
//
// `break-glass` lives here rather than in a binary of its own for that same
// reason: it is one job, done once, with the same privileged connection, by the
// same person on the same night, and a second entry point would be a second
// thing to remember exists.

import { writeFile } from 'node:fs/promises'
import { userInfo } from 'node:os'
import { backup, rehearse, restore } from './backup.ts'
import { breakGlass, parseRole, BreakGlassRefused } from './breakglass.ts'
import { createOrganization, BootstrapRefused } from './bootstrap-org.ts'
import {
  bootstrapOperator,
  setOperatorPassword,
  OperatorBootstrapRefused,
} from './admin/bootstrap.ts'
import { listLeads, handleLead, LeadsRefused } from './enterprise/leadstore.ts'
import { describe as describeReseal, reseal, ResealRefused, sealedTables } from './providers/reseal.ts'
import { keyringFrom, SealError, SEALING_KEYS_ENV, SEALING_KEY_ENV, SEALING_VERSION_ENV } from './providers/seal.ts'

function usage(): never {
  console.error(`af-control-plane-backup <command>

  backup    --url <admin connection string> --out <directory> [--label <name>]
            Takes a dump, a roles file, and a manifest describing what a restore
            has to reproduce.

  restore   --url <admin connection string on the TARGET cluster>
            --database <new database name>
            --dump <file> [--roles <file>] [--manifest <file>]
            [--app-password <password>]
            Creates the database and restores into it, then checks the result
            against the manifest. It refuses a database that already exists,
            because restoring over a live one is not a recovery.

  drill     --url <admin connection string> --out <directory>
            --database <throwaway name> [--app-password <password>] [--keep]
            [--max-restore-seconds <n>] [--report <file>]
            Backs up, restores into a throwaway database, checks it, drops it,
            and reports the recovery time it measured. --report writes that
            measurement as JSON, because a number that only ever appeared in a
            log people scroll past is a number nobody has. Without
            --max-restore-seconds it measures and gates nothing, which is right
            against a production database: its size is not a constant, so a
            budget set once fires on growth rather than on a regression.

  create-org --url <admin connection string>
            --org <slug> [--name <display name>] [--github-login <login>]
            [--dry-run]
            Creates the first organization on a control plane nobody has
            installed the GitHub App on yet. A tenant normally begins with an
            installation, and on a self-hosted control plane there is not one
            yet, so without this every sign-in lands with no organization and
            nothing in the console can be reached. It creates no account and
            grants no role: sign in through GitHub afterwards, then use
            break-glass to make yourself the owner. Naming --github-login the
            account you will later install the App on lets that installation
            adopt this organization instead of creating a second one.

  bootstrap-operator --url <admin connection string>
            --email <address> --name <display name> [--dry-run]
            Creates the FIRST operator on a control plane that has none, as the
            permanent root operator. Without it the operator portal cannot be
            signed into by anybody: operators are created by an operator, which
            is a closed loop on an empty table. The password is read from
            AF_ADMIN_BOOTSTRAP_PASSWORD, or from standard input when that is
            not set, and never from an argument, because an argument is visible
            in ps and lands in shell history.

  set-operator-password --url <admin connection string>
            --email <address> [--dry-run]
            Gives a password to an operator that already exists. The portal's
            own create-operator route writes the row with no password and says
            to set one out of band; this is the out of band. It creates
            nothing, and it revokes every session that operator is holding,
            because a reset that leaves the old sessions alive resets nothing.
            The password is read the same way.

  leads     --url <admin connection string> [--all] [--limit <n>]
            [--handle <id> --as <operator address> [--note <what you did>]]
            Lists the enterprise leads somebody left on the contact form,
            unanswered and oldest first, because the person who has been waiting
            longest is the one about to give up. --all includes the ones already
            dealt with. --handle marks one answered so a list stays a queue
            rather than becoming a pile, and --as names the operator account
            claiming it, because a record that named nobody would be a record of
            nothing.

  sealed-tables
            Lists the tables a re-seal in THIS process would move, one per line
            as the table name, a tab, and what a row in it is, and touches no
            database. The enterprise command line lists the audit stream's
            table as well as provider keys; the community one lists provider
            keys alone. Both images check their launcher against it when built.

  reseal    [--url <admin connection string>, or AF_RESEAL_DATABASE_URL]
            [--to <version>] [--batch <n>] [--dry-run] [--check] [--live-only]
            Re-seals every stored credential under a new sealing key, so that
            replacing the sealing secret is no longer a one way door. The keys
            come from the environment and never from an argument: set
            AF_PROVIDER_KEY_SECRET or AF_PROVIDER_KEY_SECRETS to hold the OLD
            key and the new one at the same time, and AF_PROVIDER_KEY_VERSION to
            name the new one. The connection string is read from
            AF_RESEAL_DATABASE_URL when --url is absent, which is how the hosted
            job supplies it. --to overrides which version rows are written
            under. It is idempotent, it is resumable, it holds one batch of rows
            in memory rather than the table, and a row it cannot open is left
            exactly as it was.
            --dry-run opens every row that still needs re-sealing and writes
            nothing. --check opens EVERY row whatever version it is at, which is
            the different question and the one to ask before removing the old
            key: "nothing left to re-seal" and "every row is at the new version
            and none of them open" look identical otherwise.

  break-glass --url <admin connection string>
            --org <slug or id> --github-login <login>
            --role <owner|admin|member|viewer> --reason <why> [--dry-run]
            Sets somebody's role directly in the database, for when nobody can
            sign in to do it. Writes an audit entry saying a break-glass was
            used. Start with --dry-run: it reports what would change and writes
            nothing.

The connection string must be a role that can read every table and create a
database. It is not the role the application connects as.

--app-password is what makes the cross-tenant read possible: without it nothing
can connect as the role whose access the policies constrain, and every check
becomes a comparison of catalogue text against catalogue text. The restore
command says so and leaves the decision to you; the drill treats it as a
failure, because finding this out before the day it matters is the whole job.

Exit codes: 0 sound, 1 the work failed, 2 the arguments are wrong, 3 the restore
completed and does not match the backup, which is the one that matters, or a
re-seal left rows that could not be opened, 4 the restore was sound and slower
than the budget it was given.`)
  process.exit(2)
}

function flag(argv: string[], name: string): string | undefined {
  const i = argv.indexOf(`--${name}`)
  if (i === -1) return undefined
  const value = argv[i + 1]
  if (value === undefined || value.startsWith('--')) {
    console.error(`--${name} needs a value.`)
    process.exit(2)
  }
  return value
}

function required(argv: string[], name: string): string {
  const value = flag(argv, name)
  if (value === undefined) {
    console.error(`--${name} is required.`)
    usage()
  }
  return value
}

const [command, ...argv] = process.argv.slice(2)

try {
  switch (command) {
    case 'backup': {
      const result = await backup({
        adminUrl: required(argv, 'url'),
        outDir: required(argv, 'out'),
        label: flag(argv, 'label'),
        binDir: flag(argv, 'bin-dir'),
      })
      console.log(`dump      ${result.dumpPath}`)
      console.log(`roles     ${result.rolesPath}`)
      console.log(`manifest  ${result.manifestPath}`)
      if (result.manifest.recordingsNotice) console.log(result.manifest.recordingsNotice)
      console.log(
        `${result.manifest.bytes} bytes, sha256 ${result.manifest.sha256}, ` +
          `${result.seconds.toFixed(1)}s`,
      )
      console.log(
        `${Object.keys(result.manifest.policies).length} tables with policies, ` +
          `${result.manifest.rlsForced.length} with row level security forced`,
      )
      break
    }

    case 'restore': {
      const result = await restore({
        adminUrl: required(argv, 'url'),
        targetDatabase: required(argv, 'database'),
        dumpPath: required(argv, 'dump'),
        rolesPath: flag(argv, 'roles'),
        manifestPath: flag(argv, 'manifest'),
        appPassword: flag(argv, 'app-password'),
        binDir: flag(argv, 'bin-dir'),
      })
      console.log(`restored in ${result.seconds.toFixed(1)}s`)
      if (result.isolation.attempted) {
        console.log(
          `${result.isolation.tables.length} tables refused another tenant's rows: ` +
            `${result.isolation.tables.join(', ')}`,
        )
      } else {
        // On stderr and named, rather than left out of the output. A check that
        // did not run and says nothing is indistinguishable from one that
        // passed, and this is the check that decides whether the restored
        // database isolates tenants or only looks like it does.
        console.error(`the cross-tenant read was NOT attempted: ${result.isolation.reason}`)
      }
      if (result.problems.length > 0) {
        console.error('')
        // Not "does not match the backup". A restore can match the manifest in
        // every particular and still hand one tenant another tenant's rows,
        // because the manifest is taken from the source: if the source was
        // already broken, the comparison agrees with it. Naming the finding as
        // a mismatch would send whoever reads this looking at the restore.
        console.error('THE RESTORED DATABASE IS NOT SOUND. Do not point the control plane')
        console.error('at it until every line below is understood:')
        for (const p of result.problems) console.error(`  ${p}`)
        process.exit(3)
      }
      console.log('it matches the backup: rows, policies, row level security, grants, audit chain')
      break
    }

    case 'drill': {
      const budget = flag(argv, 'max-restore-seconds')
      if (budget !== undefined && !(Number(budget) > 0)) {
        console.error(`--max-restore-seconds must be a positive number, not ${budget}.`)
        process.exit(2)
      }
      const result = await rehearse({
        adminUrl: required(argv, 'url'),
        outDir: required(argv, 'out'),
        targetDatabase: required(argv, 'database'),
        appPassword: flag(argv, 'app-password'),
        binDir: flag(argv, 'bin-dir'),
        maxRestoreSeconds: budget === undefined ? undefined : Number(budget),
        drop: !argv.includes('--keep'),
        log: (line) => console.log(line),
      })
      console.log('')
      console.log(`recovery time    ${result.recoveryTimeSeconds.toFixed(1)}s`)
      console.log(`backup time      ${result.backupSeconds.toFixed(1)}s`)
      console.log(`dump size        ${result.bytes} bytes`)

      // Written before the exit codes below, so a drill that failed still
      // leaves its measurement behind. The run that goes red is the one whose
      // timing somebody will want to compare against last week's.
      const report = flag(argv, 'report')
      if (report !== undefined) {
        const measured = { measuredAt: new Date().toISOString(), ...result }
        await writeFile(report, JSON.stringify(measured, null, 2) + '\n', 'utf8')
        console.log(`report           ${report}`)
      }

      if (result.problems.length > 0) {
        console.error('')
        console.error('THE DRILL FOUND PROBLEMS. This backup is not one:')
        for (const p of result.problems) console.error(`  ${p}`)
        process.exit(3)
      }
      if (result.overBudget) {
        // A separate exit code from 3, and a separate paragraph. The backup IS
        // one; it came back slower than the budget. Reporting both the same way
        // would teach whoever reads the failure that "the backup is not one"
        // sometimes means the runner was busy, and then it means nothing.
        console.error('')
        console.error(
          `THE RESTORE IS SOUND AND SLOW. It took ` +
            `${result.overBudget.seconds.toFixed(1)}s against a budget of ` +
            `${result.overBudget.budgetSeconds}s.`,
        )
        console.error('Either the restore got slower or the budget is wrong. Decide which,')
        console.error('and change the one that is wrong rather than re-running until it passes.')
        process.exit(4)
      }
      console.log('')
      console.log('the drill is sound. Record the recovery time above; it is the only')
      console.log('number the runbook is entitled to quote.')
      break
    }

    case 'create-org': {
      const result = await createOrganization({
        adminUrl: required(argv, 'url'),
        slug: required(argv, 'org'),
        name: flag(argv, 'name'),
        githubLogin: flag(argv, 'github-login'),
        dryRun: argv.includes('--dry-run'),
        operator: operatorName(),
      })

      console.log(`organization  ${result.slug}${result.orgId ? ` (${result.orgId})` : ''}`)
      console.log(`name          ${result.name}`)
      console.log(`github        ${result.githubLogin ?? 'not set'}`)
      if (!result.applied) {
        console.log('')
        console.log('DRY RUN. Nothing was written.')
        console.log('Run it again without --dry-run to apply it.')
        break
      }
      if (!result.created) {
        console.log('')
        console.log('It was already there, so nothing changed. The name and the GitHub login')
        console.log('are left exactly as they are, in case an installation has adopted it.')
        break
      }
      console.log(`audit entry   ${result.auditSeq}`)
      console.log('')
      console.log('The organization exists and has no members, which grants nobody anything.')
      console.log('Sign in through GitHub so your account exists, then:')
      console.log('')
      console.log(`  af-control-plane-backup break-glass --url <admin> --org ${result.slug} \\`)
      console.log('    --github-login <your login> --role owner --reason "first owner"')
      break
    }

    case 'sealed-tables': {
      // Which tables a re-sealing run in THIS process would move, touching no
      // database. The images' launchers are asserted against it at build time,
      // because an edition whose registration never ran looks identical to one
      // that has nothing to register until the old key is removed.
      for (const t of sealedTables()) console.log(`${t.table}\t${t.what}`)
      break
    }

    case 'reseal': {
      const keyring = keyringFrom(process.env)
      if (!keyring) {
        console.error(
          `no sealing key is configured, so nothing can be opened or re-sealed. Set ` +
            `${SEALING_KEY_ENV} or ${SEALING_KEYS_ENV} in this process's environment. They are ` +
            `deliberately not arguments: an argument is visible in ps and lands in shell history.`,
        )
        process.exit(2)
      }
      const batch = flag(argv, 'batch')
      const mode = argv.includes('--check') ? 'check' : argv.includes('--dry-run') ? 'dry run' : 'apply'
      const url = flag(argv, 'url') ?? process.env.AF_RESEAL_DATABASE_URL
      if (!url) {
        console.error(
          'no connection string. Pass --url, or set AF_RESEAL_DATABASE_URL, which is what the ' +
            'hosted reseal job does: a container app job command is not run through a shell, and ' +
            'a connection string in an argument is a database password in ps and in the revision.',
        )
        process.exit(2)
      }
      const report = await reseal({
        adminUrl: url,
        keyring,
        to: flag(argv, 'to'),
        mode,
        batchSize: batch === undefined ? undefined : Number(batch),
        includeRevoked: !argv.includes('--live-only'),
        log: (line) => console.log(line),
      })

      console.log('')
      // Versions and counts. Never a key, a plaintext or a ciphertext: this
      // output goes into a runbook, a ticket and a terminal somebody screenshots.
      console.log(`sealing keys held  ${keyring.versions().join(', ')}`)
      console.log(`re-sealing to      ${report.to}`)
      console.log(`mode               ${report.mode}`)
      console.log('')
      for (const line of describeReseal(report)) console.log(line)
      console.log('')
      console.log(`${report.seconds.toFixed(1)}s`)

      if (report.problems.length > 0) {
        console.error('')
        console.error(`${report.problems.length} ROW${report.problems.length === 1 ? '' : 'S'} COULD NOT BE OPENED.`)
        console.error('Do NOT remove any sealing key until this is zero. A row under a version')
        console.error('nothing holds is a configuration; a row that will not authenticate under a')
        console.error('version that IS held is not, and the lines above say which you have.')
        process.exit(3)
      }
      if (report.mode === 'check') {
        console.log(`every row opened, and ${report.remaining} ${report.remaining === 1 ? 'is' : 'are'} not yet at ${report.to}.`)
        if (report.remaining === 0) {
          console.log('')
          console.log('This is the state in which removing the older sealing keys is safe.')
          console.log('Remove them, restart, and run this again: it must still say the same thing.')
        }
        break
      }
      if (report.mode === 'dry run') {
        console.log('DRY RUN. Nothing was written.')
        break
      }
      if (report.remaining > 0) {
        // Not an error. Something wrote a row at an older version while this was
        // running, which is exactly what the guarded update exists to tolerate.
        console.log(`${report.remaining} row${report.remaining === 1 ? '' : 's'} still not at ${report.to}. Run it again; it is idempotent.`)
        break
      }
      console.log(`every row is sealed under ${report.to}. Run it with --check before removing the old key.`)
      break
    }

    case 'break-glass': {
      const dryRun = argv.includes('--dry-run')
      const result = await breakGlass({
        adminUrl: required(argv, 'url'),
        org: required(argv, 'org'),
        githubLogin: required(argv, 'github-login'),
        role: parseRole(required(argv, 'role')),
        reason: required(argv, 'reason'),
        dryRun,
        // Recorded rather than asked for. A prompt is a thing to script around;
        // the login name of whoever the shell belongs to is a fact, and it is
        // the one an incident review starts from.
        operator: operatorName(),
      })

      const was = result.from ?? 'not a member'
      console.log(`organization  ${result.orgSlug} (${result.orgId})`)
      console.log(`account       ${result.githubLogin}`)
      console.log(`role          ${was} -> ${result.to}`)
      if (!result.applied) {
        console.log('')
        console.log('DRY RUN. Nothing was written and no audit entry exists.')
        console.log('Run it again without --dry-run to apply it.')
        break
      }
      console.log(`audit entry   ${result.auditSeq}`)
      console.log('')
      console.log('BREAK-GLASS USED. It is in the audit log as member.break_glass and it')
      console.log('cannot be taken out. The role is marked manual, so the next membership')
      console.log('sync will not undo it; take it back by hand once GitHub works again.')
      break
    }

    case 'bootstrap-operator': {
      const result = await bootstrapOperator({
        adminUrl: required(argv, 'url'),
        email: required(argv, 'email'),
        name: required(argv, 'name'),
        password: await readPassword(),
        dryRun: argv.includes('--dry-run'),
        operator: operatorName(),
      })
      console.log(`operator      ${result.email}`)
      console.log(`name          ${result.name}`)
      console.log(`role          ${result.role} (root)`)
      if (!result.applied) {
        console.log('')
        console.log('DRY RUN. Nothing was written and no audit entry exists.')
        console.log('Run it again without --dry-run to apply it.')
        break
      }
      console.log(`audit entry   ${result.auditSeq}`)
      console.log('')
      console.log('This is the permanent root operator. It cannot be deleted, demoted or')
      console.log('suspended by anybody, including itself, which the database enforces with')
      console.log('triggers rather than only in the application. Sign in at /console/admin.')
      break
    }

    case 'set-operator-password': {
      const result = await setOperatorPassword({
        adminUrl: required(argv, 'url'),
        email: required(argv, 'email'),
        password: await readPassword(),
        dryRun: argv.includes('--dry-run'),
        operator: operatorName(),
      })
      console.log(`operator      ${result.email}`)
      console.log(`role          ${result.role}`)
      console.log(`had a password ${result.hadPassword ? 'yes' : 'no'}`)
      if (!result.applied) {
        console.log('')
        console.log('DRY RUN. Nothing was written and no audit entry exists.')
        break
      }
      console.log(`audit entry   ${result.auditSeq}`)
      if (result.hadPassword) {
        console.log('')
        console.log('A WORKING CREDENTIAL WAS REPLACED. Every session that operator held has')
        console.log('been revoked, so anybody signed in as them is signed out now.')
      }
      break
    }

    case 'leads': {
      const handle = flag(argv, 'handle')
      if (handle) {
        const result = await handleLead({
          adminUrl: required(argv, 'url'),
          id: handle,
          as: required(argv, 'as'),
          note: flag(argv, 'note'),
          operator: operatorName(),
        })
        console.log(`lead          ${result.id}`)
        console.log(`from          ${result.name} <${result.email}> at ${result.company}`)
        console.log(`marked        handled`)
        break
      }

      const leads = await listLeads({
        adminUrl: required(argv, 'url'),
        includeHandled: argv.includes('--all'),
        limit: flag(argv, 'limit') ? Number(flag(argv, 'limit')) : undefined,
      })
      if (leads.length === 0) {
        // An empty answer is two different facts and they need different next
        // steps: nobody has asked, or the form is broken and nobody would know.
        console.log(
          argv.includes('--all')
            ? 'No leads at all. Nobody has used the contact form, or it is not reaching this database.'
            : 'No unanswered leads. Run it again with --all to see the ones already dealt with.',
        )
        break
      }
      for (const lead of leads) {
        console.log(`${lead.createdAt.toISOString()}  ${lead.id}`)
        console.log(`  ${lead.name} <${lead.email}> at ${lead.company}`)
        console.log(`  seats ${lead.seats ?? 'not stated'}, from ${lead.source}`)
        if (lead.handledAt) {
          console.log(`  handled ${lead.handledAt.toISOString()}${lead.handledNote ? `: ${lead.handledNote}` : ''}`)
        }
        for (const line of lead.message.split('\n')) console.log(`  | ${line}`)
        console.log('')
      }
      console.log(`${leads.length} lead${leads.length === 1 ? '' : 's'}.`)
      break
    }

    default:
      usage()
  }
} catch (err) {
  // An argument the operator can fix is exit 2, the same as a missing flag,
  // rather than 1. At three in the morning the difference between "you typed
  // the wrong thing" and "the database refused" is most of the diagnosis.
  if (
    err instanceof ResealRefused ||
    err instanceof SealError ||
    err instanceof BreakGlassRefused ||
    err instanceof BootstrapRefused ||
    err instanceof OperatorBootstrapRefused ||
    err instanceof LeadsRefused
  ) {
    console.error(err.message)
    process.exit(2)
  }
  console.error(err instanceof Error ? err.message : String(err))
  process.exit(1)
}

/**
 * The password, from the environment or from standard input, and never from an
 * argument.
 *
 * An argument is visible in `ps` to every user on the machine, lands in the
 * shell history file, and on a CI runner is printed by any step that echoes its
 * own invocation. There is deliberately no --password flag to be tempted by.
 *
 * Standard input is read whole rather than a line at a time, and exactly one
 * trailing newline is stripped, because `echo` adds one and a password that
 * silently ends in a newline is one nobody can ever retype. Anything else that
 * looks like stray whitespace is refused further in rather than trimmed away,
 * so a person who meant to include a space is told rather than surprised.
 */
async function readPassword(): Promise<string> {
  const fromEnv = process.env.AF_ADMIN_BOOTSTRAP_PASSWORD
  if (fromEnv) return fromEnv
  if (process.stdin.isTTY) {
    console.error(
      'No password. Set AF_ADMIN_BOOTSTRAP_PASSWORD, or pipe one in:\n' +
        '  printf %s "$PASSWORD" | af-control-plane-backup bootstrap-operator ...\n' +
        'It is deliberately not an argument: an argument is visible in ps and in shell history.',
    )
    process.exit(2)
  }
  const chunks: Buffer[] = []
  for await (const chunk of process.stdin) chunks.push(Buffer.from(chunk))
  return Buffer.concat(chunks).toString('utf8').replace(/\n$/, '')
}

/** Best effort. A container with no passwd entry is not a reason to refuse. */
function operatorName(): string | undefined {
  try {
    return userInfo().username
  } catch {
    return undefined
  }
}

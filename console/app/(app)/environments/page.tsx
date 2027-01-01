"use client";

import { wordFor } from "@/lib/tone";
import { Suspense, useState, type ReactNode } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import { ago, when } from "@/lib/format";
import { mutate, query, useApi, usePages } from "@/lib/api";
import { may } from "@/lib/roles";
import { describeSetup, stillConnecting, toMerge, type RepositorySetup } from "@/lib/setup";
import { useSessionContext } from "@/components/session";
import { PlanLimit } from "@/components/PlanLimit";
import { More } from "@/components/pagination";
import {
  Badge,
  Bar,
  Button,
  Card,
  CardSkeleton,
  CellLink,
  Confirm,
  Empty,
  Field,
  LinkButton,
  Loaded,
  Page,
  Placeholder,
  Row,
  Table,
  TableSkeleton,
  TableWrap,
  Td,
  Th,
  When,
  inputClass,
  toneFor,
  type Tone,
} from "@/components/ui";

interface Repository {
  id: string;
  full_name: string;
  default_branch: string;
}

interface Runtime {
  id: string | null;
  name: string;
  provider: string | null;
  labels: string[] | null;
  note: string | null;
  created_at: string | null;
  removed_at: string | null;
  registered_by: string | null;
  registered: boolean;
  environments: string;
}

interface Environment {
  id: string;
  env_id: string;
  branch: string;
  pull_request: number | null;
  state: string;
  preview_url: string | null;
  runtime: string | null;
  golden_version: string | null;
  created_at: string;
  updated_at: string;
  expires_at: string | null;
  repository: string;
}


/** One heading and its value, in the grid the environment's facts are set in. */
function Fact({ name, children }: { name: string; children: ReactNode }) {
  return (
    // min-w-0, or a long preview address makes its grid column wider than the
    // card, and the card cuts it off without the dots.
    <div className="min-w-0">
      <dt className="text-[11px] uppercase tracking-[0.08em] text-dim">{name}</dt>
      <dd className="mt-1 break-words text-[13px] text-ink">{children}</dd>
    </div>
  );
}

const FACTS = "grid gap-x-8 gap-y-4 px-4 py-4 sm:grid-cols-2";

function TearDown({ children }: { children: ReactNode }) {
  return (
    <div className="border-t border-rule px-4 py-3">
      <p className="text-[12.5px] leading-5 text-muted">
        This asks for the app copy to be deleted. The machine running it does the deleting.
      </p>
      {children}
    </div>
  );
}

/**
 * The wait for one environment, at the height of the answer.
 *
 * This card opens above a list somebody is already looking at, when they press
 * a row in it. A shorter placeholder pushed that list down a second time when
 * the answer landed. The headings are known before it does, so they are here,
 * and the teardown block keeps the place its sentence will need.
 */
function DetailSkeleton({ teardown }: { teardown: boolean }) {
  return (
    <Placeholder>
      <dl className={FACTS}>
        {["Repository", "Branch", "Pull request", "Runs on", "Database copy", "Created", "Updated", "Expires", "State", "Preview"].map((name) => (
          <Fact key={name} name={name}>
            <span className="flex h-[1lh] items-center">
              <Bar className="h-3 w-[46%]" />
            </span>
          </Fact>
        ))}
      </dl>
      {teardown ? (
        <div className="relative">
          <div className="invisible">
            <TearDown>
              <div className="mt-3">
                <Button variant="danger">Request deletion</Button>
              </div>
            </TearDown>
          </div>
          <div className="absolute inset-0 border-t border-rule px-4 py-4">
            <Bar className="h-3 w-[72%]" />
          </div>
        </div>
      ) : null}
      <span className="sr-only" role="status">
        Loading
      </span>
    </Placeholder>
  );
}

function Detail({ envId, onClose }: { envId: string; onClose: () => void }) {
  const session = useSessionContext();
  const state = useApi<Environment>(() => query("environments.get", { envId }), [envId]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [confirming, setConfirming] = useState(false);

  const csrf = session.data?.csrfToken ?? "";
  const mayTearDown = may(session.data?.role, "environments.teardown");

  async function teardown() {
    setBusy(true);
    setError(null);
    try {
      await mutate("environments.teardown", { envId }, csrf);
      setConfirming(false);
      state.reload();
    } catch (e) {
      setError(e instanceof Error ? e.message : "That did not work.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <Card
      title={envId}
      note="The latest details for this app copy."
      actions={<Button onClick={onClose}>Close</Button>}
    >
      <Loaded state={state} skeleton={<DetailSkeleton teardown={mayTearDown} />}>
        {(env) => (
          <>
            <dl className={FACTS}>
              {[
                ["Repository", env.repository],
                ["Branch", env.branch],
                ["Pull request", env.pull_request ? `#${env.pull_request}` : "none"],
                ["Runs on", env.runtime ?? "not reported"],
                ["Database copy", env.golden_version ?? "none"],
                ["Created", `${when(env.created_at)} (${ago(env.created_at)})`],
                ["Updated", `${when(env.updated_at)} (${ago(env.updated_at)})`],
                ["Expires", env.expires_at ? when(env.expires_at) : "no expiry set"],
              ].map(([k, v]) => (
                <Fact key={k} name={k!}>{v}</Fact>
              ))}
              <Fact name="State">
                <Badge tone={toneFor(env.state)}>{wordFor(env.state)}</Badge>
              </Fact>
              {env.preview_url ? (
                <Fact name="Preview">
                  <a
                    className="block truncate underline decoration-[rgba(16,16,16,0.25)] underline-offset-4 hover:decoration-ink"
                    href={env.preview_url}
                    rel="noreferrer noopener"
                  >
                    {env.preview_url}
                  </a>
                </Fact>
              ) : null}
            </dl>

            {env.state !== "torn_down" && mayTearDown ? (
              <TearDown>
                {error && !confirming ? (
                  <p role="alert" className="mt-2 text-[12.5px] text-fail">
                    {error}
                  </p>
                ) : null}
                <div className="mt-3">
                  <Button variant="danger" busy={busy} onClick={() => setConfirming(true)}>
                    {busy ? "Requesting" : "Request deletion"}
                  </Button>
                </div>
              </TearDown>
            ) : null}
            <Confirm
              open={confirming}
              title="Delete this app copy?"
              confirmLabel="Delete it"
              busy={busy}
              error={error}
              onCancel={() => {
                if (busy) return;
                setConfirming(false);
                setError(null);
              }}
              onConfirm={() => void teardown()}
            >
              <p>
                <span className="font-mono text-ink">{envId}</span> will be deleted, with
                its containers and copied data, the next time the machine running it checks in.
              </p>
              <p>
                Nothing on GitHub is cancelled. If the app copy lives on a GitHub runner, it goes
                when the Antifailure job there ends.
              </p>
              <p>
                You cannot undo this. You can create a new app copy for{" "}
                <span className="font-medium text-ink">{env.branch}</span> afterwards.
              </p>
            </Confirm>
          </>
        )}
      </Loaded>
    </Card>
  );
}


const statusTone: Record<Tone, string> = {
  pass: "text-pass",
  warn: "text-warn",
  fail: "text-fail",
  neutral: "text-muted",
};

/**
 * Which repositories are connected and not yet checked.
 *
 * "Connected" and "checked" are different things, and the gap between them
 * used to be invisible: installing the App listed a repository here, no
 * workflow file existed in it, and no check ever ran on any pull request. The
 * App now opens a pull request that adds the file, and this is where that
 * pull request is found. One line per repository, and the card is gone once
 * every repository has the file, because at that point there is nothing to
 * get connected about.
 *
 * It is above everything else and usually has nothing to say, and nobody knows
 * which until it has answered. It used to wait in silence, so when it did have
 * something to say the whole page was pushed down by its height. Now the wait
 * is one plain card where the first card of the page will be, whichever that
 * turns out to be.
 */
function Connecting() {
  const state = useApi<RepositorySetup[]>(() => query("repositories.setup"), []);
  if (state.status === "loading") {
    return (
      <div className="mb-6">
        <CardSkeleton count={1} />
      </div>
    );
  }
  if (state.status !== "ready" || !stillConnecting(state.data)) return null;
  return (
    <div className="mb-6">
      <Card
        title="Getting connected"
        note="The App opens a pull request in each repository. Merge it to start the checks."
      >
        <ul className="divide-y divide-rule">
          {state.data.map((row) => {
            const line = describeSetup(row);
            return (
              <li key={row.id} className="px-4 py-3">
                <div className="flex flex-col gap-1 sm:flex-row sm:items-baseline sm:justify-between sm:gap-4">
                  <span className="min-w-0 truncate font-mono text-[13px] text-ink">
                    {row.repository}
                  </span>
                  {line.href ? (
                    <a
                      className="shrink-0 text-[12.5px] text-ink underline decoration-[rgba(16,16,16,0.25)] underline-offset-4 hover:decoration-ink"
                      href={line.href}
                      rel="noreferrer noopener"
                    >
                      {line.label}
                    </a>
                  ) : (
                    // Text rather than a Badge: the badge is uppercase and
                    // tracked, and "Needs Contents: write on the App
                    // installation" set that way is a shout, not a status.
                    <span className={`shrink-0 text-[12.5px] ${statusTone[line.tone]}`}>{line.label}</span>
                  )}
                </div>
                {line.detail ? (
                  <p className="mt-1.5 max-w-[64ch] text-[12px] leading-5 text-muted">{line.detail}</p>
                ) : null}
              </li>
            );
          })}
        </ul>
      </Card>
    </div>
  );
}

/** What the control plane found out about a repository before anybody asked
 *  it for anything. `unknown` is GitHub not having answered, and renders as
 *  nothing: a warning nobody can act on is worse than silence. */
type Readiness =
  | { status: "ready" }
  | { status: "blocked"; cause: string; message: string }
  | { status: "unknown" };

/**
 * What would stop this repository, said before the button is pressed.
 *
 * The failure it replaces was found at the worst possible moment: fill in the
 * form, press the button, and only then learn that the App holds no permission
 * to start a workflow. Nothing it reports is caused by anything in the form and
 * every one of them was already true when the page loaded.
 *
 * It does not disable the button. The check can be out of date by the width of
 * whatever the person just did on GitHub, and a form that refuses to submit
 * because of a stale read is worse than one that tries and reports.
 */
function Blocked({ repository }: { repository: string }) {
  const state = useApi<Readiness>(
    () => query("environments.readiness", { repository }),
    [repository],
  );
  const setups = useApi<RepositorySetup[]>(() => query("repositories.setup"), []);
  if (state.status !== "ready" || state.data.status !== "blocked" || setups.status === "loading") return null;
  // The pull request the App opened adds the missing file. Asking for the same
  // file by hand beside it gives two instructions for one step.
  const merge = state.data.cause === "workflow-missing" && setups.status === "ready"
    ? toMerge(setups.data, repository) : null;
  if (merge) {
    return (
      <p role="status" className="mt-2.5 text-[12px] leading-5 text-warn">
        <a className="underline underline-offset-4" href={merge.url} rel="noreferrer noopener">
          Merge pull request #{merge.number}
        </a>{" "}
        first. It adds the workflow that starts app copies.
      </p>
    );
  }
  return (
    <p role="status" className="mt-2.5 text-[12px] leading-5 text-warn">
      {state.data.message}
    </p>
  );
}

/**
 * Asking for an environment.
 *
 * The control plane does not bring one up. It dispatches a run of the
 * repository's own workflow, in the repository, on the branch named here, and
 * the engine does the work in the customer's CI where their database and their
 * credentials already are. So the button says what actually happens rather than
 * "Create": nothing appears in the table below until the engine reports it, and
 * a screen that claimed otherwise would show an environment that does not exist.
 */
function Create({ onRequested }: { onRequested: () => void }) {
  const session = useSessionContext();
  const repositories = useApi<Repository[]>(
    () => query("repositories.list", { includeArchived: false }),
    [],
  );
  const [repository, setRepository] = useState("");
  const [branch, setBranch] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [asked, setAsked] = useState<string | null>(null);
  const csrf = session.data?.csrfToken ?? "";

  return (
    <Card
      title="Start an app copy"
      note="Starts the GitHub workflow in your repository."
    >
      <Loaded state={repositories} skeleton={<TableSkeleton rows={1} cols={3} />}>
        {(repos) =>
          repos.length === 0 ? (
            <Empty
              title="No repositories connected"
              action={
                <div className="flex flex-wrap justify-center gap-2">
                  {session.data?.githubAppInstallUrl ? (
                    <LinkButton href={session.data.githubAppInstallUrl} variant="secondary">
                      Connect a GitHub repository
                    </LinkButton>
                  ) : null}
                  <LinkButton href="/cli" variant="secondary">
                    Start from your terminal
                  </LinkButton>
                </div>
              }
            >
              Install the GitHub App on a repository, then merge the pull request it opens. To
              try Antifailure on your machine first, start from your terminal.
            </Empty>
          ) : (
            <form
              className="px-4 py-4"
              onSubmit={async (e) => {
                e.preventDefault();
                const repo = repository || repos[0]!.full_name;
                setBusy(true);
                setError(null);
                setAsked(null);
                try {
                  const answer = await mutate<{ ref: string }>(
                    "environments.create",
                    { repository: repo, ...(branch.trim() ? { branch: branch.trim() } : {}) },
                    csrf,
                  );
                  setAsked(`Asked GitHub to run the workflow on ${answer.ref}.`);
                  onRequested();
                } catch (err) {
                  setError(err instanceof Error ? err.message : "That did not work.");
                } finally {
                  setBusy(false);
                }
              }}
            >
              {/* The hint sits under the row, not in a Field: inside one it
                  makes that cell taller and items-end lifts its input clear of
                  the select beside it. */}
              <div className="grid gap-3 sm:grid-cols-[2fr_2fr_auto] sm:items-end">
                <Field label="Repository">
                  <select
                    className={inputClass}
                    value={repository || repos[0]!.full_name}
                    onChange={(e) => setRepository(e.target.value)}
                  >
                    {repos.map((r) => (
                      <option key={r.id} value={r.full_name}>
                        {r.full_name}
                      </option>
                    ))}
                  </select>
                </Field>
                <Field label="Branch">
                  <input
                    className={inputClass}
                    value={branch}
                    onChange={(e) => setBranch(e.target.value)}
                    placeholder="main"
                  />
                </Field>
                <Button type="submit" variant="primary" busy={busy}>
                  {busy ? "Starting" : "Start"}
                </Button>
              </div>
              {error ? (
                <>
                  <p role="alert" className="mt-2.5 text-[12px] leading-5 text-fail">
                    {error}
                  </p>
                  <PlanLimit message={error} />
                </>
              ) : (
                <>
                  <p role={asked ? "status" : undefined} className="mt-2.5 text-[12px] leading-5 text-dim">
                    {asked ?? "Leave empty to use the default branch. The app copy appears below when it starts."}
                  </p>
                  <Blocked repository={repository || repos[0]!.full_name} />
                </>
              )}
            </form>
          )
        }
      </Loaded>
    </Card>
  );
}

/**
 * The runtime registry, against what is actually running.
 *
 * Two kinds of row, and the second is the reason this is a screen rather than a
 * settings list: a runtime somebody registered, and a runtime an environment is
 * reporting that nobody registered. The second is an environment running
 * somewhere the organization never agreed to, which is worth seeing and is
 * invisible in a table of what was registered.
 *
 * Registering a name changes nothing about where anything runs. The engine
 * decides that from the manifest in the repository, and the control plane holds
 * no credential for any runtime and never reaches one.
 */
function Runtimes() {
  const session = useSessionContext();
  const state = useApi<Runtime[]>(() => query("runtimes.list", { includeRemoved: false }), []);
  const csrf = session.data?.csrfToken ?? "";
  const mayManage = may(session.data?.role, "runtimes.manage");
  const [name, setName] = useState("");
  const [provider, setProvider] = useState("local");
  const [busy, setBusy] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [removing, setRemoving] = useState<Runtime | null>(null);

  async function act(key: string, run: () => Promise<unknown>) {
    setBusy(key);
    setError(null);
    try {
      await run();
      state.reload();
    } catch (e) {
      setError(e instanceof Error ? e.message : "That did not work.");
    } finally {
      setBusy(null);
    }
  }

  return (
    <Card
      title="Where app copies run" note="Machines and clusters your team has named, and how many app copies run on each."
      actions={
        error ? (
          <span role="alert" className="min-w-0 max-w-[46ch] break-words text-left text-[12px] leading-4 text-fail sm:text-right">
            {error}
          </span>
        ) : null
      }
    >
      {mayManage ? (
        <form
          className="border-b border-rule px-4 py-4"
          onSubmit={(e) => {
            e.preventDefault();
            if (!name.trim()) return;
            void act("register", async () => {
              await mutate("runtimes.register", { name: name.trim(), provider, labels: [] }, csrf);
              setName("");
            });
          }}
        >
          <div className="grid gap-3 sm:grid-cols-[2fr_1fr_auto] sm:items-end">
            <Field label="Name">
              <input
                className={inputClass}
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="eu-cluster"
                required
              />
            </Field>
            <Field label="Provider">
              <select
                className={inputClass}
                value={provider}
                onChange={(e) => setProvider(e.target.value)}
              >
                <option value="local">local</option>
                <option value="kubernetes">kubernetes</option>
              </select>
            </Field>
            <Button type="submit" busy={busy === "register"}>
              {busy === "register" ? "Adding" : "Add"}
            </Button>
          </div>
          <p className="mt-2.5 text-[12px] leading-5 text-dim">
            Lower case letters, digits and hyphens. This only saves a name. antifailure.yaml decides where app copies run.
          </p>
        </form>
      ) : null}

      <Loaded state={state} skeleton={<TableSkeleton rows={2} cols={4} />}>
        {(rows) =>
          rows.length === 0 ? (
            <Empty title="No places yet">
              A place appears here after an app copy reports where it ran.
            </Empty>
          ) : (
            <TableWrap>
              <Table>
                <thead>
                  <tr>
                    <Th>Place</Th>
                    <Th>Provider</Th>
                    <Th>Labels</Th>
                    <Th numeric>App copies</Th>
                    <Th>State</Th>
                    {mayManage ? <Th>Registration</Th> : null}
                  </tr>
                </thead>
                <tbody>
                  {rows.map((r) => (
                    <Row key={`${r.name}-${r.registered}`}>
                      <Td mono>{r.name}</Td>
                      <Td label="Provider">{r.provider ?? "not reported"}</Td>
                      <Td label="Labels">{r.labels?.length ? r.labels.join(", ") : "--"}</Td>
                      <Td label="App copies" numeric>
                        {Number(r.environments).toLocaleString()}
                      </Td>
                      <Td label="State">
                        {r.registered ? (
                          <Badge tone="pass">registered</Badge>
                        ) : (
                          <Badge tone="warn">not registered</Badge>
                        )}
                      </Td>
                      {mayManage ? (
                        <Td label="Registration">
                          {r.registered ? (
                            <Button
                              variant="danger"
                              busy={busy === r.name}
                              onClick={() => setRemoving(r)}
                            >
                              Remove
                            </Button>
                          ) : (
                            <Button
                              busy={busy === r.name}
                              onClick={() =>
                                void act(r.name, () =>
                                  mutate(
                                    "runtimes.register",
                                    { name: r.name, provider: "local", labels: [] },
                                    csrf,
                                  ),
                                )
                              }
                            >
                              Register
                            </Button>
                          )}
                        </Td>
                      ) : null}
                    </Row>
                  ))}
                </tbody>
              </Table>
            </TableWrap>
          )
        }
      </Loaded>
      <Confirm
        open={removing !== null}
        title={`Remove ${removing?.name ?? "this place"}?`}
        confirmLabel="Remove it"
        busy={busy !== null}
        onCancel={() => setRemoving(null)}
        onConfirm={async () => {
          const r = removing;
          if (!r) return;
          await act(r.name, () => mutate("runtimes.remove", { name: r.name }, csrf));
          setRemoving(null);
        }}
      >
        <p>
          This removes the name{" "}
          <span className="font-mono text-ink">{removing?.name}</span>. App copies already
          running there keep running, and it stays in this list while they do.
        </p>
        <p>You can add the same name again.</p>
      </Confirm>
    </Card>
  );
}

function Environments() {
  const session = useSessionContext();
  const params = useSearchParams();
  const router = useRouter();
  const selected = params.get("env");
  const state = usePages<Environment>(
    async (cursor) => {
      const page = await query<{ environments: Environment[]; nextCursor: string | null }>(
        "environments.list",
        { limit: 50, ...(cursor === null ? {} : { cursor }) },
      );
      return { rows: page.environments, next: page.nextCursor };
    },
    [],
  );

  return (
    <Page
      title="App copies"
      lede="An app copy is a temporary copy of your app, made to test a change. Newest first."
    >
      {selected ? (
        <div className="mb-6">
          <Detail envId={selected} onClose={() => router.push("/environments")} />
        </div>
      ) : null}

      <Connecting />

      {may(session.data?.role, "environments.create") ? (
        <div className="mb-6">
          <Create onRequested={state.reload} />
        </div>
      ) : null}

      <Card title="All app copies">
        <Loaded state={state} skeleton={<TableSkeleton rows={6} cols={5} />}>
          {(data) =>
            data.length === 0 ? (
              <Empty
                title="No app copies yet"
                action={
                  <LinkButton href="/cli" variant="secondary">
                    Run your first check
                  </LinkButton>
                }
              >
                Your app copies appear here. Follow the command line guide to start the first
                one.
              </Empty>
            ) : (
              <>
              <TableWrap>
                <Table>
                  <thead>
                    <tr>
                      <Th>App copy</Th>
                      <Th>Repository</Th>
                      <Th>Branch</Th>
                      <Th>State</Th>
                      <Th>Created</Th>
                    </tr>
                  </thead>
                  <tbody>
                    {data.map((env) => (
                      <Row
                        key={env.id}
                        onClick={() => router.push(`/environments?env=${encodeURIComponent(env.env_id)}`)}
                      >
                        <Td mono>
                          <CellLink href={`/environments?env=${encodeURIComponent(env.env_id)}`}>
                            {env.env_id}
                          </CellLink>
                        </Td>
                        <Td label="Repository">{env.repository}</Td>
                        <Td label="Branch">
                          {env.branch}
                          {env.pull_request ? (
                            <span className="ml-1.5 text-dim">#{env.pull_request}</span>
                          ) : null}
                        </Td>
                        <Td label="State">
                          <Badge tone={toneFor(env.state)}>{wordFor(env.state)}</Badge>
                        </Td>
                        <Td label="Created">
                          <When value={env.created_at} />
                        </Td>
                      </Row>
                    ))}
                  </tbody>
                </Table>
              </TableWrap>
              <More
                shown={data.length}
                noun={{ one: "app copy", many: "app copies" }}
                hasMore={state.hasMore}
                busy={state.busy}
                error={state.moreError}
                onMore={state.more}
              />
              </>
            )
          }
        </Loaded>
      </Card>

      <div className="mt-6">
        {state.status === "ready" && state.data.length === 0 ? (
          <details>
            <summary className="cursor-pointer rounded-md px-1 py-3 text-[13px] font-medium text-muted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ink">
              Optional: name the places where app copies run
            </summary>
            <div className="mt-3"><Runtimes /></div>
          </details>
        ) : <Runtimes />}
      </div>
    </Page>
  );
}

export default function EnvironmentsPage() {
  return (
    <Suspense fallback={<Page title="App copies"><TableSkeleton /></Page>}>
      <Environments />
    </Suspense>
  );
}

"use client";

import { Suspense, useEffect, useRef, useState } from "react";
import { saidWrong } from "@/lib/action-error";
import { WithRepository } from "@/components/RepositoryPicker";
import { Fact, Said } from "@/components/exits";
import { useSessionContext } from "@/components/session";
import { ApiError, mutate, query, useApi } from "@/lib/api";
import {
  channelName,
  lastMessage,
  onClock,
  refusedFields,
  runNote,
  runResult,
  workflowNames,
  type AlertSettings,
  type Channel,
} from "@/lib/alertshapes";
import { may } from "@/lib/roles";
import {
  afterSave,
  changedMeanwhile,
  fieldsOf,
  isSettled,
  savedOf,
  savedSentence,
  seenBy,
  typed,
  untouched,
  type TimerFields,
} from "@/lib/timerform";
import {
  Badge,
  Button,
  Card,
  CardSkeleton,
  Confirm,
  CopyButton,
  Empty,
  Field,
  Loaded,
  Machine,
  Page,
  Row,
  Table,
  TableWrap,
  Td,
  Th,
  When,
  inputClass,
  selectClass,
} from "@/components/ui";

type Note = { tone: "ok" | "bad"; text: string } | null;

/** What to say beside the fields, and under `form` what belongs to none of them. */
type Refused = Record<string, string>;

function refusedBy(err: unknown): Refused {
  const message = saidWrong(err);
  return refusedFields(message) ?? { form: message };
}

const fullSelect = `mt-1.5 w-full ${selectClass}`;

/* -------------------------------------------------------------------------
 * The timer
 * ---------------------------------------------------------------------- */

function timeZones(current: string): string[] {
  const all = Intl.supportedValuesOf("timeZone");
  return [...new Set(["UTC", current, ...all])];
}

function TimerCard({
  settings,
  csrf,
  mayEdit,
  onChanged,
}: {
  settings: AlertSettings;
  csrf: string;
  mayEdit: boolean;
  onChanged: () => void;
}) {
  const { timer, repository, runs } = settings;
  const saved = savedOf(timer);
  const fields = fieldsOf(saved, Intl.DateTimeFormat().resolvedOptions().timeZone);
  const [draft, setDraft] = useState(untouched);
  const [busy, setBusy] = useState<"save" | "off" | null>(null);
  const [said, setSaid] = useState<string | null>(null);
  const [refused, setRefused] = useState<Refused>({});
  const newest = useRef(settings);
  newest.current = settings;
  // The settings that were on the page when a save was answered. Until newer ones
  // are here, what is on the page is older than the form and is no news.
  const [older, setOlder] = useState<AlertSettings | null>(null);
  const form = { ...fields, ...draft.mine };
  const settled = isSettled(draft, saved);
  const choose = older !== settings && !settled && changedMeanwhile(draft, saved);
  useEffect(() => {
    if (!settled) return;
    setDraft(untouched);
    // A save can arrive and its answer be lost. Then the next try is refused, and
    // what is saved is what this person typed all the same.
    setRefused(({ form: _, ...fields }) => fields);
  }, [settled]);

  const set = (part: Partial<TimerFields>) => {
    setDraft((d) => typed(d, saved, part));
    setSaid(null);
    setRefused((r) => Object.fromEntries(Object.entries(r).filter(([field]) => !(field in part) && field !== "form")));
  };

  async function act(what: "save" | "off", work: () => Promise<void>) {
    setBusy(what);
    setSaid(null);
    setRefused({});
    try {
      await work();
      onChanged();
    } catch (err) {
      setRefused(refusedBy(err));
      // Somebody else saved. The reload brings what, and the choice with it.
      if (err instanceof ApiError && err.code === "CONFLICT") onChanged();
    } finally {
      setBusy(null);
    }
  }

  const save = () =>
    act("save", async () => {
      const seen = seenBy(draft, saved);
      // Without a timer the form shows a proposal, and pressing the button takes it.
      if (saved === null) setDraft({ mine: form, seen });
      const asked = { ...form, workflows: workflowNames(form.workflows) };
      const { timeZone } = await mutate<{ timeZone: string }>(
        "alerts.setTimer",
        { ...asked, repository, seen },
        csrf,
      );
      // The server's spelling of the zone, which is the one that comes back.
      asked.timeZone = timeZone;
      setDraft((d) => afterSave(d, form, asked));
      setOlder(newest.current);
      setSaid(timer ? "Saved." : "The timer is on.");
    });
  const turnOff = () =>
    act("off", async () => {
      await mutate("alerts.removeTimer", { repository }, csrf);
      setDraft(untouched);
      setSaid("The timer is off.");
    });

  return (
    <Card
      title="Checks on a timer"
      note={`Runs your tasks on ${settings.defaultBranch} once a day, in your own GitHub Actions.`}
    >
      <div className="space-y-5 px-4 py-4">
        <dl className="grid grid-cols-1 gap-4 sm:grid-cols-3">
          <Fact label="Next run">
            {timer ? onClock(timer.nextAt, timer.timeZone) : "The timer is off"}
          </Fact>
          {timer && !mayEdit ? <Fact label="Time zone">{timer.timeZone.replaceAll("_", " ")}</Fact> : null}
          {timer && !mayEdit ? (
            <Fact label="Tasks">
              <span className="whitespace-normal [overflow-wrap:anywhere]">
                {timer.workflows.length === 0 ? "All of them" : timer.workflows.join(", ")}
              </span>
            </Fact>
          ) : null}
        </dl>

        {mayEdit ? (
          <form
            className="space-y-4"
            onSubmit={(e) => {
              e.preventDefault();
              void save();
            }}
          >
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
              <Field
                label="Time"
                error={refused.time}
                hint="If Antifailure is down then, the run starts up to six hours late. After that it waits for the next day."
              >
                <input
                  type="time"
                  required
                  value={form.time}
                  onChange={(e) => set({ time: e.target.value })}
                  className={inputClass}
                />
              </Field>
              <Field label="Time zone" error={refused.timeZone}>
                <select
                  value={form.timeZone}
                  onChange={(e) => set({ timeZone: e.target.value })}
                  className={fullSelect}
                >
                  {timeZones(form.timeZone).map((zone) => (
                    <option key={zone} value={zone}>
                      {zone.replaceAll("_", " ")}
                    </option>
                  ))}
                </select>
              </Field>
              <Field
                label="Tasks"
                error={refused.workflows}
                hint={
                  settings.knownWorkflows.length > 0
                    ? `Leave it empty for all, or name some: ${settings.knownWorkflows.slice(0, 4).join(", ")}.`
                    : "Leave it empty for all, or name some with commas between."
                }
              >
                <input
                  value={form.workflows}
                  onChange={(e) => set({ workflows: e.target.value })}
                  className={inputClass}
                  placeholder="All"
                  autoComplete="off"
                />
              </Field>
              <Field
                label="Workflow file"
                error={refused.workflowFile}
                hint="Its name in the folder .github/workflows."
              >
                <input
                  required
                  value={form.workflowFile}
                  onChange={(e) => set({ workflowFile: e.target.value })}
                  className={inputClass}
                  autoComplete="off"
                  spellCheck={false}
                />
              </Field>
            </div>
            {choose ? (
              <div className="space-y-3 rounded-md border border-rule bg-paper px-3 py-3" role="alert">
                <p className="text-[13px] leading-5 text-ink [overflow-wrap:anywhere]">
                  Somebody changed this timer after you opened it. {savedSentence(saved)} Your changes are still
                  in the form and are not saved.
                </p>
                <div className="flex flex-wrap gap-2">
                  <Button
                    onClick={() => {
                      setDraft(untouched);
                      setRefused({});
                    }}
                  >
                    Use what is saved
                  </Button>
                  <Button
                    onClick={() => {
                      setDraft((d) => ({ ...d, seen: saved }));
                      setRefused({});
                    }}
                  >
                    Keep my changes
                  </Button>
                </div>
              </div>
            ) : null}
            <div className="flex flex-wrap items-center gap-3">
              <Button
                type="submit"
                variant="primary"
                // Also when nothing was changed. The timer starts its runs for the person
                // who saved it last, and when that person may not any more, another one
                // has to save the same timer again.
                disabled={choose || busy !== null}
                busy={busy === "save"}
              >
                {timer ? "Save" : "Turn on"}
              </Button>
              {timer ? (
                <Button disabled={busy !== null} busy={busy === "off"} onClick={() => void turnOff()}>
                  Turn off
                </Button>
              ) : null}
              {refused.form && !choose ? <Said tone="bad">{refused.form}</Said> : null}
              {said ? <Said tone="ok">{said}</Said> : null}
            </div>
          </form>
        ) : (
          <p className="text-[12px] leading-5 text-dim">An owner or an admin can change this.</p>
        )}
      </div>

      {runs.length > 0 ? (
        <div className="border-t border-rule">
          <TableWrap>
            <Table>
              <thead>
                <tr>
                  <Th>Due</Th>
                  <Th>Result</Th>
                  <Th>Note</Th>
                </tr>
              </thead>
              <tbody>
                {runs.map((run) => {
                  const result = runResult(run);
                  return (
                    <Row key={run.id}>
                      <Td>
                        <When value={run.dueAt} />
                      </Td>
                      <Td label="Result">
                        <span className="whitespace-nowrap">
                          <Badge tone={result.tone}>{result.word}</Badge>
                        </span>
                      </Td>
                      <Td label="Note" className="text-muted">
                        <span className="[overflow-wrap:anywhere]">{runNote(run)}</span>
                      </Td>
                    </Row>
                  );
                })}
              </tbody>
            </Table>
          </TableWrap>
        </div>
      ) : null}
    </Card>
  );
}

/* -------------------------------------------------------------------------
 * Where results go
 * ---------------------------------------------------------------------- */

/** A signing secret nobody has said they copied. The server tells it once. */
interface Secret {
  id: string;
  repository: string;
  address: string;
  value: string;
}

interface Added {
  id: string;
  signingSecret: string | null;
  host: string | null;
  last4: string | null;
}

interface Member {
  user_id: string;
  github_login: string;
  name: string | null;
}

const ADDRESS = {
  slack: { label: "Address of the incoming webhook", placeholder: "https://hooks.slack.com/services/..." },
  webhook: { label: "Address", placeholder: "https://example.com/antifailure" },
} as const;

function AddChannel({
  settings,
  csrf,
  onAdded,
}: {
  settings: AlertSettings;
  csrf: string;
  onAdded: (secret: Secret | null) => void;
}) {
  const [kind, setKind] = useState<Channel["kind"]>("slack");
  const [address, setAddress] = useState("");
  const [userId, setUserId] = useState("");
  const [branch, setBranch] = useState("");
  const [busy, setBusy] = useState(false);
  const [refused, setRefused] = useState<Refused>({});
  const members = useApi<{ members: Member[] }>(() => query("members.list", { limit: 200 }), []);
  const people = members.data?.members ?? [];
  const cannot =
    kind === "mail"
      ? settings.canSendMail
        ? null
        : "This installation cannot send mail. Whoever runs it has to set AF_MAIL_FROM."
      : settings.canStoreAddress
        ? null
        : "This installation cannot keep an address safely. Whoever runs it has to set AF_PROVIDER_KEY_SECRET.";

  return (
    <form
      className="-mt-px space-y-4 border-t border-rule px-4 py-4"
      onSubmit={async (e) => {
        e.preventDefault();
        setBusy(true);
        setRefused({});
        try {
          const added = await mutate<Added>(
            "alerts.addChannel",
            {
              repository: settings.repository,
              kind,
              ...(kind === "mail" ? { userId } : { address: address.trim() }),
              ...(branch.trim() ? { branch: branch.trim() } : {}),
            },
            csrf,
          );
          setAddress("");
          setUserId("");
          setBranch("");
          onAdded(
            added.signingSecret === null
              ? null
              : {
                  id: added.id,
                  repository: settings.repository,
                  address: channelName({ ...added, kind, person: null }),
                  value: added.signingSecret,
                },
          );
        } catch (err) {
          const said = refusedBy(err);
          // What the server says about the place itself belongs beside the place.
          const place = err instanceof ApiError && ["BAD_REQUEST", "CONFLICT"].includes(err.code) && said.form;
          setRefused(place ? { [kind === "mail" ? "userId" : "address"]: place } : said);
        } finally {
          setBusy(false);
        }
      }}
    >
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <Field label="Send results to">
          <select
            value={kind}
            onChange={(e) => {
              setKind(e.target.value as Channel["kind"]);
              setRefused({});
            }}
            className={fullSelect}
          >
            <option value="slack">Slack</option>
            <option value="webhook">A webhook</option>
            <option value="mail">Mail</option>
          </select>
        </Field>
        <div className="lg:col-span-2">
          {kind === "mail" ? (
            <Field
              label="Person"
              error={members.status === "error" ? "The members did not load." : refused.userId}
            >
              <select
                required
                value={userId}
                onChange={(e) => setUserId(e.target.value)}
                className={fullSelect}
              >
                <option value="" disabled>
                  Choose a member
                </option>
                {people.map((m) => (
                  <option key={m.user_id} value={m.user_id}>
                    {m.name ? `${m.name} (${m.github_login})` : m.github_login}
                  </option>
                ))}
              </select>
            </Field>
          ) : (
            <Field label={ADDRESS[kind].label} error={refused.address} hint="Kept encrypted. It is not shown again.">
              <input
                type="url"
                required
                value={address}
                onChange={(e) => setAddress(e.target.value)}
                className={inputClass}
                placeholder={ADDRESS[kind].placeholder}
                autoComplete="off"
                spellCheck={false}
              />
            </Field>
          )}
        </div>
        <Field label="Branch" error={refused.branch}>
          <input
            value={branch}
            onChange={(e) => setBranch(e.target.value)}
            className={inputClass}
            placeholder={settings.defaultBranch}
            autoComplete="off"
            spellCheck={false}
          />
        </Field>
      </div>
      <div className="flex flex-wrap items-center gap-3">
        <Button type="submit" variant="primary" disabled={cannot !== null} busy={busy}>
          Add
        </Button>
        {(cannot ?? refused.form) ? <Said tone="bad">{cannot ?? refused.form}</Said> : null}
      </div>
    </form>
  );
}

function ChannelsCard({
  settings,
  csrf,
  mayEdit,
  secrets,
  onSecret,
  onCopied,
  onChanged,
}: {
  settings: AlertSettings;
  csrf: string;
  mayEdit: boolean;
  secrets: Secret[];
  onSecret: (secret: Secret) => void;
  onCopied: (id: string) => void;
  onChanged: () => void;
}) {
  const [removing, setRemoving] = useState<Channel | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [said, setSaid] = useState<Note>(null);

  async function test(channel: Channel) {
    setBusy(channel.id);
    setSaid(null);
    try {
      await mutate("alerts.testChannel", { id: channel.id }, csrf);
      setSaid({ tone: "ok", text: "A test message is on its way. It leaves within half a minute." });
      onChanged();
    } catch (err) {
      setSaid({ tone: "bad", text: saidWrong(err) });
    } finally {
      setBusy(null);
    }
  }

  async function remove(channel: Channel) {
    setBusy(channel.id);
    setError(null);
    try {
      await mutate("alerts.removeChannel", { id: channel.id }, csrf);
      setRemoving(null);
      onCopied(channel.id);
      setSaid({ tone: "ok", text: "Removed." });
      onChanged();
    } catch (err) {
      setError(saidWrong(err));
    } finally {
      setBusy(null);
    }
  }

  return (
    <Card
      title="Who is told"
      note="One message when a check starts to fail, one when it is good again, and one when a run on the timer did not start, never reported, stopped early, or left a task or a data rule without an answer."
    >
      {settings.channels.length === 0 ? (
        <Empty title="Nobody is told yet">
          {mayEdit
            ? "Add a Slack channel, a webhook or a person below."
            : "An owner or an admin can add a Slack channel, a webhook or a person."}
        </Empty>
      ) : (
        <TableWrap>
          <Table>
            <thead>
              <tr>
                <Th>Where</Th>
                <Th>Branch</Th>
                <Th>Last message</Th>
                {mayEdit ? (
                  <Th>
                    <span className="sr-only">Actions</span>
                  </Th>
                ) : null}
              </tr>
            </thead>
            <tbody>
              {settings.channels.map((channel) => {
                const last = lastMessage(channel);
                return (
                  <Row key={channel.id}>
                    <Td>
                      <span className="[overflow-wrap:anywhere]">{channelName(channel)}</span>
                    </Td>
                    <Td label="Branch" mono>
                      {channel.branch ?? settings.defaultBranch}
                    </Td>
                    <Td label="Last message">
                      <span className="flex flex-wrap items-center gap-2">
                        <Badge tone={last.tone}>{last.word}</Badge>
                        {channel.lastMessage ? (
                          <span className="text-[12px] text-dim">
                            <When value={channel.lastMessage.at} />
                          </span>
                        ) : null}
                      </span>
                      {channel.lastMessage?.error ? (
                        <span className="mt-1 block text-[12px] leading-5 text-muted [overflow-wrap:anywhere]">
                          {channel.lastMessage.error}
                        </span>
                      ) : null}
                    </Td>
                    {mayEdit ? (
                      <Td>
                        <span className="flex gap-2 sm:flex-col lg:flex-row lg:justify-end">
                          <Button busy={busy === channel.id} onClick={() => void test(channel)}>
                            Send a test
                          </Button>
                          <Button
                            variant="danger"
                            onClick={() => {
                              setError(null);
                              setRemoving(channel);
                            }}
                          >
                            Remove
                          </Button>
                        </span>
                      </Td>
                    ) : null}
                  </Row>
                );
              })}
            </tbody>
          </Table>
        </TableWrap>
      )}
      {said ? (
        <div className="px-4 py-3">
          <Said tone={said.tone}>{said.text}</Said>
        </div>
      ) : null}

      {secrets.map((secret) => (
        <div key={secret.id} className="space-y-3 border-t border-rule px-4 py-4" role="status">
          <p className="text-[13px] font-medium text-ink">Copy the signing secret now. It is not shown again.</p>
          <p className="text-[12px] leading-5 text-muted [overflow-wrap:anywhere]">
            It is for {secret.address}
            {secret.repository === settings.repository ? "" : `, of ${secret.repository}`}.
          </p>
          <Machine>{secret.value}</Machine>
          <div className="flex flex-wrap gap-2">
            <CopyButton value={secret.value} said="Signing secret copied to the clipboard" />
            <Button onClick={() => onCopied(secret.id)}>I have it</Button>
          </div>
        </div>
      ))}

      {mayEdit ? (
        <AddChannel
          settings={settings}
          csrf={csrf}
          onAdded={(made) => {
            if (made) onSecret(made);
            setSaid({ tone: "ok", text: "Added. Send a test to see it arrive." });
            onChanged();
          }}
        />
      ) : null}

      <Confirm
        open={removing !== null}
        title="Stop sending results there?"
        confirmLabel="Remove"
        busy={busy !== null}
        error={error}
        onCancel={() => setRemoving(null)}
        onConfirm={() => removing && void remove(removing)}
      >
        <p>
          {removing ? channelName(removing) : ""} will get no more messages, and what is waiting to be
          sent there is dropped.
          {removing && removing.kind !== "mail" ? " To add it again you need the address." : ""}
        </p>
      </Confirm>
    </Card>
  );
}

function Alerts({ repository }: { repository: string }) {
  const session = useSessionContext().data;
  const state = useApi<AlertSettings>(() => query("alerts.get", { repository }), [repository]);
  const mayEdit = may(session?.role, "organization.settings");
  const csrf = session?.csrfToken ?? "";
  // Held here, so that another repository in the list above does not take it away.
  const [secrets, setSecrets] = useState<Secret[]>([]);
  return (
    <Loaded state={state} framed skeleton={<CardSkeleton count={2} />}>
      {(settings) => (
        <div className="space-y-6">
          <TimerCard
            key={repository}
            settings={settings}
            csrf={csrf}
            mayEdit={mayEdit}
            onChanged={state.reload}
          />
          <ChannelsCard
            key={repository}
            settings={settings}
            csrf={csrf}
            mayEdit={mayEdit}
            secrets={secrets}
            onSecret={(secret) => setSecrets((all) => [...all, secret])}
            onCopied={(id) => setSecrets((all) => all.filter((s) => s.id !== id))}
            onChanged={state.reload}
          />
        </div>
      )}
    </Loaded>
  );
}

export default function AlertsPage() {
  return (
    <Suspense>
      <Page
        title="Alerts"
        lede="Run your checks once a day, and hear when one breaks."
      >
        <WithRepository why="A timer and its alerts belong to a repository.">
          {(repository) => <Alerts repository={repository} />}
        </WithRepository>
      </Page>
    </Suspense>
  );
}

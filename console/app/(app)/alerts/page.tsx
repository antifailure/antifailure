"use client";

import { Suspense, useState } from "react";
import { WithRepository } from "@/components/RepositoryPicker";
import { Fact, Said, saidWrong } from "@/components/exits";
import { useSessionContext } from "@/components/session";
import { mutate, query, useApi } from "@/lib/api";
import {
  channelName,
  lastMessage,
  onClock,
  runNote,
  runResult,
  workflowNames,
  type AlertSettings,
  type Channel,
} from "@/lib/alertshapes";
import { may } from "@/lib/roles";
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
  const saved = {
    time: timer?.time ?? "02:30",
    timeZone: timer?.timeZone ?? Intl.DateTimeFormat().resolvedOptions().timeZone,
    workflows: timer?.workflows.join(", ") ?? "",
    workflowFile: timer?.workflowFile ?? "antifailure.yml",
  };
  const [form, setForm] = useState(saved);
  const [busy, setBusy] = useState<"save" | "off" | null>(null);
  const [said, setSaid] = useState<Note>(null);
  const set = (part: Partial<typeof form>) => setForm((f) => ({ ...f, ...part }));
  const asked = (of: typeof form) => JSON.stringify({ ...of, workflows: workflowNames(of.workflows) });
  const changed = timer === null || asked(form) !== asked(saved);

  async function act(what: "save" | "off", work: () => Promise<unknown>, done: string) {
    setBusy(what);
    setSaid(null);
    try {
      await work();
      setSaid({ tone: "ok", text: done });
      onChanged();
    } catch (err) {
      setSaid({ tone: "bad", text: saidWrong(err) });
    } finally {
      setBusy(null);
    }
  }

  return (
    <Card
      title="Checks on a timer"
      note={`Runs your workflows on ${settings.defaultBranch} once a day, in your own GitHub Actions.`}
    >
      <div className="space-y-5 px-4 py-4">
        <dl className="grid grid-cols-1 gap-4 sm:grid-cols-3">
          <Fact label="Next run">
            {timer ? onClock(timer.nextAt, timer.timeZone) : "The timer is off"}
          </Fact>
          {timer && !mayEdit ? <Fact label="Time zone">{timer.timeZone}</Fact> : null}
          {timer && !mayEdit ? (
            <Fact label="Workflows">
              {timer.workflows.length === 0 ? "All of them" : timer.workflows.join(", ")}
            </Fact>
          ) : null}
        </dl>

        {mayEdit ? (
          <form
            className="space-y-4"
            onSubmit={(e) => {
              e.preventDefault();
              void act(
                "save",
                () =>
                  mutate(
                    "alerts.setTimer",
                    { ...form, repository, workflows: workflowNames(form.workflows) },
                    csrf,
                  ),
                timer ? "Saved." : "The timer is on.",
              );
            }}
          >
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
              <Field label="Time">
                <input
                  type="time"
                  required
                  value={form.time}
                  onChange={(e) => set({ time: e.target.value })}
                  className={inputClass}
                />
              </Field>
              <Field label="Time zone">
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
                label="Workflows"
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
              <Field label="Workflow file" hint="In .github/workflows of the repository.">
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
            <div className="flex flex-wrap items-center gap-3">
              <Button type="submit" variant="primary" disabled={!changed || busy !== null} busy={busy === "save"}>
                {timer ? "Save" : "Turn on"}
              </Button>
              {timer ? (
                <Button
                  disabled={busy !== null}
                  busy={busy === "off"}
                  onClick={() =>
                    void act("off", () => mutate("alerts.removeTimer", { repository }, csrf), "The timer is off.")
                  }
                >
                  Turn off
                </Button>
              ) : null}
              {said ? <Said tone={said.tone}>{said.text}</Said> : null}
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
  onAdded: (signingSecret: string | null) => void;
}) {
  const [kind, setKind] = useState<Channel["kind"]>("slack");
  const [address, setAddress] = useState("");
  const [userId, setUserId] = useState("");
  const [branch, setBranch] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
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
        setError(null);
        try {
          const added = await mutate<{ signingSecret: string | null }>(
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
          setBranch("");
          onAdded(added.signingSecret);
        } catch (err) {
          setError(saidWrong(err));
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
              setError(null);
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
            <Field label="Person" error={members.status === "error" ? "The members did not load." : null}>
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
            <Field label={ADDRESS[kind].label} hint="Kept encrypted. It is not shown again.">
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
        <Field label="Branch">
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
        {(cannot ?? error) ? <Said tone="bad">{cannot ?? error}</Said> : null}
      </div>
    </form>
  );
}

function ChannelsCard({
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
  const [secret, setSecret] = useState<string | null>(null);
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
      note="One message when a check starts to fail, one when it is good again, and one when a run on the timer did not happen."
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

      {secret ? (
        <div className="space-y-3 border-t border-rule px-4 py-4" role="status">
          <p className="text-[13px] font-medium text-ink">Copy the signing secret now. It is not shown again.</p>
          <Machine>{secret}</Machine>
          <div className="flex flex-wrap gap-2">
            <CopyButton value={secret} said="Signing secret copied to the clipboard" />
            <Button onClick={() => setSecret(null)}>I have it</Button>
          </div>
        </div>
      ) : null}

      {mayEdit ? (
        <AddChannel
          settings={settings}
          csrf={csrf}
          onAdded={(made) => {
            setSecret(made);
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

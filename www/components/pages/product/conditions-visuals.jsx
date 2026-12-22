import { Chip, Connector, Frame, Node, RULES } from '@/components/pages/product/primitives';

/*
 * The three capability diagrams that stand where Neon's Lakebase page plays
 * its branching, restore and agents animations. Each is the Antifailure
 * mechanism the paragraph above it describes, drawn flat and still.
 */

const Canvas = ({ children, label }) => (
  <figure className={`border border-[#e3e5e4] bg-[#f7f7f5] p-10 xl:p-8 md:p-4 ${RULES}`}>
    <figcaption className="sr-only">{label}</figcaption>
    {children}
  </figure>
);
const Flow = ({ children }) => (
  <div className="grid grid-cols-[minmax(0,1fr)_3rem_minmax(0,1fr)_3rem_minmax(0,1fr)_3rem_minmax(0,1.15fr)] items-center xl:grid-cols-[minmax(0,1fr)_2rem_minmax(0,1fr)_2rem_minmax(0,1fr)_2rem_minmax(0,1.15fr)] md:grid-cols-1">
    {children}
  </div>
);

export const StateVisual = () => (
  <Canvas label="Antifailure copies production Postgres, masks it, scans the copy, and gives each pull request its own database.">
    <Flow>
      <Node title="Production Postgres" sub="read only" />
      <Connector />
      <Node title="Masking" sub="replaces personal data" tone="mint" />
      <Connector />
      <Node title="Scanner" sub="looks for leaks in a sample" tone="mint" />
      <Connector />
      <Frame label="Masked copy" note="ready to use">
        <ul className="flex flex-col gap-2">
          {['test-email', 'test-social'].map((name) => (
            <li className="flex items-center justify-between gap-2 border border-[#c4ccc8] bg-white px-3 py-2" key={name}>
              <span className="font-mono text-[12px] text-[#0c0d0d]">{name}</span>
              <Chip>database</Chip>
            </li>
          ))}
          <li className="font-mono text-[12px] text-[#5b5f68]">one for each pull request</li>
        </ul>
      </Frame>
    </Flow>

    <div className="mt-8 grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)] gap-6 border-t border-[#dcdde0] pt-6 md:mt-6 md:grid-cols-1 md:gap-4">
      <div className="min-w-0 border border-[#c4ccc8] bg-white">
        <div className="grid grid-cols-3 border-b border-[#e1e3e2] bg-[#f7f7f5] px-4 py-2 font-mono text-[12px] text-[#5b5f68]">
          <span>customers</span>
          <span>email</span>
          <span>card</span>
        </div>
        {['row 1', 'row 2', 'row 3'].map((row) => (
          <div className="grid grid-cols-3 items-center border-b border-[#eef0ef] px-4 py-2 last:border-0" key={row}>
            <span className="font-mono text-[12px] text-[#4b4e55]">{row}</span>
            <span><Chip>masked</Chip></span>
            <span><Chip>masked</Chip></span>
          </div>
        ))}
      </div>
      <div className="flex min-w-0 flex-col justify-center gap-3">
        <p className="text-[17px] leading-snug tracking-extra-tight text-[#0c0d0d]">
          One customer, one fake customer.
        </p>
        <p className="text-[15px] leading-normal tracking-extra-tight text-[#4b4e55]">
          The same customer gets the same fake name in every table, so your joins still work.
        </p>
        <div className="flex flex-wrap gap-1.5">
          <Chip tone="ink">scan passed</Chip>
          <Chip tone="line">failed copies are blocked</Chip>
        </div>
      </div>
    </div>
  </Canvas>
);

const HOSTS = [
  { host: 'api.stripe.com', mode: 'mock', tone: 'mint' },
  { host: 'your email provider', mode: 'capture', tone: 'mint' },
  { host: 'object storage', mode: 'emulate', tone: 'mint' },
  { host: 'everything else', mode: 'block', tone: 'red' },
];

const MODES = ['block', 'allow', 'sandbox', 'capture', 'mock', 'emulate', 'synth'];

export const EgressVisual = () => (
  <Canvas label="Every outside call goes through a gateway. It follows your rule for each host and blocks the rest.">
    <div className="grid grid-cols-[minmax(0,1fr)_3rem_minmax(0,0.9fr)_3rem_minmax(0,1.4fr)] items-center xl:grid-cols-[minmax(0,1fr)_2rem_minmax(0,0.9fr)_2rem_minmax(0,1.4fr)] md:grid-cols-1">
      <Frame label="Twin" note="closed network">
        <div className="flex flex-col gap-2">
          <Node title="web" sub="built from the PR" tone="mint" />
          <Node title="worker" sub="background job" tone="mint" />
        </div>
      </Frame>
      <Connector label="DNS" />
      <div className="border border-[#0c0d0d] bg-white px-4 py-4">
        <p className="text-[16px] tracking-extra-tight text-[#0c0d0d]">Gateway</p>
        <p className="mt-1 font-mono text-[12px] text-[#5b5f68]">checks every outside call</p>
        <div className="mt-3 flex items-center gap-2 border-t border-[#e1e3e2] pt-3">
          <Chip tone="red">live key refused</Chip>
        </div>
      </div>
      <Connector />
      <ul className="flex min-w-0 flex-col gap-2">
        {HOSTS.map(({ host, mode, tone }) => (
          <li
            className="flex items-center justify-between gap-3 border border-[#c4ccc8] bg-white px-4 py-2.5"
            key={host}
          >
            <span className="min-w-0 truncate font-mono text-[12px] text-[#0c0d0d]">{host}</span>
            <Chip tone={tone}>{mode}</Chip>
          </li>
        ))}
      </ul>
    </div>

    <div className="mt-8 flex flex-wrap items-center gap-x-4 gap-y-3 border-t border-[#dcdde0] pt-6 md:mt-6">
      <span className="font-mono text-[12px] text-[#5b5f68]">Seven modes, one per host</span>
      <ul className="flex flex-wrap gap-1.5">
        {MODES.map((mode) => (
          <li key={mode}>
            <Chip tone={mode === 'block' ? 'ink' : 'line'}>{mode}</Chip>
          </li>
        ))}
      </ul>
    </div>
  </Canvas>
);

const VERDICTS = [
  ['pass', 'mint'],
  ['fail', 'red'],
  ['flaky', 'line'],
  ['blocked', 'line'],
  ['unverified', 'line'],
];

export const AgentsVisual = () => (
  <Canvas label="A workflow written as a sentence in the manifest, run by an agent in a real browser, answered with a verdict and its evidence.">
    <div className="grid grid-cols-[minmax(0,1fr)_3rem_minmax(0,1fr)] items-stretch xl:grid-cols-[minmax(0,1fr)_2rem_minmax(0,1fr)] md:grid-cols-1">
      <div className="min-w-0 border border-[#c4ccc8] bg-white">
        <div className="flex h-9 items-center justify-between border-b border-[#c4ccc8] bg-[#f7f7f5] px-4">
          <span className="font-mono text-[12px] text-[#303236]">antifailure.yaml</span>
          <span className="font-mono text-[12px] text-[#5b5f68]">workflows</span>
        </div>
        <dl className="flex flex-col gap-3 px-4 py-4 font-mono text-[12px] leading-relaxed">
          <div className="flex gap-2">
            <dt className="shrink-0 text-[#5b5f68]">name:</dt>
            <dd className="min-w-0 break-words text-[#0c0d0d]">read-the-spend-by-customer</dd>
          </div>
          <div className="flex gap-2">
            <dt className="shrink-0 text-[#5b5f68]">persona:</dt>
            <dd className="text-[#0c0d0d]">visitor</dd>
          </div>
          <div>
            <dt className="text-[#5b5f68]">description:</dt>
            <dd className="mt-1 border-l-2 border-[#285d49] bg-[#d5ebe0]/50 px-3 py-2 font-sans text-[15px] leading-snug tracking-extra-tight text-[#0c0d0d]">
              As a visitor, open the orders page and check that Katherine Johnson is in the table.
            </dd>
          </div>
          <div className="flex gap-2">
            <dt className="shrink-0 text-[#5b5f68]">expect:</dt>
            <dd className="text-[#0c0d0d]">&quot;Katherine Johnson&quot;</dd>
          </div>
        </dl>
      </div>

      <Connector label="run" />

      <div className="flex min-w-0 flex-col border border-[#0c0d0d] bg-white">
        <div className="border-b border-[#e1e3e2] px-4 py-3.5">
          <p className="text-[16px] tracking-extra-tight text-[#0c0d0d]">Agent runner</p>
          <p className="mt-1 font-mono text-[12px] text-[#5b5f68]">
            uses a real browser
          </p>
        </div>
        <div className="border-b border-[#e1e3e2] px-4 py-3.5">
          <p className="font-mono text-[12px] text-[#5b5f68]">signs in with</p>
          <div className="mt-2 flex flex-wrap gap-1.5">
            {['password', 'magic link', 'one time code', 'TOTP'].map((item) => (
              <Chip key={item} tone="line">
                {item}
              </Chip>
            ))}
          </div>
        </div>
        <div className="border-b border-[#e1e3e2] px-4 py-3.5">
          <p className="font-mono text-[12px] text-[#5b5f68]">answers</p>
          <div className="mt-2 flex flex-wrap gap-1.5">
            {VERDICTS.map(([verdict, tone]) => (
              <Chip key={verdict} tone={tone}>
                {verdict}
              </Chip>
            ))}
          </div>
        </div>
        <div className="mt-auto px-4 py-3.5">
          <p className="font-mono text-[12px] text-[#5b5f68]">what you get</p>
          <p className="mt-1.5 text-[15px] tracking-extra-tight text-[#0c0d0d]">
            A video and the steps to repeat it.
          </p>
        </div>
      </div>
    </div>
  </Canvas>
);

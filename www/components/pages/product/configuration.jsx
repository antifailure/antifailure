import Container from '@/components/shared/container';
import SectionLabel from '@/components/shared/section-label';

/*
 * Neon's shared Configuration section (label, heading, a code window on the
 * left and a ruled list on the right), with the commands and MCP tools from
 * Antifailure's README in place of the Data API.
 */

const LINES = [
  ['af init', 'reads your repo, writes antifailure.yaml'],
  ['af up', 'database branch, built services, sealed network'],
  ['af test', 'agents run your workflows, verdicts with evidence'],
  ['af down', 'every resource it created, gone'],
  null,
  ['claude mcp add antifailure -- af mcp', null],
];

const ITEMS = [
  {
    title: 'rehearse_migration_safety',
    description:
      'Applies the branch’s pending migrations to a throwaway branch of a masked copy of production and reports slow statements, rewritten tables, and locks with their durations.',
  },
  {
    title: 'inspect_egress_firewall',
    description:
      'What the environment may reach, what it reached, and whether containment held. Read only.',
  },
  {
    title: 'No way to weaken a run',
    description:
      'No argument on any tool can disable sanitization, widen the egress policy, lower a threshold, or skip the rehearsal. Unknown fields are refused.',
  },
];

const Configuration = () => (
  <section
    className="bg-[#f7f7f5] pt-30 pb-40 safe-paddings text-[#0c0d0d] xl:pt-24 xl:pb-32 lg:pt-20 lg:pb-24 md:pt-16 md:pb-20"
    id="mcp"
    aria-labelledby="af-product-mcp-heading"
  >
    <Container size="1344">
      <SectionLabel theme="black">MCP</SectionLabel>
      <h2
        className="mt-5 max-w-256 text-[3.25rem] leading-none tracking-tighter xl:text-[2.75rem] lg:text-4xl md:text-[2rem]"
        id="af-product-mcp-heading"
      >
        Your coding agent can run it, and cannot weaken it.
      </h2>

      <div className="mt-12 grid grid-cols-[minmax(0,7fr)_minmax(0,6fr)] items-end gap-x-24 border-t border-[#dcdde0] pt-8 xl:gap-x-12 lg:grid-cols-1 lg:gap-y-10 lg:border-t-0 lg:pt-0 md:mt-8">
        <div className="min-w-0 bg-[#eeeeec] px-10 py-8 xl:px-6 md:p-3">
          <figure className="overflow-hidden border border-[#d5d7d6] bg-white">
            <figcaption className="relative flex h-12 items-center justify-center border-b border-[#e1e3e2] bg-[#fafafa] px-5 text-base leading-dense tracking-tight text-[#303236]">
              <div className="absolute left-4.5 flex gap-3 xl:gap-2" aria-hidden="true">
                <span className="size-3 rounded-full bg-[#FF5A48] xl:size-2.5" />
                <span className="size-3 rounded-full bg-[#dcdde0] xl:size-2.5" />
                <span className="size-3 rounded-full bg-[#39A57D] xl:size-2.5" />
              </div>
              terminal
            </figcaption>
            <pre className="m-0 overflow-x-auto py-8 md:whitespace-pre-wrap font-mono text-base leading-normal tracking-tighter md:py-5 md:text-sm">
              <code>
                {LINES.map((line, i) =>
                  line ? (
                    <span className="mx-8 block md:mx-4" key={i}>
                      <span className="text-[#33bf00]">$ </span>
                      <span className="text-[#0c0d0d]">{line[0]}</span>
                      {line[1] && (
                        <span className="block pl-4 text-[#6b6f76] md:text-[13px]"># {line[1]}</span>
                      )}
                    </span>
                  ) : (
                    <span className="block h-4" key={i} />
                  )
                )}
              </code>
            </pre>
          </figure>
        </div>

        <ul className="divide-y divide-[#dcdde0]">
          {ITEMS.map(({ title, description }) => (
            <li
              className="grid grid-cols-[minmax(0,3fr)_minmax(0,5.5fr)] gap-x-8 py-6 first:pt-0 last:pb-0 xl:grid-cols-[minmax(0,2fr)_minmax(0,3fr)] xl:gap-x-6 lg:grid-cols-[14rem_minmax(0,1fr)] md:grid-cols-1 md:gap-y-3"
              key={title}
            >
              <h3
                className={
                  title.includes('_')
                    ? 'font-mono text-[15px] leading-snug font-medium tracking-tight'
                    : 'text-lg leading-snug font-medium tracking-tight'
                }
              >
                {title.split('_').map((part, i, parts) => (
                  <span key={part}>
                    {part}
                    {i < parts.length - 1 && (
                      <>
                        _<wbr />
                      </>
                    )}
                  </span>
                ))}
              </h3>
              <p className="pt-0.5 text-base leading-snug tracking-extra-tight text-gray-new-40">
                {description}
              </p>
            </li>
          ))}
        </ul>
      </div>
    </Container>
  </section>
);

export default Configuration;

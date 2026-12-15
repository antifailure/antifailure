import Link from "next/link";
import { PageHero, PageSection, PageShell } from "@/components/pages/kit";
import { STATS } from "./agentrail-facts";

const CASE_STUDIES = [
  {
    href: "/case-studies/agentrail",
    label: "Agentrail",
    title: "About 7,000 commits in four weeks.",
    body:
      "Agentrail runs Antifailure across an open source package and a closed source product. It caught migration errors between the two before they shipped.",
  },
] as const;

export function CaseStudiesHubPage() {
  return (
    <PageShell>
      <PageHero
        path="/case-studies"
        eyebrow="Case studies"
        title="Teams that test the change before it ships."
        lead="How engineering teams use Antifailure on their own repositories, with the numbers they gave us and the problems they ran into along the way."
      />

      <PageSection>
        <ul className="space-y-8 max-md:space-y-6" aria-label="Case studies">
          {CASE_STUDIES.map((cs) => (
            <li key={cs.href}>
              <Link
                prefetch={false}
                href={cs.href}
                className="group block min-w-0 overflow-hidden rounded-[12px] border border-black/12 bg-white p-10 max-md:p-6 transition-colors hover:bg-[#f7f7f5]"
              >
                <div className="grid grid-cols-1 lg:grid-cols-12 gap-x-8 lg:gap-x-16">
                  <div className="lg:col-span-7 min-w-0">
                    <span className="font-mono text-[11px] tracking-extra-tight text-gray-new-50">
                      {cs.label}
                    </span>
                    <span className="block mt-2 text-[28px] leading-tight tracking-extra-tight text-black max-md:text-[22px]">
                      {cs.title}
                    </span>
                    <p className="mt-2 max-w-[560px] text-[15px] leading-6 tracking-extra-tight text-gray-new-40">
                      {cs.body}
                    </p>
                    <span className="mt-4 inline-flex items-center gap-1 text-[13px] tracking-extra-tight text-gray-new-50 transition-colors group-hover:text-black">
                      Read the case study
                      <svg
                        className="size-4 shrink-0 transition-transform group-hover:translate-x-0.5"
                        viewBox="0 0 24 24"
                        fill="none"
                        stroke="currentColor"
                        strokeWidth="2"
                        strokeLinecap="round"
                        strokeLinejoin="round"
                        aria-hidden="true"
                      >
                        <path d="M5 12h14M12 5l7 7-7 7" />
                      </svg>
                    </span>
                  </div>
                  <div className="mt-8 lg:mt-0 lg:col-span-5 lg:border-l lg:border-black/12 lg:pl-8">
                    <dl className="space-y-0" aria-label="Key figures">
                      {STATS.map((stat, index) => (
                        <div
                          key={stat.label}
                          className={index === 0 ? "pb-5" : "border-t border-black/12 py-5"}
                        >
                          <dt className="font-title text-[32px] leading-none tracking-tighter text-black tabular-nums">
                            {stat.value}
                          </dt>
                          <dd className="mt-1 text-[14px] leading-5 tracking-extra-tight text-gray-new-40">
                            {stat.label}
                          </dd>
                        </div>
                      ))}
                    </dl>
                  </div>
                </div>
              </Link>
            </li>
          ))}
        </ul>
      </PageSection>
    </PageShell>
  );
}
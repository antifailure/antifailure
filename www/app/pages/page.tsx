import Link from "next/link";
import type { Metadata } from "next";
import { builtAuthoredPage, builtAuthoredPages } from "@/lib/authored-pages";
import { PageHero, PageSection, PageShell } from "@/components/pages/kit";
import { pageMetadata } from "@/lib/seo";
import { pageTitle } from "@/lib/site";

const authored = builtAuthoredPages().filter((page) => page.kind === "page").flatMap((page) => {
  const entry = builtAuthoredPage(page.path);
  return entry ? [entry] : [];
});

export const metadata: Metadata = authored.length ? pageMetadata("/pages") : {
  title: { absolute: pageTitle("Pages") }, robots: { index: false, follow: false },
};

export default function PagesIndex() {
  return <PageShell>
    <PageHero path={authored.length ? "/pages" : undefined} title="From the Antifailure team." lead="Guides and explanations from the people building Antifailure." actions={null} />
    <PageSection className="pt-0 xl:pt-0 md:pt-0">
      {authored.length ? (
        <ol className="border-t border-gray-new-90">
          {authored.map(({ page, content }) => (
            <li key={page.path} className="border-b border-gray-new-90">
              <Link href={page.path} prefetch={false} className="group block py-8 md:py-6">
                <h2 className="font-title text-[32px] leading-tight font-medium tracking-extra-tight text-balance text-[#0c0d0d] group-hover:underline group-hover:decoration-[#0c0d0d]/25 group-hover:underline-offset-4 lg:text-[28px] md:text-2xl">
                  {content.title}
                </h2>
                <p className="mt-3 max-w-[65ch] text-lg leading-normal tracking-extra-tight text-gray-new-30 md:text-base">{content.description}</p>
              </Link>
            </li>
          ))}
        </ol>
      ) : (
        <div className="border-t border-gray-new-90 pt-8">
          <p className="max-w-[65ch] text-lg leading-normal tracking-extra-tight text-gray-new-30 md:text-base">
            More guides will appear here as they are published. For now, read the{" "}
            <Link href="/blog" prefetch={false} className="text-[#0c0d0d] underline decoration-[#0c0d0d]/25 underline-offset-4 transition-colors duration-200 hover:decoration-[#0c0d0d]">Writing</Link>{" "}
            or explore the{" "}
            <a href="/docs" className="text-[#0c0d0d] underline decoration-[#0c0d0d]/25 underline-offset-4 transition-colors duration-200 hover:decoration-[#0c0d0d]">documentation</a>.
          </p>
        </div>
      )}
    </PageSection>
  </PageShell>;
}

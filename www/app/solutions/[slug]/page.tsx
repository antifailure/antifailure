import type { Metadata } from "next";
import { notFound } from "next/navigation";
import { SiteLayout } from "@/components/layout/SiteLayout";
import { VERTICALS, getVertical } from "@/components/pages/solutions/data";
import VerticalPage from "@/components/pages/solutions/vertical";
import { PageJsonLd } from "@/lib/jsonld";
import { pageMetadata } from "@/lib/seo";
import { pageTitle } from "@/lib/site";

// Titles and descriptions come from lib/routes.ts through pageMetadata, the
// same registry the sitemap, the markdown twins and check-seo read, so the
// use-case content in data.js carries no metadata of its own to drift from it.
export const dynamicParams = false;

export function generateStaticParams() {
  return VERTICALS.map(({ slug }) => ({ slug }));
}

export async function generateMetadata({
  params,
}: {
  params: Promise<{ slug: string }>;
}): Promise<Metadata> {
  const { slug } = await params;
  if (!getVertical(slug)) return { title: pageTitle("Use cases") };
  return pageMetadata(`/solutions/${slug}`);
}

export default async function Page({ params }: { params: Promise<{ slug: string }> }) {
  const { slug } = await params;
  const vertical = getVertical(slug);
  if (!vertical) notFound();
  return (
    <SiteLayout overlay={false}>
      <PageJsonLd path={`/solutions/${slug}`} />
      <VerticalPage vertical={vertical} />
    </SiteLayout>
  );
}

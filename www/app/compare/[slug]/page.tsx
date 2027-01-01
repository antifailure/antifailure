import { notFound } from "next/navigation";
import { SiteLayout } from "@/components/layout/SiteLayout";
import ComparisonPage from "@/components/pages/compare/comparison";
import { TOOLS, comparisonOf } from "@/lib/compare";
import { PageJsonLd } from "@/lib/jsonld";
import { pageMetadata } from "@/lib/seo";

export const dynamicParams = false;

export function generateStaticParams() {
  return TOOLS.map(({ slug }) => ({ slug }));
}

type Props = { params: Promise<{ slug: string }> };

export async function generateMetadata({ params }: Props) {
  return pageMetadata(`/compare/${(await params).slug}`);
}

export default async function Page({ params }: Props) {
  const { slug } = await params;
  const tool = TOOLS.find((one) => one.slug === slug);
  if (!tool) notFound();
  return (
    <SiteLayout overlay={false}>
      <PageJsonLd path={`/compare/${slug}`} />
      <ComparisonPage tool={tool} comparison={comparisonOf(slug)} />
    </SiteLayout>
  );
}

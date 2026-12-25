import type { Metadata } from "next";
import { pageContentKey } from "@antifailure/website";
import { CmsText } from "@/components/cms/Editable";
import { BlogMeta } from "@/components/cms/BlogMeta";
import { notFound } from "next/navigation";
import { SiteLayout } from "@/components/layout/SiteLayout";
import ArticleLayout from "@/components/pages/blog/article-layout";
import { coverOf } from "@/components/pages/blog/covers";
import { withHeadingIds } from "@/components/pages/blog/data";
import MoreArticles from "@/components/pages/blog/more-articles";
import TableOfContents from "@/components/pages/blog/table-of-contents";
import { POSTS, POSTS_BY_DATE, getPost, getSourcePost, postModified } from "@/lib/blog";
import { PageJsonLd, PostJsonLd } from "@/lib/jsonld";
import { OG_IMAGE, SITE_NAME, absoluteUrl, pageTitle } from "@/lib/site";

export function generateStaticParams() {
  return POSTS.map((post) => ({ slug: post.slug }));
}

export async function generateMetadata({
  params,
}: {
  params: Promise<{ slug: string }>;
}): Promise<Metadata> {
  const { slug } = await params;
  const post = getPost(slug);
  if (!post) return {};

  const url = absoluteUrl(`/blog/${post.slug}`);

  return {
    title: { absolute: pageTitle(post.title) },
    description: post.dek,
    alternates: {
      canonical: url,
      types: {
        "text/markdown": `${url}.md`,
        "application/rss+xml": absoluteUrl("/blog/rss.xml"),
      },
    },
    robots: {
      index: true,
      follow: true,
      googleBot: {
        index: true,
        follow: true,
        "max-image-preview": "large",
        "max-snippet": -1,
        "max-video-preview": -1,
      },
    },
    openGraph: {
      // `article`, not `website`. It is what carries the published time into a
      // link preview and tells an aggregator this is a dated piece rather than
      // a page that has always been there.
      type: "article",
      siteName: SITE_NAME,
      locale: "en_US",
      url,
      title: post.title,
      description: post.dek,
      publishedTime: post.published,
      modifiedTime: postModified(post),
      authors: [SITE_NAME],
      tags: [...post.tags],
      images: [{ url: OG_IMAGE.url, width: OG_IMAGE.width, height: OG_IMAGE.height, alt: OG_IMAGE.alt }],
    },
    twitter: {
      card: "summary_large_image",
      title: post.title,
      description: post.dek,
      images: [OG_IMAGE.url],
    },
  };
}

export default async function PostPage({ params }: { params: Promise<{ slug: string }> }) {
  const { slug } = await params;
  const post = getPost(slug);
  if (!post) notFound();
  const source = getSourcePost(slug) ?? post;
  const sectionId = `page-blog-${post.slug}`;

  // The body is authored as real semantic HTML rather than a markdown blob,
  // which is what lets an answer engine lift a single section cleanly. Each h2
  // gets an id here so the aside can link to it.
  const { body, toc } = withHeadingIds(post.body);

  // The next two posts, so a reader who finished one has somewhere to go and
  // every post has at least two internal links pointing out of it.
  const others = POSTS_BY_DATE.filter((p) => p.slug !== post.slug)
    .slice(0, 2)
    .map(({ slug: s, title, published, tags }) => ({ slug: s, title, published, tags }));

  return (
    <SiteLayout overlay={false}>
      {/* Both, because they describe different things. PostJsonLd is the
          article; PageJsonLd is the page it is served at and the trail back to
          the blog that the back link above the title draws. */}
      <PageJsonLd path={`/blog/${post.slug}`} />
      <PostJsonLd post={post} />

      <ArticleLayout
        cover={coverOf(post.slug)}
        backHref="/blog"
        backLabel="Blog"
        category={post.tags[0]}
        title={<CmsText cmsKey={pageContentKey(`/blog/${post.slug}`, "title")} label="Article title" sectionId={sectionId} defaultValue={source.title} />}
        description={<CmsText cmsKey={pageContentKey(`/blog/${post.slug}`, "description")} label="Article introduction" sectionId={sectionId} defaultValue={source.dek} />}
        meta={<BlogMeta slug={post.slug} published={source.published} updated={source.updated} tags={source.tags} summary={source.summary} />}
        aside={<TableOfContents items={toc} />}
        footer={others.length > 0 ? <MoreArticles posts={others} /> : null}
      >
        {body}
      </ArticleLayout>
    </SiteLayout>
  );
}

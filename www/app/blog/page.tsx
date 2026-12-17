import { pageContentKey } from "@antifailure/website";
import { CmsText } from "@/components/cms/Editable";
import { SiteLayout } from "@/components/layout/SiteLayout";
import BlogHeader from "@/components/pages/blog/blog-header";
import BlogIndex from "@/components/pages/blog/blog-index";
import { CATEGORIES } from "@/components/pages/blog/data";
import { POSTS_BY_DATE, getSourcePost } from "@/lib/blog";
import { PageJsonLd } from "@/lib/jsonld";
import { pageMetadata } from "@/lib/seo";

export const metadata = pageMetadata("/blog");

export default function BlogIndexPage() {
  // Only what a card shows goes to the client; the post bodies stay on the
  // server. The title and dek stay CMS fields, so an edit made in the editor
  // shows on the index as well as on the post, and Reset returns to the
  // source copy rather than to whatever the last build baked in.
  const posts = POSTS_BY_DATE.map((post) => ({
    slug: post.slug,
    published: post.published,
    tags: post.tags,
    title: (
      <CmsText
        cmsKey={pageContentKey(`/blog/${post.slug}`, "title")}
        label={`${post.slug} title`}
        sectionId="page-blog"
        defaultValue={getSourcePost(post.slug)?.title ?? post.title}
      />
    ),
    dek: (
      <CmsText
        cmsKey={pageContentKey(`/blog/${post.slug}`, "description")}
        label={`${post.slug} description`}
        sectionId="page-blog"
        defaultValue={getSourcePost(post.slug)?.dek ?? post.dek}
      />
    ),
  }));

  return (
    <SiteLayout overlay={false}>
      <PageJsonLd path="/blog" />
      <BlogIndex header={<BlogHeader />} posts={posts} categories={CATEGORIES} />
    </SiteLayout>
  );
}

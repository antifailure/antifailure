import { coverOf } from '@/components/pages/blog/covers';
import { formatDate } from '@/components/pages/blog/utils';
import { Shot } from '@/components/home/stack/Shot';
import { Board, Go, StackPage, Top } from '@/components/stack/kit';

const Post = ({ slug, title, dek, published }) => (
  <article className="cell fit">
    <div>
      <h2>
        <a href={`/blog/${slug}`}>{title}</a>
      </h2>
      <p className="cell-text">{dek}</p>
      <p className="more">
        <time dateTime={published}>{formatDate(published)}</time>
      </p>
    </div>
    <Shot first name={coverOf(slug)} sizes="(max-width: 860px) 88vw, 460px" />
  </article>
);

const Feed = () => (
  <article className="cell fit">
    <div>
      <h2>Get the next one.</h2>
      <p className="cell-text">Add our feed to your reader app, and new posts show up there.</p>
      <p className="more">
        {/* A plain anchor: the feed is a file, not a route to prefetch. */}
        <a href="/blog/rss.xml">Follow by RSS</a>
      </p>
    </div>
    <Shot first name="blogBook" sizes="(max-width: 860px) 88vw, 460px" />
  </article>
);

const BlogIndex = ({ posts }) => {
  const cells = [...posts.map((post) => <Post key={post.slug} {...post} />), <Feed key="feed" />];
  const rows = [];
  for (let i = 0; i < cells.length; i += 2) rows.push(cells.slice(i, i + 2));
  return (
    <StackPage>
      <Top
        title="How to change an app without breaking it."
        lead="What we learned about testing changes, written down so you can use it with or without Antifailure."
        actions={
          <Go line to="/changelog">
            See what is new
          </Go>
        }
      >
        <Board>
          {rows.map((row) => (
            <div className="two posts" key={row[0].key}>
              {row}
            </div>
          ))}
        </Board>
      </Top>
    </StackPage>
  );
};

export default BlogIndex;

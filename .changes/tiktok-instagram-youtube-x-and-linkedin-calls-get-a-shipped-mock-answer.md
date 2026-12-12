# added

A pipeline that publishes to social platforms can run in an environment with no
real account behind it.

Five packs ship and each host is detected from the application's dependencies
or its environment variable names, with a default of `mock`: TikTok's Content
Posting API (creator query, direct and inbox upload, status, token, user), the
Instagram Graph API (container create, resumable upload, status, publish,
publishing limit), YouTube Data API uploads (resumable session, final video
resource, list, thumbnails), X API v2 (post, chunked media upload, users) and
LinkedIn (posts, video and image upload, userinfo). Ids are synthetic, a
publish returns an id, and a status poll says the work is finished.

An upload to any of them is read to the end and kept nowhere. `af net log` shows
how many bytes arrived and their media type.

A shape the provider's public documentation does not show is not shipped, so a
request for it is refused with a skeleton rather than answered with a guess.
Each pack names its limits and its unverified items in its description.

Mock packs gain `header.NAME`, `param.NAME` and `prefix:` conditions, `{query.NAME}`
and `{num:PREFIX}` placeholders, and every request value written into a response
is now escaped, so a value with a quote in it can no longer add a field to the
JSON it is written into.

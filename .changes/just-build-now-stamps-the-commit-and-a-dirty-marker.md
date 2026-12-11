# fixed

`just build` left `af version` showing commit "none", so a run could not say which source it had used.

`just build` now stamps the 12 character commit, the commit date and a `-dirty` suffix when tracked files have uncommitted changes, the same fields the release build stamps. The version itself stays `dev` so a local build never reads as a release.

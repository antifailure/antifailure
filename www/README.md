# Website

The marketing site at [antifailure.dev](https://antifailure.dev). It is a static export.

```
cd www
npm install
cp .env.example .env.local
npm run dev
```

The `/docs` pages are a separate site, built from `docs/` in the repository root.
Sign-in happens on the control plane, not here: `/signin` sends people to
`app.antifailure.dev`.

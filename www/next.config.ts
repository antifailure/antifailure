import type { NextConfig } from "next";
import path from "node:path";

const isDev = process.env.NODE_ENV !== "production";

const nextConfig: NextConfig = {
  reactStrictMode: true,
  outputFileTracingRoot: path.resolve(__dirname, ".."),
  transpilePackages: ["@antifailure/website"],
  turbopack: {
    root: path.resolve(__dirname, ".."),
    // Icons named *.inline.svg are imported as React components so they take
    // currentColor and a className. Every other SVG stays a plain file URL.
    // prefixIds keeps two icons on one page from sharing a gradient or clip
    // id, and the viewBox stays so an icon scales to the box it is given.
    rules: {
      "*.inline.svg": {
        loaders: [
          {
            loader: "@svgr/webpack",
            options: {
              svgo: true,
              svgoConfig: {
                plugins: [{ name: "preset-default", params: { overrides: { removeViewBox: false } } }, "prefixIds"],
              },
            },
          },
        ],
        as: "*.js",
      },
    },
  },

  // Local only. Production does not use this: deploy.yml builds the Starlight
  // site separately and assemble.sh places it at /docs. `next dev` has no such
  // step, so without a proxy the Docs link 404s.
  //
  // `output: "export"` refuses rewrites, including in `next dev`, so the
  // static export is production-only. The deploy still publishes `www/out`.
  ...(isDev
    ? {
        async rewrites() {
          return [
            { source: "/docs", destination: "http://127.0.0.1:4321/docs" },
            { source: "/docs/:path*", destination: "http://127.0.0.1:4321/docs/:path*" },
          ];
        },
      }
    : { output: "export" }),

  trailingSlash: false,
  images: {
    // A static export has no server to run the optimiser on, and five
    // components use next/image.
    unoptimized: true,
  },

  // No `redirects()` here on purpose. next.config redirects are evaluated by a
  // server this build does not have, so `output: "export"` refuses them. The
  // redirects the site needs are 301s in public/staticwebapp.config.json, each
  // backed by a real page under app/product/ built from MovedPage: a canonical
  // link and noindex, which the CDN can hand out like any other file when the
  // host config is not in play.
};

export default nextConfig;

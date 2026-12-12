/**
 * Which changed files make a commit worth publishing on the changelog.
 *
 * The repository is public, so every rendered byte of a commit message is
 * published. A commit reaches the page only when at least one file it changed
 * on its first parent is user visible. Everything else stays in git and is
 * left off the page.
 *
 * This is a TypeScript port of the Go classifier `Requires`, kept in step with
 * it by hand. Changing one means changing the other.
 */

/** Directory prefixes that ship to users. A trailing slash means a directory. */
const PREFIXES = [
  "engine/",
  "web/",
  "console/",
  "ee/",
  "runner/",
  "sdk/",
  "www/",
  "api/",
  "schemas/",
  "deploy/docker/",
  "deploy/helm/",
];

/** Single files that ship to users, matched exactly. */
const EXACT = new Set(["install.sh", "install.ps1", "action.yml"]);

/** Any directory segment with one of these names is not user visible. */
const EXCLUDED_DIRS = new Set([
  "test",
  "tests",
  "testdata",
  "__tests__",
  "fixtures",
  "testutil",
  "mocks",
  "scripts",
  "conformance",
  "chaos",
  "node_modules",
]);

/** A file with one of these names is not user visible, wherever it sits. */
const EXCLUDED_BASENAMES = new Set([
  "go.mod",
  "go.sum",
  "package.json",
  "package-lock.json",
  "tsconfig.json",
  ".gitignore",
]);

/**
 * Whether a changed file is visible to users of the product.
 *
 * Paths under a surface are visible unless they are tests, fixtures, generated
 * code, manifests or documentation. Paths under no surface, such as docs/,
 * tools/, .github/, infra/ and examples/, are never visible.
 */
export function isUserVisiblePath(input: string): boolean {
  const p = input.replace(/^(\.\/)+/, "");
  if (EXACT.has(p)) return true;

  let surface: string | null = null;
  for (const prefix of PREFIXES) {
    if (p.startsWith(prefix) && (surface === null || prefix.length > surface.length)) {
      surface = prefix;
    }
  }
  if (surface === null) return false;

  const segments = p.split("/");
  const base = segments[segments.length - 1];
  for (const dir of segments.slice(0, -1)) {
    if (EXCLUDED_DIRS.has(dir)) return false;
  }
  if (EXCLUDED_BASENAMES.has(base)) return false;
  if (base.endsWith("_test.go") || base.includes(".test.") || base.includes(".spec.")) {
    return false;
  }
  if (base.endsWith(".gen.go")) return false;
  if (base.endsWith(".md")) return false;
  return true;
}

/** A commit is publishable when at least one file it changed is user visible. */
export function commitIsPublishable(paths: string[]): boolean {
  return paths.some(isUserVisiblePath);
}

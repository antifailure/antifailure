// The environment a program under test is started with.
//
// A program the runner starts to test it is not trusted. A manifest names it,
// and on a pull request the manifest is untrusted. The runner itself receives
// the engine's full environment, which carries the database address, the
// source control token, the cloud keys and the model key. A program started
// with that whole environment could read every one of them, so the runner
// starts it from an allowlist instead, the same one the engine uses for a
// check (engine/internal/check/env_policy.go). The two lists are kept equal by
// test/childenv.parity.test.ts, which reads the Go file and fails when either
// side gains a name the other lacks.

/** allowedExact are the names a program inherits from the runner's environment.
 *  They are what a shell and a toolchain need to find their files, their caches
 *  and their locale. None of them carries a credential. */
const allowedExact = [
  'PATH', 'HOME', 'USER', 'LOGNAME', 'SHELL', 'TMPDIR', 'TMP', 'TEMP',
  'TERM', 'TZ', 'LANG', 'CI',
  'GOPATH', 'GOCACHE', 'GOMODCACHE', 'GOFLAGS', 'GOROOT', 'GOTOOLCHAIN', 'GOOS', 'GOARCH',
  'NPM_CONFIG_CACHE', 'PNPM_HOME', 'BUN_INSTALL',
  'CARGO_HOME', 'RUSTUP_HOME', 'RUSTFLAGS',
  'VIRTUAL_ENV', 'PIP_CACHE_DIR',
  // Where Playwright keeps its browsers. Its own container image sets it.
  'PLAYWRIGHT_BROWSERS_PATH',
  'XDG_CACHE_HOME', 'XDG_CONFIG_HOME', 'XDG_DATA_HOME',
  // The Windows names. They are harmless on other systems, where nothing sets
  // them, and a Windows toolchain cannot start without them.
  'SYSTEMROOT', 'COMSPEC', 'PATHEXT', 'WINDIR', 'LOCALAPPDATA', 'APPDATA',
  'USERPROFILE', 'PROGRAMFILES',
];

/** allowedPrefixes are families of names a toolchain sets for itself. A prefix
 *  matches at the start of a name only: XNODE_ENV is not NODE_. */
const allowedPrefixes = [
  'LC_', 'CGO_', 'NODE_', 'npm_config_', 'COREPACK_', 'PYTHON',
];

/** credentialExact are the names of credentials the engine itself reads. */
const credentialExact = [
  'DATABASE_URL', 'GITHUB_TOKEN', 'GH_TOKEN', 'NPM_TOKEN', 'NODE_AUTH_TOKEN',
  'PGPASSWORD', 'PGPASSFILE', 'PGSERVICE',
];

/** credentialPrefixes are the families of names that belong to a provider or to
 *  the engine. A program may not be given any of them. */
const credentialPrefixes = [
  'SUPABASE_', 'AF_', 'ANTIFAILURE_', 'ANTHROPIC_', 'OPENAI_', 'GITHUB_PAT',
  'AWS_', 'AZURE_', 'ARM_', 'GOOGLE_', 'GCP_', 'GCLOUD_', 'STRIPE_', 'VERCEL_',
  'NEON_', 'POSTGRES', 'PGURL_', 'OTEL_EXPORTER_OTLP_', 'XATA_', 'DBLAB_',
];

/** credentialSuffixes mark a name that holds a secret whatever provider it
 *  belongs to. */
const credentialSuffixes = [
  '_TOKEN', '_SECRET', '_PASSWORD', '_API_KEY', '_ACCESS_KEY', '_PRIVATE_KEY',
  '_SECRET_KEY', '_SERVICE_KEY', '_SIGNING_KEY', '_ENCRYPTION_KEY', '_MASTER_KEY',
  '_AUTH_KEY', '_PASSPHRASE', '_CREDENTIALS', '_CREDENTIAL', '_JWT',
  '_SERVICE_ROLE',
];

/** connectionStringSuffixes are the shapes of a connection string name. A name
 *  ending in one of them is refused only when it also names a database or a
 *  direct connection, so API_URL and FEEDBACK_URL are not credentials. */
const connectionStringSuffixes = ['_URL', '_URI', '_DSN'];

/** connectionStringWords name a database inside a connection string name. */
const connectionStringWords = ['DATABASE', 'POSTGRES', 'REDIS', 'MONGO', 'MYSQL', 'MSSQL', 'MARIADB', 'COCKROACH', 'CLICKHOUSE', 'ELASTIC'];

/** connectionStringTokens are whole underscore-separated tokens that name a
 *  database or a direct connection. */
const connectionStringTokens = ['DB', 'PG', 'DIRECT', 'POOLER', 'SQL'];

/** secretWords mark a name that may hold a credential when it is one of the
 *  toolchain's own names. The allowlist refuses those, so a prefix such as
 *  npm_config_ cannot carry an auth token into a program. */
const secretWords = [
  'TOKEN', 'SECRET', 'PASSWORD', 'PASSWD', 'API_KEY', 'ACCESS_KEY',
  'PRIVATE_KEY', 'AUTH', 'CREDENTIAL',
];

/** guiNames are what a desktop program needs to draw on the user's screen. None
 *  of them carries a credential, and only a program that opens a window gets
 *  them. The terminal driver does not pass them. */
export const guiNames = [
  'DISPLAY', 'WAYLAND_DISPLAY', 'XAUTHORITY', 'XDG_RUNTIME_DIR', 'XDG_SESSION_TYPE',
  'DBUS_SESSION_BUS_ADDRESS', '__CF_USER_TEXT_ENCODING', 'LANGUAGE',
];

/** guiPrefixes are the window toolkit families a desktop program needs. */
export const guiPrefixes = ['ELECTRON_'];

/** policyLists is every list the Go policy defines, under the Go names. The
 *  parity test compares each one with the Go file, so a name added to either
 *  side without the other fails the test. */
export const policyLists = {
  allowedExact,
  allowedPrefixes,
  credentialExact,
  credentialPrefixes,
  credentialSuffixes,
  secretWords,
  connectionStringSuffixes,
  connectionStringWords,
  connectionStringTokens,
} as const;

/** Options for childEnvironment. gui is true for a program that opens a window. */
export interface ChildEnvironmentOptions {
  readonly gui?: boolean;
}

/** childEnvironment builds the environment a program under test is started
 *  with. The result holds, in order of application:
 *
 *  1. the allowlisted names of parent (and the GUI names when options.gui is
 *     true), with every credential name refused;
 *  2. the names in extra, copied from parent verbatim. A credential name here
 *     is a programming error and throws, so a list can never name one;
 *  3. injected, applied last so the engine's own values win.
 *
 *  Nothing here reads the real environment: parent is passed in, so tests can
 *  hand it any environment they like. */
export function childEnvironment(
  parent: Readonly<Record<string, string | undefined>>,
  injected: Readonly<Record<string, string>> | undefined,
  extra: readonly string[] = [],
  options: ChildEnvironmentOptions = {},
): Record<string, string> {
  const gui = options.gui === true;
  const out: Record<string, string> = {};
  for (const [name, value] of Object.entries(parent)) {
    if (value === undefined) continue;
    if (allowedName(name, gui)) out[name] = value;
  }
  for (const name of extra) {
    if (isSecretWord(name) || credentialName(name)) {
      throw new Error(`childEnvironment: ${name} is a credential and may not be passed to a program`);
    }
    const value = parent[name];
    if (value !== undefined) out[name] = value;
  }
  if (injected) {
    for (const [name, value] of Object.entries(injected)) out[name] = value;
  }
  return out;
}

/** The Go policy compares names case sensitively on Unix and without regard to
 *  case on Windows, where the environment is not case sensitive. The credential
 *  rules always ignore case. */
const windows = process.platform === 'win32';

function normalise(name: string): string {
  return windows ? name.toUpperCase() : name;
}

/** allowedName reports whether a name from the runner's environment may pass to
 *  a program. */
function allowedName(name: string, gui: boolean): boolean {
  const key = normalise(name);
  // The window names are named one by one, so they are checked against the
  // credential rules only. XAUTHORITY is one of them: it holds the path of the
  // X display cookie file, and the secret word AUTH inside it is not a secret.
  if (gui && guiNames.some((exact) => key === normalise(exact))) return !credentialName(name);
  if (isSecretWord(name) || credentialName(name)) return false;
  if (allowedExact.some((exact) => key === normalise(exact))) return true;
  if (allowedPrefixes.some((prefix) => key.startsWith(normalise(prefix)))) return true;
  if (gui && guiPrefixes.some((prefix) => key.startsWith(normalise(prefix)))) return true;
  return false;
}

/** credentialName reports whether name is one of the engine's own credentials,
 *  or belongs to a family of them. The match ignores case. */
function credentialName(name: string): boolean {
  const u = name.toUpperCase();
  if (credentialExact.includes(u)) return true;
  if (credentialPrefixes.some((prefix) => u.startsWith(prefix))) return true;
  if (credentialSuffixes.some((suffix) => u.endsWith(suffix))) return true;
  return isConnectionStringCredential(u);
}

/** isConnectionStringCredential reports whether name is a connection string to a
 *  database or to a direct connection, such as DATABASE_URL or DIRECT_URL. The
 *  name must end in _URL, _URI or _DSN and also contain DATABASE, POSTGRES,
 *  REDIS or MONGO, or one of the tokens DB, PG, DIRECT, POOLER, SQL as a whole
 *  underscore-separated token. API_URL is not a credential. */
function isConnectionStringCredential(u: string): boolean {
  if (!connectionStringSuffixes.some((suffix) => u.endsWith(suffix))) return false;
  if (connectionStringWords.some((word) => u.includes(word))) return true;
  const tokens = u.split('_');
  return connectionStringTokens.some((wanted) => tokens.includes(wanted));
}

/** isSecretWord reports whether a name contains a word that marks a credential. */
function isSecretWord(name: string): boolean {
  const u = name.toUpperCase();
  return secretWords.some((word) => u.includes(word));
}

package check

import (
	"runtime"
	"strings"
)

// A check is the repository's own code, so it must not receive the engine's
// credentials by default. The engine's environment carries the tokens that
// reach the database, the hosting providers and the source control host, and a
// test run that printed or uploaded any of them would leak them for good. So a
// check starts from an allowlist of the variables a toolchain needs to run, and
// anything else it needs is named in its own env list and passed through.

// allowedExact are the names a check inherits from the engine's environment.
// They are what a shell and a toolchain need to find their files, their caches
// and their locale; none of them carries a credential.
var allowedExact = []string{
	"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TMPDIR", "TMP", "TEMP",
	"TERM", "TZ", "LANG", "CI",
	"GOPATH", "GOCACHE", "GOMODCACHE", "GOFLAGS", "GOROOT", "GOTOOLCHAIN", "GOOS", "GOARCH",
	"NPM_CONFIG_CACHE", "PNPM_HOME", "BUN_INSTALL",
	"CARGO_HOME", "RUSTUP_HOME", "RUSTFLAGS",
	"VIRTUAL_ENV", "PIP_CACHE_DIR",
	// Where Playwright keeps its browsers. Its own container image sets it, and
	// a browser test cannot find a browser without it.
	"PLAYWRIGHT_BROWSERS_PATH",
	"XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME",
	// The Windows names. They are harmless on other systems, where nothing sets
	// them, and a Windows toolchain cannot start without them.
	"SYSTEMROOT", "COMSPEC", "PATHEXT", "WINDIR", "LOCALAPPDATA", "APPDATA",
	"USERPROFILE", "PROGRAMFILES",
}

// allowedPrefixes are families of names a toolchain sets for itself. A prefix
// matches at the start of a name only: XNODE_ENV is not NODE_.
var allowedPrefixes = []string{
	"LC_", "CGO_", "NODE_", "npm_config_", "COREPACK_", "PYTHON",
}

// credentialExact are the names of credentials the engine itself reads.
var credentialExact = []string{
	"DATABASE_URL", "GITHUB_TOKEN", "GH_TOKEN", "NPM_TOKEN", "NODE_AUTH_TOKEN",
	"PGPASSWORD", "PGPASSFILE", "PGSERVICE",
}

// credentialPrefixes are the families of names that belong to a provider or to
// the engine. A check may not name any of them in its env list.
var credentialPrefixes = []string{
	"SUPABASE_", "AF_", "ANTIFAILURE_", "ANTHROPIC_", "OPENAI_", "GITHUB_PAT",
	"AWS_", "AZURE_", "ARM_", "GOOGLE_", "GCP_", "GCLOUD_", "STRIPE_", "VERCEL_",
	"NEON_", "POSTGRES", "PGURL_", "OTEL_EXPORTER_OTLP_", "XATA_", "DBLAB_",
}

// credentialSuffixes mark a name that holds a secret whatever provider it
// belongs to.
var credentialSuffixes = []string{
	"_TOKEN", "_SECRET", "_PASSWORD", "_API_KEY", "_ACCESS_KEY", "_PRIVATE_KEY",
	"_SECRET_KEY", "_SERVICE_KEY", "_SIGNING_KEY", "_ENCRYPTION_KEY", "_MASTER_KEY",
	"_AUTH_KEY", "_PASSPHRASE", "_CREDENTIALS", "_CREDENTIAL", "_JWT",
	"_SERVICE_ROLE",
}

// connectionStringSuffixes are the shapes of a connection string name. A name
// ending in one of them is refused only when it also names a database or a
// direct connection, so API_URL and FEEDBACK_URL are not credentials.
var connectionStringSuffixes = []string{"_URL", "_URI", "_DSN"}

// connectionStringWords name a database inside a connection string name.
// They match as substrings, so POSTGRESQL is caught by POSTGRES, and MYSQL,
// MSSQL, MARIADB, COCKROACH, CLICKHOUSE and ELASTIC name their own databases.
// A bare SQL is not listed: it would refuse SQLITE, a local file that the
// runner's tests expect to pass. Keep this list equal to connectionStringWords
// in the runner.
var connectionStringWords = []string{"DATABASE", "POSTGRES", "REDIS", "MONGO", "MYSQL", "MSSQL", "MARIADB", "COCKROACH", "CLICKHOUSE", "ELASTIC"}

// connectionStringTokens are whole underscore-separated tokens that name a
// database or a direct connection.
var connectionStringTokens = []string{"DB", "PG", "DIRECT", "POOLER", "SQL"}

// secretWords mark a name that may hold a credential when it is one of the
// toolchain's own names. The allowlist refuses those, so a prefix such as
// npm_config_ cannot carry an auth token into a check.
var secretWords = []string{
	"TOKEN", "SECRET", "PASSWORD", "PASSWD", "API_KEY", "ACCESS_KEY",
	"PRIVATE_KEY", "AUTH", "CREDENTIAL",
}

// CredentialName reports whether name is one of the engine's own credentials,
// or belongs to a family of them, so that a check may not be given it. The
// match ignores case: a name written in lower case is the same credential.
func CredentialName(name string) bool {
	u := strings.ToUpper(name)
	for _, e := range credentialExact {
		if u == e {
			return true
		}
	}
	for _, p := range credentialPrefixes {
		if strings.HasPrefix(u, p) {
			return true
		}
	}
	for _, s := range credentialSuffixes {
		if strings.HasSuffix(u, s) {
			return true
		}
	}
	return isConnectionStringCredential(u)
}

// DeclaredEnvRefused reports whether a name a check declares in its env must be
// refused: it holds a secret word, or it is one of the engine's own credentials.
// The manifest validator, the registration of check secrets, the allowlist and
// the host runner all ask this one question, so they cannot disagree about a
// name. Names the manifest itself marks as secret are checked separately, by
// the caller, through isRefusedName.
func DeclaredEnvRefused(name string) bool {
	return isSecretWord(name) || CredentialName(name)
}

// hasSuffixAny reports whether name ends in one of suffixes.
func hasSuffixAny(name string, suffixes []string) bool {
	for _, s := range suffixes {
		if strings.HasSuffix(name, s) {
			return true
		}
	}
	return false
}

// isConnectionStringCredential reports whether name is a connection string to a
// database or to a direct connection, such as DATABASE_URL or DIRECT_URL. The
// name must end in _URL, _URI or _DSN and also contain DATABASE, POSTGRES,
// REDIS or MONGO, or one of the tokens DB, PG, DIRECT, POOLER, SQL as a whole
// underscore-separated token. API_URL is not a credential.
func isConnectionStringCredential(u string) bool {
	if !hasSuffixAny(u, connectionStringSuffixes) {
		return false
	}
	for _, word := range connectionStringWords {
		if strings.Contains(u, word) {
			return true
		}
	}
	for _, token := range strings.Split(u, "_") {
		for _, wanted := range connectionStringTokens {
			if token == wanted {
				return true
			}
		}
	}
	return false
}

// AllowedEnv is the environment a host check runs with. parent is the engine's
// environment, passed in so tests never read the real one. The result is the
// allowlisted names from parent, then injected (what the runner adds itself),
// then the names the check declares, read from parent. A declared name that
// parent does not hold is simply absent.
//
// refused is the manifest's secret names. A name in refused is neither inherited
// through the allowlist nor passed as a declared name. A declared name for which
// CredentialName is true is never passed either, even when parent holds it.
func AllowedEnv(parent, declared, injected, refused []string) []string {
	values := map[string]string{}
	var out []string
	for _, kv := range parent {
		name, value, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		values[name] = value
		if allowedName(name) && !isRefusedName(name, refused) {
			out = append(out, kv)
		}
	}
	out = append(out, injected...)
	for _, name := range declared {
		// A declared name is refused when it is a credential, holds a secret word,
		// or is one of the manifest's secret names, even though the parent holds
		// it. The inherited path above already refuses credentials; this keeps a
		// check from being handed one by name.
		if isRefusedName(name, refused) || DeclaredEnvRefused(name) {
			continue
		}
		if value, ok := values[name]; ok {
			out = append(out, name+"="+value)
		}
	}
	return out
}

// allowedName reports whether a name from the engine's environment may pass to a
// check. Names are compared case sensitively, as Unix does, and without regard
// to case on Windows, where the environment is not case sensitive.
func allowedName(name string) bool {
	if isSecretWord(name) || CredentialName(name) {
		return false
	}
	key := normalise(name)
	for _, e := range allowedExact {
		if key == normalise(e) {
			return true
		}
	}
	for _, p := range allowedPrefixes {
		if strings.HasPrefix(key, normalise(p)) {
			return true
		}
	}
	return false
}

func isSecretWord(name string) bool {
	u := strings.ToUpper(name)
	for _, w := range secretWords {
		if strings.Contains(u, w) {
			return true
		}
	}
	return false
}

// isRefusedName reports whether name is one of the refused names. The match is
// exact, and ignores case only on Windows, as allowedName does.
func isRefusedName(name string, refused []string) bool {
	key := normalise(name)
	for _, r := range refused {
		if key == normalise(r) {
			return true
		}
	}
	return false
}

func normalise(name string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(name)
	}
	return name
}

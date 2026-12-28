package pgcopy

import (
	"context"
	"os/exec"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// The connection string of a child process, without its password.
//
// pg_dump and pg_restore take the database as --dbname, and the string that
// names a database also carries the password that opens it. The arguments of a
// process are not private to the user running it, and its environment is.
//
// So the password is taken out of the string and handed over as PGPASSWORD,
// which libpq reads when the string names none. On Linux, macOS and Windows the
// environment of a process is readable by the user that owns it and by nobody
// else, which is the same line the keyring code draws when it feeds a secret to
// its helper on stdin. Everything else about the connection stays in the string
// as it was written, so the child connects to what it always connected to.
//
// The string is read the way libpq reads it and not the way a URL library
// would, because libpq is what the child is: where the two disagree about
// which part is the password, the library's answer would hand the child a
// password it would not have found for itself.

// uriPrefixes are the two spellings libpq accepts for a connection URI.
var uriPrefixes = []string{"postgresql://", "postgres://"}

// splitPassword returns the connection string to put on a command line and the
// password to put in the environment. A string that names no password, or that
// libpq itself would refuse, comes back unchanged with no password, so the
// child reports whatever it always reported.
//
// Two strings that do name a password come back unchanged as well, because
// taking it out could change what the child connects with. One names a service:
// a service file is read before the environment is, so a password in that file
// would win over PGPASSWORD where it lost to the string. The other is a URI
// with a blank in it, which versions of libpq read differently.
func splitPassword(conn string) (string, string) {
	if prefix := uriPrefix(conn); prefix != "" {
		return splitURIPassword(prefix, conn[len(prefix):])
	}
	if strings.Contains(conn, "=") {
		// Settings written back so that they open like a URI would be read as
		// one, which is not what the child was reading before.
		if arg, password, ok := splitKeywordPassword(conn); ok && uriPrefix(arg) == "" {
			return arg, password
		}
	}
	return conn, ""
}

// uriPrefix is the URI spelling a connection string opens with, or nothing.
func uriPrefix(conn string) string {
	for _, prefix := range uriPrefixes {
		if strings.HasPrefix(conn, prefix) {
			return prefix
		}
	}
	return ""
}

// splitURIPassword handles postgresql://user:password@host/db?password=x.
//
// libpq ends the user and password at the first @ that comes before any
// slash, and ends the user at the first colon, so that is where they end here.
// A password among the parameters after the question mark is stored after the
// one beside the user and replaces it.
func splitURIPassword(prefix, rest string) (string, string) {
	whole := prefix + rest
	if strings.IndexFunc(rest, func(r rune) bool { return r < 0x80 && isBlank(byte(r)) }) >= 0 {
		return whole, ""
	}
	password, found := "", false

	// host is where the part after the user and password starts.
	host := 0
	if at := strings.IndexAny(rest, "@/"); at >= 0 && rest[at] == '@' {
		host = at + 1
		if colon := strings.IndexByte(rest[:at], ':'); colon >= 0 {
			decoded, ok := uriDecode(rest[colon+1 : at])
			if !ok {
				return whole, ""
			}
			// An empty password beside the user is no password to libpq.
			if decoded != "" {
				password, found = decoded, true
			}
			rest = rest[:colon] + rest[at:]
			host = colon + 1
		}
	}

	if q := strings.IndexByte(rest[host:], '?'); q >= 0 {
		q += host
		var kept []string
		for _, param := range strings.Split(rest[q+1:], "&") {
			key, value, hasValue := strings.Cut(param, "=")
			name, ok := uriDecode(key)
			if !ok || name == "service" {
				return whole, ""
			}
			if name != "password" {
				kept = append(kept, param)
				continue
			}
			// A parameter with no equals sign or with two is an error to
			// libpq, and so is a value it cannot decode.
			decoded, ok := uriDecode(value)
			if !ok || !hasValue || strings.Contains(value, "=") {
				return whole, ""
			}
			password, found = decoded, true
		}
		rest = rest[:q]
		if len(kept) > 0 {
			rest += "?" + strings.Join(kept, "&")
		}
	}

	if !found {
		return whole, ""
	}
	return prefix + rest, password
}

// uriDecode undoes percent encoding the way libpq does: a percent sign and two
// hexadecimal digits, and nothing else. It refuses what libpq refuses, a broken
// escape and an encoded zero byte.
func uriDecode(s string) (string, bool) {
	if !strings.Contains(s, "%") {
		return s, true
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			b.WriteByte(s[i])
			continue
		}
		if i+2 >= len(s) {
			return "", false
		}
		hi, okHi := unhex(s[i+1])
		lo, okLo := unhex(s[i+2])
		if !okHi || !okLo || hi<<4|lo == 0 {
			return "", false
		}
		b.WriteByte(hi<<4 | lo)
		i += 2
	}
	return b.String(), true
}

func unhex(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// splitKeywordPassword handles host=... user=... password='...' dbname=....
//
// The string is read with libpq's own rules: a value ends at the next blank
// unless it opens with a single quote, and a backslash takes the next
// character literally either way. The settings other than the password are
// written back quoted, in the order they came. A string those rules cannot
// read, or one that names no password, reports false and is left as it was.
func splitKeywordPassword(conn string) (string, string, bool) {
	type setting struct{ key, value string }
	var settings []setting
	password, found := "", false

	i := 0
	for i < len(conn) {
		if isBlank(conn[i]) {
			i++
			continue
		}
		start := i
		for i < len(conn) && conn[i] != '=' && !isBlank(conn[i]) {
			i++
		}
		key := conn[start:i]
		for i < len(conn) && isBlank(conn[i]) {
			i++
		}
		if i >= len(conn) || conn[i] != '=' {
			return "", "", false
		}
		i++
		for i < len(conn) && isBlank(conn[i]) {
			i++
		}

		var value strings.Builder
		if i < len(conn) && conn[i] == '\'' {
			i++
			closed := false
			for i < len(conn) {
				c := conn[i]
				if c == '\\' && i+1 < len(conn) {
					value.WriteByte(conn[i+1])
					i += 2
					continue
				}
				i++
				if c == '\'' {
					closed = true
					break
				}
				value.WriteByte(c)
			}
			if !closed {
				return "", "", false
			}
		} else {
			for i < len(conn) && !isBlank(conn[i]) {
				if conn[i] == '\\' {
					// The character after a backslash is taken as it is, and a
					// backslash that ends the string is dropped.
					if i+1 < len(conn) {
						value.WriteByte(conn[i+1])
					}
					i += 2
					continue
				}
				value.WriteByte(conn[i])
				i++
			}
		}

		if key == "service" {
			return "", "", false
		}
		if key == "password" {
			password, found = value.String(), true
			continue
		}
		settings = append(settings, setting{key, value.String()})
	}
	if !found {
		return "", "", false
	}

	parts := make([]string, len(settings))
	escape := strings.NewReplacer(`\`, `\\`, `'`, `\'`)
	for n, s := range settings {
		parts[n] = s.key + "='" + escape.Replace(s.value) + "'"
	}
	return strings.Join(parts, " "), password, true
}

// isBlank is C's isspace, which is what libpq separates settings with.
func isBlank(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f'
}

// toolCommand builds a pg_dump or pg_restore run against a database.
//
// The environment is built here and not inherited, so that the workstation's
// own credentials cannot reach the child, with PGCONNECT_TIMEOUT set so that an
// unreachable server fails and does not hang. The database goes last on the
// command line as --dbname with its password removed, and the password goes in
// the environment.
func toolCommand(ctx context.Context, path string, conn secrets.Value, args ...string) *exec.Cmd {
	dbname, password := splitPassword(conn.Reveal())
	cmd := exec.CommandContext(ctx, path, append(append([]string(nil), args...), "--dbname="+dbname)...)
	cmd.Env = []string{"PGCONNECT_TIMEOUT=30"}
	if password != "" {
		cmd.Env = append(cmd.Env, "PGPASSWORD="+password)
	}
	return cmd
}

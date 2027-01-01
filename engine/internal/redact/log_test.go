package redact_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

func TestLog_IsCutWhereADatabaseQuotesAValue(t *testing.T) {
	const failed = "applying 0007\n"
	for name, c := range map[string]struct{ log, stays string }{
		"a key":           {`error: duplicate key value violates "users_email_key", Key (email)=(zed) already exists. detail: zed`, `error: duplicate key value violates "users_email_key", Key (email)=`},
		"an expression":   {`Key (lower(email))=(zed)`, `Key (lower(email))=`},
		"message words":   {"Failing row contains (7, zed) already exists.\nERROR:  zed, null).\nHINT: zed", "Failing row contains"},
		"a node error":    {"code: '23505',\ndetail: 'Key (email)=(zed) detail: zed'", "code: '23505',\ndetail: 'Key (email)="},
		"detail":          {"ERROR:  violates \"age\"\nDETAIL:  zed", "ERROR:  violates \"age\"\nDETAIL:"},
		"a server log":    {"2026-01-01 UTC [31] STATEMENT:  INSERT INTO users VALUES ('zed')", "2026-01-01 UTC [31] STATEMENT:"},
		"context":         {"psql:a.sql:3: CONTEXT:  COPY users, line 1: \"zed\"", "psql:a.sql:3: CONTEXT:"},
		"another type":    {`invalid input syntax for type integer: "zed"`, "invalid input syntax for"},
		"an enum":         {`invalid input value for enum mood: "zed"`, "invalid input value for"},
		"a date":          {`date/time field value out of range: "zed"`, "date/time field value out of range:"},
		"MySQL key":       {"Duplicate entry 'zed' for key 'users.email'\nzed", "Duplicate entry"},
		"MySQL value":     {"Incorrect datetime value: 'zed'", "Incorrect datetime value:"},
		"MySQL truncated": {"Truncated incorrect DOUBLE value: 'zed'", "Truncated incorrect"},
		"MySQL data":      {"Data truncated for column 'x' at row 1: zed", "Data truncated"},
		"parameters":      {"[parameters: ('zed',)]", "[parameters:"},
		"Drizzle":         {"Error: Failed query: insert into \"users\" (\"id\", \"email\") values (default, $1)\nparams: zed@mail.shop.test,zed", "Error: Failed query: insert into \"users\" (\"id\", \"email\") values (default, $1)\nparams:"},
		"a statement":     {"ERROR:  syntax error\nLINE 12: VALUES ('zed')", "ERROR:  syntax error\nLINE 12:"},
		"a number":        {`value "zed" is out of range for type integer`, `value "`},
		"a literal":       {`malformed array literal: "zed"`, "malformed array literal:"},
		"SQLAlchemy":      {"[SQL: INSERT INTO users VALUES ('zed')]", "[SQL:"},
		"MongoDB":         {"E11000 duplicate key error index: email_1 dup key: { email: \"zed\" }", "E11000 duplicate key error index: email_1 dup key:"},
	} {
		t.Run(name, func(t *testing.T) {
			got := redact.Log(failed + c.log)
			require.Equal(t, failed+c.stays+" "+redact.LeftOut, got)
			require.Equal(t, got, redact.Log(got), "a report is cleaned twice")
		})
	}
	for _, reason := range []string{"value too long for type character varying(3)", "move.sh: line 3: psql: not found", `{"context":"start","detail":"no such file"}`, "Error: Cannot find module 'pg'",
		`null value in column "email" violates not-null constraint`} {
		require.Equal(t, failed+reason, redact.Log(failed+reason), "it quotes nothing")
	}
	for _, c := range []string{"\x1b[31;1m", "\u009b0m", "\x1b]8;;http://x.test\x07", "\x1b]0;a title\x1b\\", "\x1b(B", "\u200b"} {
		require.Equal(t, "Key (email)= "+redact.LeftOut, redact.Log("Key "+c+"(email)"+c+"=(zed)"))
		require.Equal(t, "to [redacted]", redact.Log("to zed@"+c+"mail.shop.test"))
	}
	require.Equal(t, "hello [redacted]!", redact.Log("hello zed+1@mail.shop.test!"))
}

func TestLog_AVersionAndTheUserGitAreNobodysAddress(t *testing.T) {
	for _, stays := range []string{
		"left-pad@1.3.0", "react@1.3.0-beta", "react@19.0.0-rc.1", "@types/node@22.1.0-beta.2",
		"git@github.com:org/repo.git", "ssh://git@github.com/org/repo", "fatal: 'git@github.com:org/repo.git' not found",
	} {
		require.Equal(t, stays, redact.Log(stays))
	}
	for _, goes := range []string{
		"anna.b+x@example.co.uk", "a@münchen.example", "digit@example.com", "zed@163.com", "legit.git@example.com", "zed@example.com.",
	} {
		got := redact.Log("left-pad@1.3.0 asked " + goes + " about git@github.com:org/repo.git")
		require.Equal(t, "left-pad@1.3.0 asked "+redact.Marker+strings.Repeat(".", strings.Count(goes, "com."))+" about git@github.com:org/repo.git", got)
	}
}

package servicehealth

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

func scan(text string) (found []string) {
	var s scanner
	for _, l := range strings.Split(text, "\n") {
		if f, ok := s.next(redact.Plain(l), redact.Plain(l)); ok {
			found = append(found, f)
		}
	}
	return found
}

func TestLinesThatAreACrash(t *testing.T) {
	for _, text := range []string{
		"panic: runtime error: invalid memory address\n\ngoroutine 34 [running]:\nmain.main()",
		"panic: x [recovered]\n\tpanic: x\n\ngoroutine 7 gp=0xc0 m=0 mp=0x1 [running]:",
		"fatal error: concurrent map writes\n\ngoroutine 5 [running]:",
		"2026/12/22 10:00:00 http: panic serving 10.0.0.2:51234: boom\ngoroutine 9 [running]:",
		"2026/12/22 10:00:00 [Recovery] 2026/12/22 - 10:00:00 panic recovered:",
		"thread 'main' panicked at src/main.rs:4:5:",
		"thread 'tokio-runtime-worker' (81) panicked at src/a.rs:1:1:",
		"(node:12) UnhandledPromiseRejectionWarning: Error: no",
		"[UnhandledPromiseRejection: This error originated either by throwing inside",
		"unhandledRejection: TypeError: x is not a function",
		" ⨯ unhandledRejection: Error: no",
		"\x1b[31m\x1b[1m⨯\x1b[22m\x1b[39m TypeError: Cannot read properties of undefined",
		"ERROR:    Exception in ASGI application",
		"[2026-12-22 10:00:00,123] ERROR in app: Exception on /orders [GET]",
		"[2026-12-22 10:00:00 +0000] [7] [ERROR] Error handling request /orders",
		"Internal Server Error: /orders",
		"Task exception was never retrieved",
		"Exception in thread Thread-1 (run):",
		"[2026-12-22 10:00:00,1: ERROR/ForkPoolWorker-1] Task app.send[1f-2] raised unexpected: ValueError('x')",
		`Exception in thread "main" java.lang.IllegalStateException: no`,
		"Servlet.service() for servlet [dispatcherServlet] in context with path [] threw exception [x]",
		"Unhandled exception. System.NullReferenceException: x",
		"      An unhandled exception has occurred while executing the request.",
		"[22-Dec-2026 10:00:00 UTC] PHP Fatal error:  Uncaught Error: x",
		"#<Thread:0x1 run> terminated with exception (report_on_exception is true):",
		`{"level":"fatal","msg":"no database"}`,
		`{"severity":"FATAL","message":"x"}`,
		`{"level":60,"time":1,"msg":"x"}`,
		`time=2026-12-22T10:00:00Z level=fatal msg="no database"`,
		"2026-12-22 10:00:00,123 FATAL [main] com.example.App - no database",
		"[FATAL] no database",
		"FATAL: no database",
		"F, [2026-12-22T10:00:00.1 #1] FATAL -- : [ab-1] ActionView::Template::Error (undefined method):",
	} {
		require.Len(t, scan(text), 1, text)
	}
}

func TestLinesThatAreNotACrash(t *testing.T) {
	for _, text := range []string{
		"served / with 0 errors",
		"ERROR could not reach the payment provider, trying again",
		"panic: at the disco, now on sale",
		"no panic here\nall good\n1\n2\n3\n4\n5\n6\ngoroutine 1 [running]:",
		"goroutine 1 [running]:",
		"fatal error: could not open cache, starting empty",
		"unhandledRejection handler installed",
		"installed a handler for uncaughtException: ok",
		"⨯ Error: aborted",
		"⨯ Error: read ECONNRESET",
		" ⨯ The requested resource isn't a valid image",
		"Traceback (most recent call last):\n  File \"a.py\", line 1\nValueError: x",
		"Servlet.service() for servlet [x] threw exception ClientAbortException: Broken pipe",
		`{"level":"error","msg":"fatal mistake"}`,
		`{"level":50,"msg":"x"}`,
		`{"level":"fatal"`,
		"set level=fatal to hide the rest",
		"0 FATAL errors, 3 warnings",
		"FATAL errors: 0",
		`connection to server at "db" (10.0.0.3), port 5432 failed: FATAL: password authentication failed`,
		"2026-12-22 10:00:00 UTC [33] FATAL:  the database system is starting up",
		"FATAL:  password authentication failed for user",
		"F, [2026-12-22T10:00:00.1 #1] FATAL -- : [ab-1]   ",
		`F, [2026-12-22T10:00:00.1 #1] FATAL -- : [ab-1] ActionController::RoutingError (No route matches [GET] "/x"):`,
		"F, [2026-12-22T10:00:00.1 #1] FATAL -- : [ab-1] app/controllers/a.rb:12:in `show'",
	} {
		require.Empty(t, scan(text), text)
	}
}

func TestSignatureTellsCrashesApart(t *testing.T) {
	same := func(a, b string) { t.Helper(); require.Equal(t, signature(a), signature(b)) }
	differ := func(a, b string) { t.Helper(); require.NotEqual(t, signature(a), signature(b)) }

	same(`2026/12/22 10:00:00 http: panic serving 10.0.0.2:5123: no row a1 in 0xc0001`,
		`2026/12/23 11:09:07 http: panic serving 172.18.0.9:9: no row b22 in 0xd`)
	differ(`http: panic serving 10.0.0.2:5123: no row`, `http: panic serving 10.0.0.2:5123: no table`)
	differ("TypeError: Cannot read properties of null (reading 'map')", "TypeError: Cannot read properties of null (reading 'length')")
	same("no account for ada@example.test", "no account for grace@example.test")

	same(`{"level":"fatal","time":1,"req":"a","msg":"no queue"}`, `{"level":"fatal","time":2,"req":"b","msg":"no queue"}`)
	differ(`{"level":"fatal","time":1,"msg":"no queue"}`, `{"level":"fatal","time":1,"msg":"no table"}`)
	differ(`{"level":"fatal","msg":"stopped","error":"no queue"}`, `{"level":"fatal","msg":"stopped","error":"no table"}`)
	differ(`{"level":60,"msg":"stopped","err":{"type":"TypeError","message":"a"}}`,
		`{"level":60,"msg":"stopped","err":{"type":"RangeError","message":"a"}}`)
	differ(`{"level":"fatal","text":"one"}`, `{"level":"fatal","text":"two"}`)
}

func TestReasonIsTheLineThatSaysWhy(t *testing.T) {
	for want, tail := range map[string][]string{
		"TypeError: x is not a function": {"started", "TypeError: x is not a function", "    at run (/app/a.js:1:2)", "Node.js v26.1.0"},
		"ValueError: bad row":            {"Traceback (most recent call last):", "KeyError: 'a'", "ValueError: bad row"},
		"could not reach the queue":      {"polled 3 jobs", "could not reach the queue", "bye"},
		"":                               {"polled 3 jobs", "bye"},
	} {
		require.Equal(t, want, reason(tail))
	}
}

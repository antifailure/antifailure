# fixed

A failing test suite in `checks:` now shows which tests broke and why.

The report used to show the last lines the command printed. For most suites that
is a stack trace, a dump of two values, or the packages that passed, so the
broken test was not named. The names and messages are now read from the output of
Node, Jest, Vitest, Go, pytest and Cargo. Any other command still shows its last
lines. A suite that is killed, or crashes before it names a test, says so.

A suite that exits without an error and says it ran no tests no longer passes. It
is reported as blocked, because it proved nothing.

A check can find Playwright's browsers when `PLAYWRIGHT_BROWSERS_PATH` says where
they are, as it does in Playwright's own container image.

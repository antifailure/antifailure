# security

The Go toolchain moves from go1.26.11 to go1.26.12, and `golang.org/x/net` from
v0.61.0 to v0.64.0, in the engine, the enterprise engine and the tools.
GO-2026-7037, GO-2026-7039 and GO-2026-7049 are standard library denial of
service issues in `net/http` and `mime/multipart`, and GO-2026-7051 and
GO-2026-7052 are CPU exhaustion in IDNA processing and in the reverse proxy's
trailer handling, the last two fixed in `golang.org/x/net` as well. They were
published after the previous release, and the required `known vulnerabilities`
check reported them as reachable. Nothing was added to `.govulncheck.yaml`.
The bump also moves `x/crypto`, `x/sys`, `x/term`, `x/text` and `x/sync` to
the releases `x/net` v0.64.0 asks for.

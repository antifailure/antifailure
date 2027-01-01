#!/bin/sh
set -eu
cd "$(dirname "$0")/../.."
export AF_CHECKOUT_MANUAL=0
case "${1:-}" in
  manual) export AF_CHECKOUT_MANUAL=1; set -- duplicate ;;
  ''|duplicate|correct|migration|cancelled|page-failed|database-unavailable) ;;
  *) echo "Unknown checkout example: $1" >&2; exit 1 ;;
esac
if [ "$AF_CHECKOUT_MANUAL" = 0 ]; then
[ -x runner/node_modules/.bin/playwright ] || npm ci --prefix runner
if [ "$#" -eq 0 ] && [ ! -d web/node_modules ]; then npm ci --prefix web; fi
runner/node_modules/.bin/playwright install chromium --only-shell
fi
db=$(docker run --rm -d -e POSTGRES_PASSWORD=AF_FAKE_checkout -p 127.0.0.1::5432 postgres:16-alpine)
trap 'docker rm -f -v "$db" >/dev/null' EXIT
for i in $(seq 1 60); do
  if docker exec "$db" pg_isready -h 127.0.0.1 -U postgres >/dev/null; then break; fi
  sleep 1
done
export AF_CHECKOUT_DB="postgres://postgres:AF_FAKE_checkout@$(docker port "$db" 5432/tcp)/postgres"
export AF_CHECKOUT_REPORTS="$(mktemp -d)"
echo "Reports: $AF_CHECKOUT_REPORTS"
export AF_CHECKOUT_COMMIT="$(git rev-parse HEAD)"
(cd engine && go test -count=1 -v ./internal/cli -run "^TestCheckoutDemo${1:+/$1}$")
if [ "$#" -eq 0 ]; then
  node examples/checkout/compare.mjs "$AF_CHECKOUT_REPORTS"
fi

if [ "${1:-}" = duplicate ] || [ "$#" -eq 0 ]; then
  echo "Checkout failed: one click saved two orders. PASS means the test caught the bug."
fi

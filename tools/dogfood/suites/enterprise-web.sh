#!/usr/bin/env bash
# The enterprise web packages, as ci.yml's "enterprise web" runs them, with a
# Postgres of their own.
set -euo pipefail
cd "$(dirname "$0")/../../.."

# 0 is a reference that must not be there, 1 is none, and anything else is a search
# that did not happen.
status=0
grep -rn --include='*.ts' --include='*.json' -e 'antifailure-ee' -e 'ee/web' web/apps web/packages || status=$?
case "$status" in
  0) echo "the community web references enterprise code"; exit 1 ;;
  1) echo "nothing under web/apps or web/packages references the enterprise web" ;;
  *) echo "grep exited $status, so web/apps and web/packages were not searched"; exit 1 ;;
esac

source tools/dogfood/suites/postgres.sh
trap remove_postgres EXIT
trap 'exit 143' INT TERM
start_postgres enterprise-web 900
export AF_TEST_DATABASE_URL="$POSTGRES_URL"
export AF_REQUIRE_DATABASE=1

[ -d web/node_modules ] || npm --prefix web ci --no-audit --no-fund
npm --prefix ee/web install --no-audit --no-fund
npm --prefix ee/web run typecheck
npm --prefix ee/web test

#!/usr/bin/env bash
# Run from the repository root. The database has no published ports.
set -euo pipefail
tmp=$(mktemp -d)
server=
cleanup() {
    if [[ -n "$server" ]]; then docker rm -fv "$server" >/dev/null; fi
    rm -rf "$tmp"
}
trap cleanup EXIT

CGO_ENABLED=0 GOOS=linux go test -c -o "$tmp/copy.test" ./engine/internal/db/pgurl
server=$(docker run -d --rm --network none -e POSTGRES_PASSWORD=AF_FAKE_copy -e POSTGRES_DB=antifailure \
    postgres:17-alpine@sha256:18cfe3ef5e6815560c98237d6216d1e5119702fb0f3894c8785dd58b8bbe5d73)
docker cp "$tmp/copy.test" "$server:/tmp/copy.test"
for ((i=0; i<60; i++)); do
    if docker exec "$server" pg_isready -q -h 127.0.0.1 -U postgres -d antifailure; then break; fi
    sleep 1
done
docker exec -u postgres -e AF_REQUIRE_DATABASE=1 -e AF_BENCHMARK=1 \
    -e AF_PGURL_ADMIN_URL=postgres://postgres:AF_FAKE_copy@127.0.0.1:5432/antifailure \
    -e AF_BENCHMARK_ROWS="${AF_BENCHMARK_ROWS:-1000,1000000,4000000}" \
    -e AF_BENCHMARK_DIR=/tmp/results "$server" /tmp/copy.test \
    -test.run '^TestBenchmarkFirstGoldenAndBranch$' -test.v -test.timeout 60m
docker cp "$server:/tmp/results/." benchmarks/

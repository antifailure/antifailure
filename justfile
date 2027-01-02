# The task runner.
#
# CONTRIBUTING.md opens by promising `just gate`, and for a while there was no
# justfile at all. That is the worst kind of documentation bug: the first
# command in the first document a contributor reads did not exist.
#
# The promise this file has to keep is narrow and load bearing: `just gate`
# runs what CI's blocking lane runs, and `just gate-full` runs everything CI
# runs, in the order CI runs it. If it drifts from .github/workflows/ci.yml,
# the promise quietly becomes a lie, so tools/gatecheck compares the two and
# fails the build when they disagree.

set shell := ["bash", "-uc"]
set positional-arguments

# Go is pinned by engine/go.mod. GOTOOLCHAIN=local means the pinned version is
# the version used, rather than Go silently downloading a different one.
export GOTOOLCHAIN := "local"
export CGO_ENABLED := "0"

reports := ".gate-reports"

# What to run when you do not know what to run.
default:
    @just --list --unsorted

# ---------------------------------------------------------------------------
# The one command
# ---------------------------------------------------------------------------

# What blocks a push: the fast lane. Every gate here is one the blocking lane
# of CI runs on every pull request. The target is a few minutes on a laptop,
# and Go's test cache means an unchanged package costs nothing on a second run.
# It never touches Docker, a browser or the desktop. For everything, including
# what CI runs nightly, run `just gate-full`.

# The fast lane: what blocks a push. A few minutes on a laptop.
gate: _reports
    #!/usr/bin/env bash
    set -uo pipefail
    failed=()
    run() {
      local name="$1"; shift
      printf '  %-38s' "$name"
      if "$@" > "{{reports}}/${name// /-}.log" 2>&1; then
        echo "ok"
      else
        echo "FAILED"
        failed+=("$name")
      fi
    }

    # Same load warning as gate-full: the timing gates measure the machine as
    # much as the code, and a busy box fails them for no reason.
    cores=$(getconf _NPROCESSORS_ONLN 2>/dev/null || sysctl -n hw.ncpu 2>/dev/null || echo 1)
    load=$(uptime | sed 's/.*averages*: *//' | awk '{print $1}' | tr -d ',')
    busy=$(awk -v l="$load" -v c="$cores" 'BEGIN { print (l > c * 1.5) ? 1 : 0 }')
    if [ "$busy" = "1" ]; then
      echo "Load average is $load on $cores cores."
      echo "Timing gates can fail here while nothing is wrong. Re-run a failure on"
      echo "its own before believing it."
      echo
    fi

    echo "Gates (fast lane)"
    run "installs match their lockfiles" just installcheck
    run "generated files are current" just _generated
    run "error catalog and code agree" just errcheck
    run "lint findings keep their ids" just lintcheck
    run "the event stream keeps its shape" just eventcheck
    run "the stable Go surface holds" just surfacecheck
    run "people have no more to learn" just surfacelimit
    run "no credential in the tree" just scanrepo
    run "no unfinished merge" just conflictcheck
    run "gate matches CI" just gatecheck
    run "every script can be executed" just execcheck
    run "no yaml key is shadowed" just keycheck
    run "vet" just vet
    run "typecheck" just typecheck
    run "format" just fmt-check
    run "lint" just lint
    run "the gates lint too" just lint-tools
    run "the gates themselves" just test-tools
    run "engine, short tests" just test-engine-fast
    run "authorship" just authorship
    run "no commit attributes itself" just attribution

    echo
    if [ ${#failed[@]} -eq 0 ]; then
      echo "All gates green. Reports in {{reports}}/"
      exit 0
    fi
    echo "${#failed[@]} gates failed:"
    for f in "${failed[@]}"; do
      echo "  $f    {{reports}}/${f// /-}.log"
      tail -n 15 "{{reports}}/${f// /-}.log" | sed 's/^/      /'
    done
    exit 1

# Every gate in both lanes: the fast lane that blocks a push (`just gate`) and
# the slow lane CI runs nightly and on demand. Several of these need Docker, a
# database or a browser, and the desktop tests drive real applications when
# they are allowed to; `just gate` is the one to run before a push.

# Every gate in both lanes, in CI's order. Needs Docker, a database and a browser.
gate-full: _reports
    #!/usr/bin/env bash
    set -uo pipefail
    failed=()
    run() {
      local name="$1"; shift
      printf '  %-38s' "$name"
      if "$@" > "{{reports}}/${name// /-}.log" 2>&1; then
        echo "ok"
      else
        echo "FAILED"
        failed+=("$name")
      fi
    }

    # Several gates assert a wall clock budget: a manifest parses in under
    # 250ms, ten thousand runs plan in under a second, a container build
    # finishes inside its deadline. Those are real guards and they are worth
    # keeping, but they measure the machine as much as the code. On a box that
    # is oversubscribed they fail while nothing is wrong, and the failure reads
    # exactly like a regression, so say so before the run rather than after.
    cores=$(getconf _NPROCESSORS_ONLN 2>/dev/null || sysctl -n hw.ncpu 2>/dev/null || echo 1)
    load=$(uptime | sed 's/.*averages*: *//' | awk '{print $1}' | tr -d ',')
    busy=$(awk -v l="$load" -v c="$cores" 'BEGIN { print (l > c * 1.5) ? 1 : 0 }')
    if [ "$busy" = "1" ]; then
      echo "Load average is $load on $cores cores."
      echo "Timing gates can fail here while nothing is wrong. Re-run a failure on"
      echo "its own before believing it."
      echo
    fi

    echo "Gates (full)"
    run "installs match their lockfiles" just installcheck
    run "generated files are current" just _generated
    run "release stamps a real version"  just ldcheck
    run "publish signs what it publishes" just publishcheck
    run "error catalog and code agree"   just errcheck
    run "lint findings keep their ids"   just lintcheck
    run "the event stream keeps its shape" just eventcheck
    run "the stable Go surface holds"    just surfacecheck
    run "no credential in the tree"      just scanrepo
    run "commands in the docs exist"     just docexamples
    run "documented paths exist"         just claimcheck
    run "the GitHub surfaces agree"      just actioncheck
    run "the license is detectable"      just licensecheck
    run "the sidebar order is chosen"    just sidebarcheck
    run "runbook numbers agree"          just runbookcheck
    run "spoken variables are documented" just varcheck
    run "no commit attributes itself"    just attribution
    run "documented manifests are valid" just manifestcheck
    run "closed sets are counted right"  just constcheck
    run "every manifest field is read or refused" just fieldsweep
    run "self-hosting inputs are stable" just inputcheck
    run "documented config can be set"   just wirecheck
    run "a capability reaches every surface" just paritycheck
    run "people have no more to learn" just surfacelimit
    run "every socket is plugged in"     just socketcheck
    run "the site calls routes that exist" just routecheck
    run "every hostname has an origin"   just origincheck
    run "the smoke waits for real sentences" just sitesmoke
    run "payment secrets reach the app"  just test-infra-config
    run "no unfinished merge"            just conflictcheck
    run "prose reads like a person"      just prosecheck
    run "every figure has a source"      just figurecheck
    run "the mode lists are the real one" just modecheck
    run "every contact route resolves"   just contactcheck
    run "no forbidden tokens in docs"    just forbidden
    run "no work deferred to later"      just defercheck
    run "spelling"                       just spell
    run "prose style"                    just vale
    run "every link resolves"            just links
    run "no class that never applies"    just classcheck
    run "no animation that never stops" just motioncheck
    run "the run page is not clipped"    just consolelayout
    run "the built docs carry their head" just docscheck
    run "the site's own claims"          just seo
    run "the answers hold"               just answers
    run "prose stays readable"           just readability
    run "the examples still compile"     just examples
    run "gate matches CI"                just gatecheck
    run "every script can be executed"   just execcheck
    run "deploy keeps jobs on one image" just deploycheck
    run "deploy order and rollback"      just deployorder
    run "who may run on our CI machine"   just cimachine
    run "when the Kubernetes proof runs"  just k8sproofcheck
    run "the deployed edition is the one sold" just editiondeploycheck
    run "configuration applies itself safely" just applycheck
    run "the rotation check command checks" just resealrunbookcheck
    run "no yaml key is shadowed"        just keycheck
    run "vet"                            just vet
    run "typecheck"                      just typecheck
    run "format"                         just fmt-check
    run "lint"                           just lint
    run "the gates lint too"             just lint-tools
    run "the gates themselves"           just test-tools
    run "the SDK reaches the emulator"   just test-emulator
    run "coverage"                       just coverage
    run "engine, short tests"            just test-engine-fast
    run "Android shop"                   just test-android-shop
    run "engine"                         just test-engine
    run "this platform's keyring"        just keyring
    run "the Windows installer"          just installps1
    run "the other platforms lint"       just lint-platforms
    run "control plane"                  just test-web
    run "the site API"                   just test-site-api
    run "the console"                    just test-console
    run "the site beacon"                just test-site-beacon
    run "runner"                         just test-runner
    run "agent replay"                   just test-agent-replay
    run "edition boundary"               just edition
    run "enterprise"                     just test-ee
    run "builds are reproducible"        just reproducible
    run "license parser fuzz"            just fuzz-license
    run "engine parser fuzz"             just fuzz-engine
    run "authorship"                     just authorship

    echo
    if [ ${#failed[@]} -eq 0 ]; then
      echo "All gates green. Reports in {{reports}}/"
      exit 0
    fi
    echo "${#failed[@]} gates failed:"
    for f in "${failed[@]}"; do
      echo "  $f    {{reports}}/${f// /-}.log"
      tail -n 15 "{{reports}}/${f// /-}.log" | sed 's/^/      /'
    done
    exit 1

_reports:
    @mkdir -p {{reports}}

# ---------------------------------------------------------------------------
# Setup
# ---------------------------------------------------------------------------

# Check every tool this repository needs, and say how to install what is missing.
setup:
    #!/usr/bin/env bash
    set -uo pipefail
    missing=0
    need() {
      local cmd="$1" want="$2" install="$3"
      printf '  %-12s' "$cmd"
      if ! command -v "$cmd" > /dev/null 2>&1; then
        echo "missing        $install"
        missing=$((missing+1))
        return
      fi
      local have
      have=$("${@:4}" 2>&1 | head -1)
      echo "$have"
      if [ -n "$want" ] && ! grep -q "$want" <<< "$have"; then
        echo "               wanted $want. $install"
        missing=$((missing+1))
      fi
    }

    echo "Toolchain"
    need go     "go1.26"  "https://go.dev/dl/ , or: brew install go"           go version
    need node   "v24"     "https://nodejs.org/ , or: brew install node@24"     node --version
    need npm    ""        "ships with node"                                    npm --version
    need docker ""        "https://docs.docker.com/get-docker/"                docker --version
    need git    ""        "brew install git"                                   git --version
    need helm   ""        "https://helm.sh/docs/intro/install/ , or: brew install helm" helm version

    echo
    echo "Documentation gates"
    need vale   ""        "brew install vale , or https://vale.sh/docs/install"   vale --version
    need lychee ""        "brew install lychee , or https://lychee.cli.rs"        lychee --version

    echo
    echo "Repository"
    printf '  %-12s' "hooks"
    if [ "$(git config core.hooksPath || true)" = ".githooks" ]; then
      echo "on"
    else
      echo "off            run: just hooks"
      missing=$((missing+1))
    fi
    printf '  %-12s' "identity"
    email=$(git config user.email || true)
    if [ -z "$email" ]; then
      echo "unset          run: git config user.email you@example.com"
      missing=$((missing+1))
    else
      echo "$email"
    fi

    echo
    printf '  %-12s' "test db"
    if nc -z 127.0.0.1 15432 > /dev/null 2>&1; then
      echo "up on 15432"
    else
      echo "down           run: just db"
      missing=$((missing+1))
    fi

    echo
    if [ "$missing" -eq 0 ]; then
      echo "Everything this repository needs is here. Next: just gate"
    else
      echo "$missing things to fix, each with its command above."
      exit 1
    fi

# The pre-commit hook refuses a commit authored by an address that belongs to
# somebody else. A local git config once sent 62 commits in this repository to
# a GitHub account that was not the author's, and a config is exactly the kind
# of thing the next machine, the next clone, or a helpful tool quietly sets
# again. CI checks this too; the hook is here so the answer arrives before the
# push rather than after it.
#
# Local config rather than anything global, so it cannot affect another
# repository on this machine.
[doc("Point git at this repository's hooks, so commits are checked before they are written.")]
hooks:
    #!/usr/bin/env bash
    set -euo pipefail
    git config core.hooksPath .githooks
    echo "hooks       on   .githooks"
    printf 'identity    '
    if email=$(git config user.email) && [ -n "$email" ]; then
      echo "$email"
    else
      echo "UNSET -- run: git config user.email you@example.com"
      echo
      echo "A commit without an identity is attributed to nobody, and the hook" >&2
      echo "refuses it for the same reason it refuses the wrong address." >&2
      exit 1
    fi

# Squash merge a pull request, and prove the commit it created landed.
#
# See tools/prmerge for what it refuses and why: the required contexts report
# the literal word `success` on the pull request's exact head sha, that list is
# confirmed against branch protection, `mergeStateStatus` is read and never
# `mergeable`, and `--delete-branch` is never passed. After the merge it reads
# the commit back off the remote and refuses to report success until the merge
# commit is there. Three read only modes, all of which merge nothing:
# `-dry-run` checks everything and prints the command it would run,
# `-check-fields` asks the real API whether the field names this command reads
# still exist, and `-confirm-only` reads an already merged pull request and
# proves the commit it created landed.
[doc("Squash merge a pull request and prove the commit it created landed.")]
merge pr *args:
    go run ./tools/prmerge -pr {{pr}} {{args}}

# Start the Postgres the control plane suites need.
#
# pg_stat_statements is preloaded because the query regression work needs it and
# because of how it fails without it: `CREATE EXTENSION pg_stat_statements`
# succeeds on a server that never loaded the library, the view exists, and it
# records nothing. The tests then skip rather than fail, and a suite that skips
# reports ok. Preloading costs nothing for anybody who does not use it, and
# `track=all` counts statements inside functions and procedures, which is where
# an N+1 usually hides.
#
# The readiness loop below waits for a query to succeed rather than for the port
# to open. An open port is not an accepting database: the postgres image runs
# initdb against a temporary server and shuts it down before starting the real
# one, so both `nc -z` and `pg_isready` answer yes during a window when the next
# query fails with "the database system is shutting down". Getting this wrong is
# how a suite ends up skipping and reporting ok.
# Pinned by digest, because the tag moves and nothing updates it. The
# reasoning and the refresh procedure are in .github/workflows/ci.yml,
# above the af-cp-test container.
db:
    @docker rm -f af-cp-test > /dev/null 2>&1 || true
    docker run -d --name af-cp-test -p 15432:5432 \
      -e POSTGRES_PASSWORD=test -e POSTGRES_DB=antifailure postgres:17-alpine@sha256:18cfe3ef5e6815560c98237d6216d1e5119702fb0f3894c8785dd58b8bbe5d73 \
      -c shared_preload_libraries=pg_stat_statements \
      -c pg_stat_statements.track=all
    @echo "waiting for postgres"
    @for i in $(seq 1 90); do \
      docker exec af-cp-test psql -U postgres -d antifailure -tAc 'select 1' > /dev/null 2>&1 && break; \
      sleep 1; \
    done
    @docker exec af-cp-test psql -U postgres -d antifailure -tAc 'select 1' > /dev/null 2>&1 \
      || { echo "postgres never accepted a query"; exit 1; }
    @echo "up on 15432"
    @docker rm -f af-cp-target > /dev/null 2>&1 || true
    docker run -d --name af-cp-target -p 15433:5432 \
      -e POSTGRES_PASSWORD=test -e POSTGRES_DB=antifailure postgres:17-alpine@sha256:18cfe3ef5e6815560c98237d6216d1e5119702fb0f3894c8785dd58b8bbe5d73
    @for i in $(seq 1 90); do \
      docker exec af-cp-target psql -U postgres -d antifailure -tAc 'select 1' > /dev/null 2>&1 && break; \
      sleep 1; \
    done
    @docker exec af-cp-target psql -U postgres -d antifailure -tAc 'select 1' > /dev/null 2>&1 \
      || { echo "the second postgres never accepted a query"; exit 1; }
    @echo "up on 15433, the second cluster the copy tests need; export AF_TEST_TARGET_CLUSTER_URL=postgres://postgres:test@127.0.0.1:15433/antifailure"

# Remove them again.
db-down:
    @docker rm -f af-cp-test af-cp-target > /dev/null 2>&1 || true
    @echo "removed"

# The Supabase shaped Postgres for the branch golden refresh test.
#
# The test creates cluster wide roles so the cluster must be dedicated. The
# bootstrap superuser is named supabase_admin (not postgres) so the app role
# postgres can be a non superuser, exactly as Supabase provisions it. The
# provider declares Postgres 15 and 17 as branch engines (supabase.go
# Capabilities), so we use the same Postgres 17 image the other clusters use.
# Pinned by the same digest, because TestEveryPinnedImageAgreesOnOneDigest
# refuses a tree where the same image appears at two digests.
# A machine with no Docker can run a native Postgres 17 with initdb -U
# supabase_admin and the same role setup.
supabase-db:
    @docker rm -f af-supabase-fixture > /dev/null 2>&1 || true
    docker run -d --name af-supabase-fixture -p 15434:5432 \
      -e POSTGRES_USER=supabase_admin -e POSTGRES_PASSWORD=test -e POSTGRES_DB=postgres postgres:17-alpine@sha256:18cfe3ef5e6815560c98237d6216d1e5119702fb0f3894c8785dd58b8bbe5d73
    @echo "waiting for supabase fixture postgres"
    @for i in $(seq 1 90); do \
      docker exec af-supabase-fixture psql -U supabase_admin -d postgres -tAc 'select 1' > /dev/null 2>&1 && break; \
      sleep 1; \
    done
    @docker exec af-supabase-fixture psql -U supabase_admin -d postgres -tAc 'select 1' > /dev/null 2>&1 \
      || { echo "the supabase fixture postgres never accepted a query"; exit 1; }
    @echo "up on 15434; export AF_SUPABASE_FIXTURE_URL=postgres://supabase_admin:test@127.0.0.1:15434/postgres"

# Remove it again.
supabase-db-down:
    @docker rm -f af-supabase-fixture > /dev/null 2>&1 || true
    @echo "removed"

# The object storage the golden store round trip suites need.
#
# THE FAILURE THIS RECIPE AND ITS CI TWIN EXIST FOR. engine/internal/golden
# holds three round trip suites, one per remote store, and each one skipped
# when no server answered. The engine job set AF_REQUIRE_DOCKER,
# AF_REQUIRE_DATABASE and AF_REQUIRE_RUNNER and nothing for object storage, so
# on every pull request all three skipped, `go test` printed nothing for a skip
# as it always does, and the package reported ok having driven none of the four
# operations against a server. The hand written Signature Version 4 signing in
# store_s3.go, the account shared access signature in store_azure.go and the
# JSON API paths in store_gcs.go are what those suites are for, and a fixture
# cannot tell a correct signature from a plausible one.
#
# So the stores are PROVIDED rather than merely required. Setting
# AF_REQUIRE_OBJECT_STORE with no server to point it at turns a vacuous pass
# into a permanent red, which is a worse instrument and not a better one.
#
# This starts what ci.yml starts, at the same digests, deliberately, so a
# developer's run and the runner's run examine the same servers. The skip
# messages in store_test.go name this recipe.
#
# PINNED BY DIGEST, for the reason the Postgres above gives at length: a tag
# moves, nothing in this repository updates it, and the server a suite was read
# against then differs from the one it runs against by the publisher's
# schedule. The refresh procedure is the same one written above the af-cp-test
# container, and TestEveryPinnedImageAgreesOnOneDigest refuses a tree where
# this recipe and ci.yml name one image at two digests.
#
# MINIO NO LONGER COMES FROM MinIO, and ci.yml carries the long version of why.
# The publisher made `quay.io/minio/minio` and `quay.io/minio/mc` private on
# 2026-09-24, both official sources answer 401 anonymously, and the Docker Hub
# escape hatch that this comment used to describe had already closed: an
# anonymous pull token for docker.io/minio/minio comes back carrying an EMPTY
# access list. A fresh clone and a runner have no login for either.
#
# The replacement is Bitnami's build of MinIO's own source rather than a
# different S3 emulator, and that distinction is the whole point. TestS3Store
# exists to drive the Signature Version 4 signing that store_s3.go implements by
# hand against a server that REJECTS a wrong signature, so an emulator that
# verifies nothing would leave this recipe working and that suite green while
# proving nothing. Measured with a PUT carrying a valid SigV4 header and a
# signature of 64 zeroes: MinIO refuses it 403 SignatureDoesNotMatch, this image
# refuses it identically, and adobe/s3mock accepts it with 200.
#
# AND IT IS PULLED FROM OUR OWN REGISTRY NOW, which is what the sentence that
# used to end that paragraph asked for. It said the Bitnami pin was a stopgap and
# that the durable answer was a mirror in a registry we control.
# `mirror-object-store.yml` made that copy, and the reference below is
# `ghcr.io/antifailure/minio` at the SAME index digest, because `crane copy`
# moves manifests as bytes and a digest is taken over those bytes. The image a
# developer starts here is therefore byte for byte the one #579 measured.
#
# NO `docker login` IS NEEDED FOR IT, and that is deliberate rather than
# incidental. Our copy is readable anonymously, which was checked with a token
# request carrying no credential: the manifest reads 200 with a
# `docker-content-digest` equal to the digest below, both child manifests are
# present for amd64 and arm64, and every blob of both reads 200. A private
# mirror would have reintroduced the exact failure this escaped, because a fresh
# clone has no login, and the same measurement of the SAME copy on a Mac
# confirmed it runs and reports `DEVELOPMENT.2025-07-23T15-54-02Z` and refuses a
# signature of 64 zeroes with 403 SignatureDoesNotMatch.
#
# TestTheMirrorAndThePinsNameOneImage in tools/gatecheck is what holds this
# reference and the mirror's own source to one digest. The gate that used to do
# it, TestEveryPinnedImageAgreesOnOneDigest, groups on the name before the colon,
# so it stopped being able to see the two together the moment this line named a
# different registry from the source the mirror copies.
#
# THESE CREDENTIALS ARE FIXTURES AND NOT SECRETS, stated because a scanner
# cannot tell the difference and neither can somebody reading the diff. They
# are the defaults store_test.go already carries in tracked source, they grant
# access to a container on loopback on this machine, and MinIO refuses a root
# password under eight characters, which is the only reason this one is long.
stores:
    #!/usr/bin/env bash
    set -euo pipefail

    docker rm -f af-minio af-azurite af-fakegcs > /dev/null 2>&1 || true

    # `server` is still named, and dropping it would make the wait below lie.
    # This image's entrypoint runs a setup phase when its command is its own
    # run.sh, and that phase starts MinIO, configures `mc`, stops it and then
    # starts the real one, so the wait below breaks on a throwaway instance and
    # the `mc mb` underneath it fails with connection refused. Naming `server`
    # takes the entrypoint's other branch, `exec minio "$@"`, and skips the
    # setup phase. The directory is the image's own because it runs as uid 1001
    # and cannot write one at the root. ci.yml says all of this at length.
    docker run -d --name af-minio -p 19000:9000 \
      -e MINIO_ROOT_USER=aftestaccess -e MINIO_ROOT_PASSWORD=aftestsecret123 \
      ghcr.io/antifailure/minio:2025.7.23-debian-12-r5@sha256:6dabb4a2088c9a79908de3bc05f4586c23ad2182c8908e7e3acbf61c1467fb20 \
      server /bitnami/minio/data > /dev/null
    # No `-f`, because the wait is for a RESPONSE rather than for a 200, which
    # is also what the suite's own reachability probe asks for.
    for _ in $(seq 1 60); do
      curl -s -o /dev/null http://127.0.0.1:19000/minio/health/live && break
      sleep 1
    done
    curl -s -o /dev/null http://127.0.0.1:19000/minio/health/live \
      || { docker logs af-minio; echo "minio never answered"; exit 1; }
    # The bucket, because the store deliberately does not create one: a product
    # that quietly creates buckets is a product that quietly creates bills, and
    # store_test.go says so at both the S3 and the GCS suite. `mc` ships inside
    # the MinIO image, so this needs no second image and no second pin.
    docker exec af-minio mc alias set af http://127.0.0.1:9000 \
      aftestaccess aftestsecret123 > /dev/null
    docker exec af-minio mc mb --ignore-existing af/afgoldens > /dev/null
    # Proof rather than hope: the bucket the suite will address, read back.
    docker exec af-minio mc ls af/afgoldens > /dev/null
    echo "minio up on 19000, bucket afgoldens"

    docker run -d --name af-azurite -p 11000:10000 \
      mcr.microsoft.com/azure-storage/azurite:3.37.0@sha256:830430c1da1a2d537e08f3e6764dd1f5ae00cf0346bcaf625b968ec3f0971fd5 \
      azurite-blob --blobHost 0.0.0.0 > /dev/null
    for _ in $(seq 1 60); do
      curl -s -o /dev/null "http://127.0.0.1:11000/devstoreaccount1?comp=list" && break
      sleep 1
    done
    curl -s -o /dev/null "http://127.0.0.1:11000/devstoreaccount1?comp=list" \
      || { docker logs af-azurite; echo "azurite never answered"; exit 1; }
    echo "azurite up on 11000"

    # fake-gcs-server rather than an official emulator because Google ships
    # none for Cloud Storage, which TestGCSStore says at length and names as a
    # real dependency on somebody else's project.
    #
    # No tag in front of this one, and that is deliberate rather than sloppy.
    # engine/pkg/emulator/testdata/probe pins fake-gcs-server at this exact
    # digest and names no tag, because it is what `latest` pointed at rather
    # than a numbered release. Naming a version here would have made the
    # repository run two different fake-gcs-servers, which is what
    # TestEveryPinnedImageAgreesOnOneDigest refuses.
    docker run -d --name af-fakegcs -p 14453:4443 \
      fsouza/fake-gcs-server@sha256:797ce226d62f947c009dc40246b30cfb456b8473d8241407f9d6f2c04e4d69ef \
      -scheme http -backend memory > /dev/null
    for _ in $(seq 1 60); do
      curl -s -o /dev/null "http://127.0.0.1:14453/storage/v1/b?project=af" && break
      sleep 1
    done
    curl -s -o /dev/null "http://127.0.0.1:14453/storage/v1/b?project=af" \
      || { docker logs af-fakegcs; echo "fake-gcs-server never answered"; exit 1; }
    echo "fake-gcs-server up on 14453"
    echo "the three golden stores are up; export AF_REQUIRE_OBJECT_STORE=1 to make an absent one fail rather than skip"

# Remove them again.
stores-down:
    @docker rm -f af-minio af-azurite af-fakegcs > /dev/null 2>&1 || true
    @echo "removed"

# Install the JavaScript dependencies.
deps:
    #!/usr/bin/env bash
    set -euo pipefail

    # Every workspace in the tree, found rather than listed. This named web and
    # runner, which is two of the eight lockfiles here, so `just deps` on a
    # fresh clone left www, docs, console, api, ee/web and examples/next-app
    # uninstalled and said nothing. `just installcheck` points people at this
    # recipe, and advice that installs a quarter of the tree is worse than none.
    #
    # ee/web last, because its four packages resolve @antifailure/db and
    # @antifailure/api out of web/ with file: dependencies. `npm ci` there
    # before web exists SUCCEEDS and leaves a tree that does not work: the links
    # resolve to source directories whose own dependencies are absent, and
    # `npm run typecheck` then reports five implicit-any errors inside
    # web/packages/db/src/schema.ts, in a file nobody touched. The order is read
    # from the lockfile rather than from this comment: a workspace whose
    # lockfile links outside its own directory goes last.
    #
    # `ci` for all of them, including ee/web. ci.yml uses `install` there and
    # this followed it until running both showed the difference: `ci` works, and
    # `install` rewrites ee/web/package-lock.json and chmods two files in web/.
    # The verb was never the point. The order always was.
    linked=()
    plain=()
    while IFS= read -r lock; do
      dir=${lock#./}; dir=${dir%/package-lock.json}
      if node -e "const p=require('./$lock').packages||{};process.exit(Object.values(p).some(e=>e.link&&String(e.resolved||'').startsWith('..'))?0:1)"; then
        linked+=("$dir")
      else
        plain+=("$dir")
      fi
    done < <(find . -name package-lock.json -not -path '*/node_modules/*' | sort)

    for dir in "${plain[@]}"; do
      echo "  $dir"
      npm --prefix "$dir" ci --no-audit --no-fund
    done
    for dir in "${linked[@]}"; do
      echo "  $dir (last, because it links into another workspace)"
      npm --prefix "$dir" ci --no-audit --no-fund
    done

# ---------------------------------------------------------------------------
# Build
# ---------------------------------------------------------------------------

# Build the af binary into bin/af with commit and build date stamps.
# A binary built without the stamp reports commit none which made a proof run unable to say which source it ran.
build:
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p bin
    commit=""
    date=""
    if git rev-parse --git-dir > /dev/null 2>&1; then
      commit="$(git rev-parse --short=12 HEAD)"
      if [ -n "$(git status --porcelain --untracked-files=no)" ]; then
        commit="${commit}-dirty"
      fi
      date="$(git show -s --format=%cI HEAD)"
      (cd engine && go build -trimpath \
        -ldflags "-X github.com/antifailure/antifailure/engine/internal/cli.Commit=$commit -X github.com/antifailure/antifailure/engine/internal/cli.BuildDate=$date" \
        -o ../bin/af ./cmd/af)
    else
      (cd engine && go build -o ../bin/af ./cmd/af)
    fi
    echo "bin/af"
    ./bin/af version

# Build it the way a release does, so the version is stamped.
#
# Through the same script the publish workflow calls, rather than a copy of the
# build command. The copy is what broke it: this recipe and the release workflow
# both stamped BuildDate with $(date -u), the two drifted apart in every other
# respect over time, and `just reproducible` could not see the shipping build
# because it was comparing this one.
#
# It produces the real artifact, archive and all, so that what a developer
# builds is what a user downloads.
build-release version="dev":
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p bin
    bare="{{version}}"; bare="${bare#v}"
    ./tools/release/build.sh "$(go env GOOS)" "$(go env GOARCH)" \
      "$bare" "$(git rev-parse HEAD)" "$(git show -s --format=%cI HEAD)" \
      dist stage
    cp "stage/antifailure_${bare}_$(go env GOOS)_$(go env GOARCH)/af" bin/af
    ./bin/af version

# ---------------------------------------------------------------------------
# Test
# ---------------------------------------------------------------------------

# The unit and property tests, everywhere.
test: test-engine test-tools test-web test-runner test-site-api

test-engine:
    go run ./tools/enginetest .

# The engine's short tests, as the fast lane runs them. Same packages as
# `test-engine`, but -short and no -count=1, so Go's test cache decides what
# reruns: an unchanged package costs nothing. Tests that need Docker or Postgres
# skip without their AF_REQUIRE_* variables, so this never starts a container.
# CI's engine job runs the same packages with -race, the databases and Docker;
# that is the full answer, and `just gate-full` runs it.

# Go test packages in the engine, short mode, cached.
test-engine-fast:
    cd engine && go test ./... -short

# Exercise checkout evidence on hosts without an Android emulator.
test-android-shop:
    cd examples/android-orders && GOWORK=off go test -json ./...

# G4. The coverage thresholds in the build plan's C.5, per package.
#
# Two recipes rather than one, because producing the profile needs the whole
# engine suite with a Docker daemon and a Postgres and takes the better part of
# an hour, while checking it takes a moment. A single recipe would mean nobody
# could look at the numbers without paying for the run again.
#
# -coverpkg over the whole module on purpose: without it a package's number
# counts only what its OWN tests reached, so a package exercised end to end by
# the conformance suite reads as untested. C.5 says the integration tests count.
coverage-profile:
    cd engine && go test ./... -count=1 -coverpkg=./... -coverprofile=../{{reports}}/coverage.out -timeout 60m

coverage:
    go run ./tools/coverage -profile {{reports}}/coverage.out

# -count=1 because the cache cannot see what these read.
#
# go test caches on the files a test opens UNDER ITS OWN MODULE. Several gates
# here read the repository root, which is outside tools/, and tools/installsh
# runs install.sh through sh, so nothing in the package opens it at all. A
# deliberately broken install.sh was reported ok from cache: the only gate
# protecting the installer went green without running.
test-tools:
    python3 -B -m unittest discover -s tools -p test_tasks.py
    cd tools && go test ./... -count=1 -timeout 5m

# The vendor's own SDK, against the emulator, with no endpoint override.
#
# Its own recipe rather than part of test-tools for two reasons that are both
# about honesty. It starts a container and pulls half a gigabyte the first
# time, so it cannot live inside a five minute timeout; and it is gated on
# AF_EMULATOR_SDK so that a run without a Docker daemon says it did not run
# rather than reporting ok having skipped itself.
#
# 40m here and 20m in ci.yml, on purpose. This is the cold case: a first run on
# a laptop pulls half a gigabyte over a home connection. A runner has neither
# that connection nor that much of its job's clock left, and a step whose
# timeout outlasts the job it lives in can never fire, because the job dies
# first and reports `cancelled` with no stack and no test name. ci.yml holds a
# number that fits inside its job and says so there.
test-emulator:
    cd tools && AF_EMULATOR_SDK=1 go test ./emulatorcheck/ -count=1 -timeout 40m

test-web:
    go run ./tools/installcheck . web || npm --prefix web ci --no-audit --no-fund
    npm --prefix web test --workspaces --if-present

test-runner:
    #!/usr/bin/env bash
    set -eu
    go run ./tools/installcheck . runner || npm --prefix runner ci --no-audit --no-fund
    # The desktop tests drive real applications and take over the owner's screen
    # on macOS. A local gate skips them, and says so in its log, while CI (Linux,
    # where they skip with a named reason) and `AF_REQUIRE_DESKTOP=1 just
    # test-runner` are where they count.
    if [ "$(uname -s)" = "Darwin" ] && [ -z "${CI:-}" ] && [ -z "${AF_REQUIRE_DESKTOP:-}" ]; then
      export AF_SKIP_DESKTOP=1
    fi
    npm --prefix runner test

# The optional SDK and a real agent replay, including negative controls.
test-agent-replay:
    npm --prefix sdk/typescript ci --no-audit --no-fund
    npm --prefix sdk/typescript run typecheck
    npm --prefix sdk/typescript test
    npm --prefix sdk/typescript run build
    just build
    npm --prefix sdk/typescript run test:e2e

# The marketing site's own backend: api/, one anonymous write endpoint and the
# catch-all that answers everything else. Its own package rather than a
# workspace, because Static Web Apps deploys that directory as it stands.
test-site-api:
    npm --prefix api ci --no-audit --no-fund
    npm --prefix api test

# The console's own unit tests.
#
# console/ is a separate npm project with its own lockfile, not one of web/'s
# workspaces, so `npm test --workspaces` never reaches it and a test file added
# there would be decoration. This recipe is what makes it a gate.
#
# It exists because gatecheck refused the ci.yml step that introduced it, which
# is this file's promise working: a gate is the command AND the directory it
# runs in, so CI running `npm test` in console while nothing here did was the
# drift the comment at the top of this file says cannot happen. Before the
# build, as in CI, because it is seconds against minutes and a failure here is
# about the code rather than about Next.
test-console:
    go run ./tools/installcheck . console || npm --prefix console ci --no-audit --no-fund
    npm --prefix console test

# The marketing site's beacon.
#
# www/ is a separate npm project too, not one of web/'s workspaces, so the same
# argument the console recipe makes applies here: `npm test --workspaces` never
# reaches it and a test file there would be decoration. The beacon decides what
# is measured, how long a session lasts, when a failed request is retried and
# who is a crawler, and until this suite existed not one of those rules could be
# loaded by a runner at all, because the file imported next/navigation.
#
# Before the build, as in CI, and for the same reason: seconds against minutes,
# and a failure here is about the beacon rather than about Next.
test-site-beacon:
    go run ./tools/installcheck . www || npm --prefix www ci --no-audit --no-fund
    npm --prefix www test

# Fanned out over ee/web's workspaces rather than naming each package, so an
# enterprise package added later is covered without editing this or CI. Naming
# them by hand is how two of them ended up untested.
test-ee:
    # The control plane's dependencies BEFORE the Go tests, and that order is
    # now load bearing rather than incidental.
    #
    # Two suites under ee/engine/compliance can only run with them present. The
    # audit chain drift guard re-runs web/packages/db/src/audit.ts and requires
    # it to still produce the recorded vectors. The pack suite seeds a real
    # control plane, applying the real migrations and appending every audit
    # entry through the real appendAudit, and then runs the SOC 2 and HIPAA
    # packs against it. Both used to sit behind this line, so both skipped in
    # the one place that has a Postgres to run them against. A suite that skips
    # wherever it could have run is a suite nothing schedules.
    #
    # web comes first of the two installs because ee/web's packages resolve
    # @antifailure/db and @antifailure/api out of web/ with file: dependencies,
    # and `npm ci` in ee/web with web absent succeeds and leaves a tree whose
    # typecheck fails inside web/packages/db/src/schema.ts.
    go run ./tools/installcheck . web || npm --prefix web ci --no-audit --no-fund
    cd ee/engine && GOWORK=off go build ./... && GOWORK=off go vet ./... && GOWORK=off AF_COMPLIANCE_EVIDENCE_DIR="{{justfile_directory()}}/{{reports}}/compliance" go test ./... -race -count=1 -timeout 15m
    go run ./tools/installcheck . ee/web || npm --prefix ee/web ci --no-audit --no-fund
    npm --prefix ee/web run typecheck
    npm --prefix ee/web test

# The SOC 2 and HIPAA packs, run against a real Postgres, publishing what they
# found.
#
# WHY THIS EXISTS SEPARATELY from `just test-ee`, which already runs it.
# A run against a real control plane was once claimed that nobody could repeat,
# and the repair is not only that a job runs it. Somebody
# told the packs are proven needs one command to type and a document to read
# afterwards. This is that command. It writes soc2.md, hipaa.md, their JSON
# forms and a coverage note saying what the run did NOT check into
# {{reports}}/compliance.
#
# It needs a Postgres and it needs web/'s dependencies, because the audit chain
# it verifies has to be written by the control plane's own appendAudit rather
# than by the verifier. Point AF_TEST_DATABASE_URL at your own server: it
# creates a database of its own there and drops it afterwards, so it never
# reads or writes the one you name. With no server at all it SKIPS and says so,
# unless AF_TEST_DATABASE_URL or AF_REQUIRE_DATABASE=1 states that one was
# supposed to be there, which turns the skip into a failure.
#
# The SOC 2 and HIPAA packs against a real Postgres, publishing what they found.
compliance:
    go run ./tools/installcheck . web || npm --prefix web ci --no-audit --no-fund
    cd ee/engine && GOWORK=off AF_COMPLIANCE_EVIDENCE_DIR="{{justfile_directory()}}/{{reports}}/compliance" go test ./compliance -count=1 -v -timeout 10m
    @echo
    @if [ -f "{{reports}}/compliance/coverage.md" ]; then \
      cat "{{reports}}/compliance/coverage.md"; \
     else \
      echo "No evidence was published, so the suite skipped. It says why above."; \
     fi

# The Kubernetes runtime, against a real cluster.
#
# WHY THIS EXISTS. The runtime conformance suite in engine/conformance is the
# only thing that decides whether a runtime is proved, and the Kubernetes one
# had no command anybody could type. It is gated behind AF_KUBE_CONTEXT, which
# is REQUIRED rather than defaulted to the current kubectl context, because the
# suite creates namespaces, deletes namespaces and runs pods that try to reach
# the internet, and a default would eventually run all of that against
# somebody's real cluster. So the answer was a paragraph of setup nobody
# repeated, and the numbers quoted from it came from runs that could not be
# reproduced. This is the command.
#
# It does NOT default the variable away. It creates a throwaway cluster, names
# that cluster's own context in AF_KUBE_CONTEXT, and deletes it afterwards. The
# guard is unchanged for everybody else: run the suite by hand and it still
# refuses to move until you name a cluster yourself.
#
# This runs in the dedicated Kubernetes conformance workflow, on an isolated
# runner. It needs a NetworkPolicy enforcing cluster and image imports before
# the first behaviour runs. The ordinary pull request gate stays separate.
# The JSON result reader refuses a missing, skipped or failed behaviour, and
# the workflow retains the actual test events as its evidence.
#
# k3d rather than kind, and that is not a preference. k3s enables its
# NetworkPolicy controller by default, and kind's default CNI has historically
# accepted a NetworkPolicy and enforced nothing, which is the exact cluster the
# runtime's own containment probe exists to refuse. Either tool works with the
# suite; only one of them starts out able to say no.
#
# AF_KEEP_CLUSTER=1 leaves the cluster up so a failed behaviour can be read out
# of it with kubectl. Nothing else is configurable, and the suite's own knobs
# are deliberately not passed through: AF_SKIP_SLOW would drop a behaviour from
# a run whose whole purpose is the count.

# Every runtime conformance behaviour against a throwaway k3d cluster.
k8s-conformance cluster="af-conformance":
    #!/usr/bin/env bash
    set -euo pipefail
    for tool in k3d kubectl docker; do
      command -v "$tool" > /dev/null || { echo "$tool is not installed"; exit 1; }
    done
    # Refused rather than reused, and refused rather than deleted. A cluster
    # already carrying this name is either a previous run that died or somebody
    # else's, and this recipe cannot tell those apart. Deleting the second kind
    # is the one unrecoverable thing it could do, so it does neither and says
    # the command to type.
    #
    # THREE outcomes, not two, and this recipe got that wrong while it was
    # being written. `k3d cluster get <name>` exits 1 when the cluster is
    # absent AND when the Docker daemon cannot be reached, which was proved by
    # pointing DOCKER_HOST at a socket that does not exist and reading the two
    # identical exit codes. On a machine whose daemon is answering
    # intermittently that guard reads "I could not ask" as "it is not there"
    # and creates over a cluster that is already running. A listing separates
    # them: `k3d cluster list` exits zero with no rows when there is genuinely
    # nothing, and non-zero when it could not look.
    if ! clusters=$(k3d cluster list --no-headers 2>&1); then
      echo "the Docker daemon did not answer, so whether a cluster named"
      echo "{{cluster}} already exists is unknown. Nothing was created."
      echo "$clusters"
      exit 1
    fi
    if printf '%s\n' "$clusters" | awk '{print $1}' | grep -qx '{{cluster}}'; then
      echo "a k3d cluster named {{cluster}} already exists."
      echo "if it is a leftover of this recipe: k3d cluster delete {{cluster}}"
      exit 1
    fi
    keep="${AF_KEEP_CLUSTER:-}"
    cleanup() {
      if [ -n "$keep" ]; then
        echo "AF_KEEP_CLUSTER is set, so {{cluster}} is still up."
        echo "delete it with: k3d cluster delete {{cluster}}"
        return
      fi
      k3d cluster delete {{cluster}} > /dev/null 2>&1 || true
    }
    trap cleanup EXIT
    # One node. The suite runs a sidecar, a probe pod and several services per
    # behaviour, and a multi node cluster on a laptop buys nothing the suite
    # asks about while costing memory the Docker daemon needs.
    #
    # --kubeconfig-switch-context=false because this machine is shared. A
    # recipe that repointed `kubectl` at its own throwaway cluster would make
    # the next unqualified kubectl command in another terminal talk to
    # something that is about to be deleted.
    k3d cluster create {{cluster}} --servers 1 --agents 0 \
      --image rancher/k3s:v1.35.5-k3s1@sha256:2074403abe1bded11ef3dde09d457e13be8e0b64c218b1c4f8269b4565cfbc65 \
      --port '127.0.0.1:80:80@loadbalancer' \
      --kubeconfig-switch-context=false --wait --timeout 10m
    ctx="k3d-{{cluster}}"
    # The ingress behavior must run too. This public wildcard DNS spelling
    # resolves only to loopback; the listener is not exposed on other hosts.
    python3 -c 'import socket; assert socket.gethostbyname("proof.127.0.0.1.sslip.io") == "127.0.0.1"'
    kubectl --context "$ctx" -n kube-system wait --for=create deployment/traefik --timeout=5m
    kubectl --context "$ctx" -n kube-system rollout status deployment/traefik --timeout=5m
    kubectl --context "$ctx" wait --for=condition=Ready nodes --all --timeout=5m
    # AF_SKIP_SLOW is removed rather than passed through, and it is announced
    # when it was there. The suite reads it and drops a behaviour, and the
    # point of this recipe is the count: a run that quietly measured one fewer
    # than it reported is the failure the whole status row is recovering from.
    if [ -n "${AF_SKIP_SLOW:-}" ]; then
      echo "AF_SKIP_SLOW was set and is being ignored: this run measures every behaviour."
    fi
    # -json so the run records one verdict per behaviour. Without it a passing
    # package prints the word ok and a duration, which reads the same for the
    # whole roster and for the six a filter left. The events are what
    # tools/runtimeproof.py reads, and what the workflow keeps as its artifact.
    mkdir -p .gate-reports
    set +e
    (cd engine && env -u AF_SKIP_SLOW AF_KUBE_CONTEXT="$ctx" AF_KUBE_DOMAIN=127.0.0.1.sslip.io \
      flock /tmp/af-gobuild.lock go test ./internal/runtime/k8s -run '^(TestConformance|TestImmediateStartupCannotBypassContainment|TestTheBrowserIsAnsweredByTheClustersSidecar|TestAServiceThatFailsIsToldFromOneThatWasStopped)$' -count=1 -json -timeout 90m) \
      > .gate-reports/k8s-runtime.jsonl
    result=$?
    set -e
    python3 tools/runtimeproof.py .gate-reports/k8s-runtime.jsonl
    exit "$result"

# The numbers this repository is allowed to quote.
#
# No number is quotable unless the harness that produced it is in this
# repository, the methodology is published beside it, and a customer can run it
# against their own stack and get their own number. That is not a tax, it is
# the pitch: "here is the number, here is the harness, run it on your data" is
# a claim a slide cannot make. A number older than the code that produced it is
# withdrawn rather than rounded, so each run writes a dated report.
# The GCP emulator surface: what an unmodified vendor SDK reaches, which hosts
# it needs before its first call, and what each pinned image costs to pull.
#
# Separate from `benchmark` above because it needs node and python rather than
# a database, and because the half of it that needs Docker can be run on its
# own. CONTAINERS=1 runs the storage half against the real fake-gcs-server
# instead of against the observer that only records what the client asked for.
# Without it, the container half is NOT measured and the report says so rather
# than filling the row with an estimate.
benchmark-emulators:
    #!/usr/bin/env bash
    set -euo pipefail
    stamp=$(date -u +%Y-%m-%d)
    out="$(pwd)/benchmarks/${stamp}-gcp-emulator-probe.md"
    mkdir -p benchmarks
    AF_PROBE_OUT="$out" engine/pkg/emulator/testdata/probe/run.sh
    echo "wrote benchmarks/${stamp}-gcp-emulator-probe.md"

benchmark:
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p {{reports}}
    stamp=$(date -u +%Y-%m-%d)
    # Absolute, because `go test` runs a test binary with the PACKAGE
    # directory as its working directory rather than the one just was invoked
    # from. A relative path here wrote the report into engine/internal.
    out="$(cd {{reports}} && pwd)/benchmark-datastores-${stamp}.md"
    score="$(cd {{reports}} && pwd)/benchmark-fidelity-score-${stamp}.md"
    cd engine && AF_BENCHMARK_OUT="$out" \
      go test ./internal/fidelity -run TestBenchmarkDatastoresPerEnvironment -count=1
    echo "wrote {{reports}}/benchmark-datastores-${stamp}.md"
    # The fidelity score before and after the topology and golden datastore
    # dimensions, on one analytics shaped manifest. The before half is a report
    # recorded from an older checkout rather than computed here, because a
    # before number produced by the after code is a simulation of the old
    # instrument rather than a measurement of it.
    AF_SCORE_BENCHMARK_OUT="$score" \
      go test ./internal/fidelity -run TestBenchmarkTheFidelityScoreBeforeAndAfter -count=1
    echo "wrote {{reports}}/benchmark-fidelity-score-${stamp}.md"
    # The share of production the twin holds, per table. Its before half is the
    # report the instrument at d02fc3de printed for the same observation, which
    # called a twin holding 0.0028 percent of production a reproduction of it.
    # It writes into benchmarks/ rather than into the gitignored reports, for
    # the reason the provider and cross store halves do: a number a customer is
    # quoted has to be readable without running anything.
    AF_VOLUME_BENCHMARK_OUT="$(cd .. && pwd)/benchmarks/${stamp}-volume-share.md" \
      go test ./internal/fidelity -run TestBenchmarkTheShareOfProductionInTheTwin -count=1
    echo "wrote benchmarks/${stamp}-volume-share.md"
    # The share of production's traffic a load run actually sends. Its before
    # half is the report the instrument at bfa35d94 printed for the same
    # observation, which called four hand written routes a reproduction of
    # production's traffic while a migration held nine relations locked
    # underneath a run that reported nothing wrong. It writes into benchmarks/
    # for the same reason the volume half does.
    AF_TRAFFIC_BENCHMARK_OUT="$(cd .. && pwd)/benchmarks/${stamp}-traffic-coverage.md" \
      go test ./internal/fidelity -run TestBenchmarkTheShareOfProductionTheRunSends -count=1
    echo "wrote benchmarks/${stamp}-traffic-coverage.md"
    # The database providers, which is a different question and a different
    # report: how long the first golden takes and how long a
    # branch takes, per provider. It is slow on purpose, because it creates
    # databases of the sizes in AF_BENCHMARK_ROWS and copies them.
    # AF_PGURL_ADMIN_URL, or AF_TEST_DATABASE_URL, says which Postgres to run
    # it against; without either it uses the one `just db` starts.
    #
    # The halves write to different places and the difference is not settled:
    # this one and the cross store one below write into benchmarks/, which is
    # committed, because a number a customer is quoted has to be readable
    # without running anything, and the two fidelity halves above write into
    # {{reports}}/, which is gitignored. The sentence used to say "the two
    # halves" and there are four now.
    AF_BENCHMARK=1 go test ./internal/db/pgurl -run TestBenchmark -v -count=1 -timeout 60m
    # The cross store number, which is a third question again: of the
    # identifiers that appear in more than one of an environment's stores, how
    # many mask to the same value in all of them. It writes into benchmarks/
    # for the same reason the provider half does, and it is the one figure here
    # that is only quotable at 100 percent, because anything less is a broken
    # join rather than a slower one. It needs a ClickHouse; without one, and
    # without AF_TEST_CLICKHOUSE_URL, it starts and removes a container.
    AF_BENCHMARK=1 go test ./internal/masking -run TestBenchmarkCrossStoreJoinKeys \
      -v -count=1 -timeout 30m
    # Events in the twin, which was zero: a manifest could declare a second
    # store and nothing copied anything into it, so every chart in the
    # environment drew nothing. This one loads a production shaped events
    # table, refreshes a golden of it, masks it, verifies it, branches it, and
    # reports the count beside the refresh and branch times. It writes into
    # benchmarks/ for the same reason the two above do, and it takes its size
    # from AF_BENCHMARK_EVENTS so that a customer can run it at their own row
    # count. It needs a ClickHouse; without one, and without
    # AF_TEST_CLICKHOUSE_URL, it starts the machine's managed server.
    AF_BENCHMARK=1 go test ./internal/datastore/clickhouse -run TestBenchmarkEventsInTheTwin \
      -v -count=1 -timeout 60m
    # The Aurora provider, which is a different question again: what a BRANCH
    # costs, at a volume the control plane reports as one gigabyte and at one
    # it reports as a terabyte. It publishes the control plane calls and the
    # database connections, and it prints UNMEASURED for the wall clock,
    # because that number belongs to AWS and no test here has an account. It
    # is its own module, so GOWORK is off.
    (cd ../ee/engine && AF_BENCHMARK=1 GOWORK=off go test ./db/aurora \
      -run TestBenchmarkBranchIsFlatInTheSizeOfTheVolume -v -count=1 -timeout 30m)
    # The RDS provider, which answers the same question with a refusal for
    # half of it. A snapshot restore's wall clock is AWS provisioning an
    # instance and hydrating a volume, neither of which happens here and no
    # AWS account was available, so the report prints UNMEASURED for the
    # numbers the table wants and measures the control plane work and the one
    # database connection a branch makes instead. Its own module, so GOWORK is
    # off.
    (cd ../ee/engine && AF_BENCHMARK=1 GOWORK=off go test ./db/rds \
      -run TestBenchmarkWhatABranchCosts -v -count=1 -timeout 60m)
    # What one documentation answer costs an agent, against what the whole
    # documentation set would cost it. It is the one benchmark here that needs
    # no database, no daemon and no network: the corpus is compiled into the
    # binary, so a customer runs it in a second. It writes into benchmarks/
    # for the same reason the provider and cross store halves do.
    AF_DOCS_BENCHMARK_OUT="$(cd .. && pwd)/benchmarks/${stamp}-documentation-context.md" \
      go test ./internal/docs -run TestBenchmarkTheContextOneAnswerCosts -count=1
    echo "wrote benchmarks/${stamp}-documentation-context.md"
    # How long a privileged action takes to reach the organization's SIEM, and
    # how long an undeliverable one takes to become durable on disk while the
    # receiver is down. It lives in the enterprise module, so GOWORK=off and a
    # separate cd: ee/engine is deliberately outside the workspace and building
    # it with the workspace on gives a misleading result.
    #
    # With no receiver configured it measures loopback, which is the delay this
    # product is responsible for and nothing else. Set
    # AF_AUDIT_BENCHMARK_SYSLOG_ADDRESS and AF_AUDIT_BENCHMARK_WEBHOOK_URL to
    # measure the whole path against your own collector; the report says which
    # of the two it did, per row, rather than mixing them.
    cd ../ee/engine && GOWORK=off AF_BENCHMARK=1 \
      AF_AUDIT_BENCHMARK_OUT="$(cd ../.. && pwd)/benchmarks/${stamp}-audit-stream-latency.md" \
      go test ./auditsink -run TestBenchmarkTheDelayFromAnActionToItsArrival -count=1
    echo "wrote benchmarks/${stamp}-audit-stream-latency.md"

# The fast ones, for a tight loop.
test-short:
    cd engine && go test ./... -short -count=1 -timeout 10m

# ---------------------------------------------------------------------------
# The individual gates
# ---------------------------------------------------------------------------

vet:
    cd engine && go vet ./...

fmt:
    gofmt -w engine tools

fmt-check:
    #!/usr/bin/env bash
    # gofmt failing is a failure here, and it was not. It exits non-zero on a
    # file it cannot parse and lists nothing for that file, so an empty list
    # from a gofmt that had stopped read as "formatted". ci.yml's Format step
    # runs under `bash -e` and stops on the same thing, so a syntax error in a
    # file this machine never compiles, keyring_windows.go on a Mac, was green
    # here and red there.
    if ! unformatted=$(gofmt -l engine tools); then
      echo "gofmt could not read every file, so nothing here was checked for formatting."
      echo "Fix what it reports above, then run: just fmt-check"
      exit 1
    fi
    if [ -n "$unformatted" ]; then
      echo "These files are not formatted. Run: just fmt"
      echo "$unformatted"
      exit 1
    fi
    echo "formatted"

# Every error code is documented and every documented code is reachable.
errcheck:
    go run ./tools/errcheck .

# Every lint finding has an identifier, and every identifier ever handed out is
# still spoken for.
#
# The rule name is prose and moves as the rules sharpen. The number does not,
# and this is what keeps that true: a rule with no entry, an entry for a rule
# that is gone, and an identifier that has left the catalogue since it was
# registered are all failures here.
lintcheck:
    go run ./tools/lintcheck .

# No event type has been taken away and the envelope still has its fields.
#
# The catalog gains a type most weeks and that is compatible. Losing one is not,
# and nothing was watching for it: the schema is generated from the Go type and
# the catalog, so deleting a type or a field regenerates cleanly and the diff is
# green. engine/internal/events/stream.register.json is what version 1 promised,
# and this refuses to let any of it go.
eventcheck:
    go run ./tools/eventcheck .
# The Go packages version 1 promised, and the ones it deliberately did not.
# Also the leak that makes the difference meaningless: a stable signature
# naming a type an outside caller has no way to write.
surfacecheck:
    go run ./tools/surfacecheck .

# The release stamps version variables that exist, and stamps every one it
# declares.
ldcheck:
    go run ./tools/ldcheck .

# The publish workflow publishes every asset it signs, and the job that signs
# holds the token that keyless signing needs. It runs on every build, so a
# mistake here reaches customers before anybody reads the log.
publishcheck:
    go run ./tools/publishcheck .

# Nothing in the tree looks like a live credential.
scanrepo:
    go run ./tools/scanrepo .

# Every af command shown in the docs is a command that exists.
# -count=1 for the same reason test-tools needs it, proven the same way.
#
# This test reads docs/src/content/docs and examples/, both outside the engine
# module, so nothing it depends on is anything the cache watches. Measured: a
# documentation page was edited to read `af init --wat`, a flag that does not
# exist, and `just docexamples` answered "ok (cached)". The same test with
# -count=1 failed on it immediately. CI already passes -count=1 through
# `go test ./...`, so this was a local-only lie, and a local-only lie is the
# worst kind here: CONTRIBUTING promises a green `just gate` means a green CI.
docexamples:
    cd engine && go test ./internal/cli -run TestEveryCommandInTheDocsExists -count=1

# The punctuation this project does not use.
licensecheck:
    go run ./tools/licensecheck .

prosecheck:
    go run ./tools/prosecheck .

# No commit on this branch attributes itself to whatever wrote it.
#
# CLAUDE.md: "No attribution trailers. No Generated with Claude, no
# Co-Authored-By, nothing of that shape, anywhere." prosecheck cannot see a
# commit message, because a commit message is not a tracked file, and the check
# inside prmerge only ever saw the body prmerge itself was about to write. This
# reads the commits the branch adds, which is the surface where the trailer is
# actually appended.
#
# Local and offline, unlike prmerge's other modes: no pull request to point at
# and nothing asked of the API, which is why this one belongs in `gate` and the
# field check does not.
#
# The range falls back to the last commit when origin/main is not fetched, so a
# shallow or offline clone checks something rather than erroring. It says which
# range it used either way.
attribution:
    #!/usr/bin/env bash
    set -euo pipefail
    if base=$(git merge-base origin/main HEAD 2>/dev/null); then
      range="${base}..HEAD"
    else
      echo "origin/main is not here, so this checks HEAD alone. Fetch it to check the branch."
      # HEAD^! is HEAD without its parents, which is HEAD alone. This read
      # HEAD~0..HEAD, and HEAD~0 is HEAD: a range from a commit to itself holds
      # nothing, so the sentence above was printed and no commit was read.
      range="HEAD^!"
    fi
    go run ./tools/prmerge -check-attribution "$range"

# Every number on the site that reads as a measurement has a stated source.
#
# The site rendered an invented "fid 87%" fidelity score on two product pages.
# It was drawn client side, so curl found no "87" in the HTML and every cheap
# audit came back clean. This reads the source instead.
figurecheck:
    go run ./tools/figurecheck .

# Every sentence that enumerates the egress modes enumerates the real ones,
# read from schemas/manifest.v1.json rather than from a second copy of the list.
modecheck:
    go run ./tools/modecheck .

# No address published anywhere in this tree sends a reader into silence.
#
# CODE_OF_CONDUCT.md named conduct@antifailure.dev and the legal pages named
# security@antifailure.dev. The domain has no mail exchanger, an SPF policy
# authorising no sender and a revoked DKIM key, so a harassment report and a
# security finding went to the same nowhere. Every address in the tree now
# needs a row in tools/docs/contact-routes.tsv saying who reads it.
contactcheck:
    go run ./tools/contactcheck .

# No class on a rendered element that another class on the same element beats,
# so it is written, reviewed, and does nothing.
#
# `cn` is a plain join, not tailwind-merge, so a className passed to a component
# lands beside the component's own class rather than replacing it, and the
# cascade picks whichever Tailwind emitted last. The site header marked the
# current page with text-black over a text-black/70 default, lost, and marked
# nothing at all. Reads the built HTML, so it needs a built www AND a built
# console, and it refuses rather than skipping when either is missing.
classcheck:
    go run ./tools/classcheck .

# No UI that animates forever while the reader does nothing.
#
# Reads the built stylesheet and the built HTML, never the source. Two people
# read globals.css on the same day, both saw the one infinite rule left in it,
# and both called it harmless because nothing in that file used it. It was
# rendered on the front page by HeroFilm.tsx. The source says which rules
# exist; only the render says which land on an element. Needs a built www AND
# a built console, and it refuses rather than skipping when either is missing,
# because skipping is how the console went unchecked for the whole life of
# this gate.
motioncheck:
    go run ./tools/motioncheck .

# The run page's verdicts are not clipped at any width from 360 to 1600.
#
# The reproduction was a seventh column with an 860px minimum, so every laptop
# window from 640 to 1279 cut it off at the card edge, and above that it was cut
# off inside its own box. Serves the built console export with a fixture control
# plane and measures the render in headless Chrome. Needs a built console and a
# Chrome (AF_CHROME, google-chrome on PATH, or a Playwright cache), and refuses
# rather than skipping when either is missing.
consolelayout:
    npm --prefix console run test:layout

# Spelling, with the project dictionary in tools/docs/dictionary.txt. Pinned,
# because floating on the tag once resolved a version whose sibling package was
# not published yet and the gate failed having checked nothing.
spell:
    npx --yes cspell@10.3.0 --no-progress "docs/src/content/docs/**/*.md" "examples/**/*.md" README.md CONTRIBUTING.md SECURITY.md

# Prose style: the Google developer documentation style, plus the rule about
# em dashes. `vale sync` fetches the style package named in .vale.ini.
# Prose style, and the sync is not optional in a fresh checkout.
#
# `vale sync` downloads the Google style package into tools/docs/styles, which
# is gitignored, so a NEW worktree has the configuration and none of the rules.
# Running `vale` directly there fails with "style 'Google' does not exist on
# StylesPath" and exit 1, which reads as a prose failure and is a missing
# download. Always come through this recipe rather than calling vale by hand.
vale:
    vale sync
    vale docs/src/content/docs examples README.md CONTRIBUTING.md SECURITY.md CODE_OF_CONDUCT.md

# The pages under /answers, against the output that real servers gave. Needs
# www/out, so run `npm run build` in www first. To record new output, run
# www/answers/postgres/errors/run.mjs on a machine with Docker.
answers:
    node --test www/answers/*.test.mjs www/answers/postgres/*.test.mjs

# Every link on the assembled site, including fragments.
#
# Against the built site rather than the markdown, because the addresses a
# reader follows are the built ones: /docs/reference/cli/#af-init is a heading
# on a page, not a file in the tree, and only the built site knows whether it
# exists. Offline, so a slow upstream cannot fail somebody's local run; the
# external addresses are checked on the daily schedule.
links:
    #!/usr/bin/env bash
    set -euo pipefail
    (cd www && npm run build)
    (cd docs && npm run build)
    # tools/site/assemble.sh, rather than a third hand-rolled copy of it.
    #
    # This recipe assembled the tree itself, which is the mistake assemble.sh
    # was written to end: that script exists because CI and deploy had each
    # grown their own copy and the two drifted, one learning to handle both
    # shapes of the Astro output while the other never did. A third copy was
    # free to drift the same way, and had: it copied www/out and docs/dist and
    # nothing else, so install.sh and schemas/ were absent from the tree this
    # checked while CI published them, and it skipped the host config merge
    # entirely, so every assertion that merge makes could not fail here and
    # first spoke up in CI twenty minutes later. The shadowed-page check is one
    # of those, and it is the one a developer most wants before pushing,
    # because the page it fails on is a page they just wrote.
    #
    # The link count does not move: the files this now adds are not HTML, and
    # the absolute addresses that point at them are external links, which an
    # offline run does not resolve either way.
    tools/site/assemble.sh
    lychee --config lychee.toml --no-progress --offline --root-dir site 'site/**/*.html'

# The assertions the marketing site makes about itself, against the built site.
#
# Sitemap, robots, canonicals, OpenGraph, structured data, the markdown twins
# and the skip link. Every one of them was absent from production at the time
# it was written and nothing said so, because a missing meta tag breaks no page
# and fails no type check. ci.yml has run this on every pull request since; the
# justfile never has, so `just gate` was green on a tree that CI refused, on the
# one surface a customer sees first. gatecheck could not say so either, because
# `npm run <script>` matched no pattern it had.
#
# Its own recipe rather than a line inside `links`, for the reason `typecheck`
# learned the hard way: a gate that takes an hour and is named after link
# resolution is not where anybody looks for a missing canonical tag.
#
# It builds rather than reusing whatever is in www/out, even though `links`
# built the same thing a moment earlier in `gate`. A check that runs against
# whatever happened to be on disk can pass against last week's site, which is
# the same class of defect it exists to catch, and Next's cache makes the
# second build the cheap part of an hour long gate.
seo:
    #!/usr/bin/env bash
    set -euo pipefail
    # Not `[ -d www/node_modules ]`. That condition installs when nothing is
    # there and does nothing when what is there is wrong, which is how a week of
    # www work got verified against Next 15 while the lockfile pinned 16.
    go run ./tools/installcheck . www || npm --prefix www ci --no-audit --no-fund --silent
    (cd www && npm run build)
    (cd www && npm run check:seo)

# Not in `just gate`, because it asks the live internet a question and a gate
# that fails when the wifi drops teaches people to rerun a gate rather than read
# it. It runs after a publish in .github/workflows/deploy.yml, which is the
# moment a lapsed certificate is worth knowing about, and by hand any time
# somebody reports that the site will not load for them.
#
# The apex and www are two custom domains with two separate managed
# certificates and two separate renewal lifecycles, and .dev is an HSTS
# preloaded top level domain, so a certificate fault on either name is a hard
# failure a reader cannot click past.
#
# Every hostname the site answers on presents a valid certificate for its name.
check-tls:
    tools/site/check-tls.sh

# The live half of `just origincheck`: what Azure really serves, and what the
# deployed control plane really answers.
#
# Not in `just gate`, for the same reason as `check-tls`. Its answer is not a
# function of the tree: it asks Azure which custom domains are bound to af-site
# and asks a deployed control plane to answer a real CORS preflight from each of
# them, so the same commit is green today and red the morning somebody binds a
# hostname in the portal. That is exactly the case it exists for, and it needs
# both a signed in Azure CLI and the network, which `just gate` must not.
#
# It exits 2, not 0, when it cannot reach Azure. A check that reports success
# for a question it never asked is how the next hostname somebody binds becomes
# invisible all over again.
#
# Point it somewhere else with --api, which is how a local plane carrying a
# change is checked before it is deployed:
#
#     go run ./tools/origincheck live --api http://127.0.0.1:8791
check-origins:
    go run ./tools/origincheck all --api https://app.antifailure.dev

# Every recent commit on main carries a CI verdict, meaning a run that
# COMPLETED and concluded something about it.
#
# Not in `just gate`, for the same reason as `check-tls` and `check-origins`.
# Its answer is not a function of the tree: it asks the GitHub API what CI
# concluded on each of main's last commits, so the same commit is clean this
# hour and not clean the next time somebody cancels a run. It needs the network,
# which `just gate` must not, and a token, which a contributor may not have.
#
# It exits 2, not 0, when the run history it read does not reach as far back as
# the commits it was asked about. A check that reports success for a question it
# never asked is the defect this repository keeps finding in its own
# instruments, and here it would report a whole branch clean on having read the
# top of it.
#
# `success` and `failure` both PASS. A red main is already the loudest thing in
# the repository and a second instrument shouting about it teaches people to
# silence both. What this catches is the silent one: `cancelled` and `skipped`
# render in a list exactly as a pass does, and on 2026-09-08 two commits landed
# on main with cancelled runs that had started no jobs at all.
#
# It runs unattended in .github/workflows/ci-watch.yml, daily. Look further
# back with -window.
mainverdict:
    go run ./tools/mainverdict -repo antifailure/antifailure -branch main

# The getting started path, run in order and timed.
#
# Not in `just gate`. It needs a Docker daemon and it takes minutes, because it
# really does build an image, branch a database, and wait for a service to
# answer. The daily schedule in .github/workflows/walkthrough.yml is where it
# runs unattended; run it here before changing anything a new user touches.
walkthrough:
    go run ./tools/walkthrough .

# Prove the backup restores, and record how long it took.
#
# Not in `just gate`, for the same reason as `walkthrough`: it needs a Docker
# daemon and it takes minutes, because it really does take a dump, create a
# database, restore into it and then interrogate the result through the
# unprivileged role. The weekly schedule in .github/workflows/drill.yml is
# where it runs unattended, and that workflow runs this recipe rather than its
# own copy of these commands, so the thing CI proves and the thing you can run
# here cannot drift apart.
#
# A Postgres of its own, on a port nothing else uses. This creates databases,
# restores into them and drops them, which is antisocial on the shared
# development container and fragile against anyone recreating it mid-run.
#
# The scratch database is seeded with two organizations before the drill runs,
# and that is not decoration. Against an empty database every comparison passes
# over nothing and the cross-tenant read has no other tenant to be refused: a
# green run that examined nothing, which is the failure this repository keeps
# finding. Two, because one tenant cannot be isolated from anybody.
#
# 300 seconds is a backstop, not a performance target, and the number was
# chosen from measurements rather than picked. This same drill restores in
# under two seconds on a continuous integration runner with nothing else on it.
# On a laptop running a dozen other containers, two runs of this recipe an hour
# apart reported 14.9 seconds and 46.3, and this repository has recorded a
# restore of the same database taking 160 on a busy machine. A budget set near
# the CI number, or near the first laptop number, would spend most of its life
# failing on machine load, and a gate that fails for a reason the author cannot
# fix is one people learn to re-run until it passes.
#
# So this fires on a change in kind: a restore that has stopped working rather
# than one on a slow morning. What actually detects a regression is the series,
# not the threshold, which is why the workflow publishes the measured time to
# the run summary and keeps it as an artifact for ninety days. Compare against
# last week's number; the budget is only there so a restore that has fallen off
# a cliff cannot pass quietly.
#
# The objective the recovery time is held against is two hours, and it lives in
# docs/src/content/docs/self-hosting/operations.md where an operator reads it.
#
# One command, and the one the weekly workflow runs.
drill: _reports
    #!/usr/bin/env bash
    set -euo pipefail
    url="postgres://postgres:test@127.0.0.1:15434/antifailure"
    cleanup() { docker rm -f af-drill-test > /dev/null 2>&1 || true; }
    trap cleanup EXIT
    cleanup
    # Pinned by digest, because the tag moves and nothing updates it. The
    # reasoning and the refresh procedure are in .github/workflows/ci.yml,
    # above the af-cp-test container.
    docker run -d --name af-drill-test -p 15434:5432 \
      -e POSTGRES_PASSWORD=test -e POSTGRES_DB=antifailure postgres:17-alpine@sha256:18cfe3ef5e6815560c98237d6216d1e5119702fb0f3894c8785dd58b8bbe5d73 > /dev/null
    # A real query against the target database rather than pg_isready. The
    # image runs initdb against a temporary server and pg_isready answers on
    # that one, before POSTGRES_DB exists.
    for _ in $(seq 1 90); do
      docker exec af-drill-test psql -U postgres -d antifailure -tAc 'select 1' \
        > /dev/null 2>&1 && break
      sleep 1
    done
    docker exec af-drill-test psql -U postgres -d antifailure -tAc 'select 1' > /dev/null 2>&1 \
      || { docker logs af-drill-test; echo "postgres never accepted a query"; exit 1; }
    rm -rf {{reports}}/drill && mkdir -p {{reports}}/drill
    node web/apps/api/src/backup-scratch.ts --url "$url" --app-password drill-password
    node web/apps/api/src/backup-cli.ts drill \
      --url "$url" \
      --out {{reports}}/drill \
      --database af_drill \
      --app-password drill-password \
      --max-restore-seconds 300 \
      --report {{reports}}/drill.json

# The examples build and their manifests are valid.
#
# An example that does not compile is worse than no example: it is the first
# thing a user copies. They are separate modules, outside the workspace on
# purpose, so that an example's dependencies never enter the engine's module
# graph, which means `go build ./...` at the root does not see them and this
# recipe is the only thing that does.
examples:
    #!/usr/bin/env bash
    set -euo pipefail
    for dir in examples/*/; do
      [ -f "$dir/go.mod" ] || continue
      echo "  $dir"
      # -o /dev/null, because a bare `go build ./...` writes the binary into
      # the example directory and the next `git add -A` stages it. That has
      # happened here twice.
      (cd "$dir" && GOWORK=off go build -o /dev/null ./... && GOWORK=off go vet ./...)
    done
    # The same rule for the examples that are not Go. An example that does not
    # build is worse than no example whatever it is written in, and checking
    # only the compiled ones would have left the newest one unchecked by the
    # gate that exists to say exactly this.
    for dir in examples/*/; do
      [ -f "$dir/package.json" ] || continue
      echo "  $dir"
      (cd "$dir" && npm ci --no-audit --no-fund --silent && npm run build)
    done
    # And the ones written in Python. There is no compile step, so the check
    # that means something is the framework's own: `manage.py check` loads the
    # settings, the URL conf and every model, which is where a typo in any of
    # them shows up. DATABASE_URL is a placeholder because check does not
    # connect; the example refuses to start without one, deliberately, and this
    # gate should not be the thing that discovers that.
    for dir in examples/*/; do
      [ -f "$dir/requirements.txt" ] || continue
      echo "  $dir"
      (
        cd "$dir"
        python3 -m venv .venv-gate
        ./.venv-gate/bin/pip install -q --disable-pip-version-check -r requirements.txt
        ./.venv-gate/bin/python -m compileall -q . -x '\.venv-gate'
        if [ -f manage.py ]; then
          DATABASE_URL="postgres://gate:gate@127.0.0.1:5432/gate" \
            ./.venv-gate/bin/python manage.py check
        fi
        rm -rf .venv-gate
      )
    done
    go build -o /tmp/af-examples ./engine/cmd/af
    # The repository's own manifest is in this loop, and it was in no gate at
    # all until it was. Every example was validated and the one file this
    # product is dogfooded with was not.
    for manifest in ./antifailure.yaml examples/*/antifailure.yaml; do
      [ -f "$manifest" ] || continue
      (cd "$(dirname "$manifest")" && /tmp/af-examples explain > /dev/null)
      echo "  $manifest is valid"
    done

# How hard each page is to read, worst first.
#
# The threshold is a regression guard rather than a style rule. The hardest
# page today averages 23 words a sentence, so 28 leaves five words of headroom:
# it fires on a page that drifted, not on a page whose subject needs long
# sentences. Run it with no argument to read the whole report.
readability:
    go run ./tools/readability --max 28 .

# The G8 forbidden token scan: notes to the author, unfilled slots, names that
# belong to a person rather than the product, addresses that resolve only on
# somebody's private network, and identifiers that name a real cloud tenant.
forbidden:
    ./tools/docs/forbidden.sh

# The same question over the WHOLE tracked tree, which the scan above does not
# read. That one covers six Markdown paths, roughly 300 of the 2875 tracked
# files, so a note to the author in any Go file, migration, Terraform stack,
# workflow, or the api's TypeScript passed every gate here. This also refuses
# the form a grep cannot see: a test that skips without saying why, which
# reports a skip, keeps the suite green, and reads as a pass in the summary.
defercheck:
    go run ./tools/defercheck .

# Every repository path our documents point at exists.
claimcheck:
    go run ./tools/claimcheck .

# action.yml, the reusable workflow and the example workflow pass each other
# inputs GitHub interprets at three different moments, and the example has two
# embedded copies. Nothing else parses the three together.
actioncheck:
    go run ./tools/actioncheck .

# Every variable the product names at a user is one the documentation explains.
#
# `af license install` tells a paying customer to set AF_LICENSE_KEY and AF_ORG,
# then points them at the licensing page, and that page named neither. The
# product asked for two things and sent the reader to the one page that should
# have said what they are. `af doctor` had the same shape with
# AF_PORT_RANGE_START. The control plane has had this check since
# config-docs.test.ts; the engine, which is the half a customer runs on their
# own machine, never did.
#
# It parses rather than greps, because the first version was line oriented and
# returned a clean zero over AF_PORT_RANGE_START while looking straight at it:
# `r.Remediation = fmt.Sprintf(` and the string naming the variable sit on
# different lines.
varcheck:
    go run ./tools/varcheck .

# The sidebar order is a decision rather than an accident.
#
# Starlight breaks a tie in sidebar.order on FILE NAME, which is invisible to
# somebody editing a page and silent everywhere else. 27 of the 78 ordered
# pages shared a number with a sibling, so a third of the sidebar was
# alphabetised by slug while reading like a designed order: "Watching a run"
# split the two runtime guides, "Provider limits" split the three provider
# pages, and On-call came before Standing up production.
sidebarcheck:
    go run ./tools/sidebarcheck .

# A numbered runbook still numbers itself.
#
# Step headings are visible while editing and cross references to them are
# not, so inserting or removing a step renumbers one and silently invalidates
# the other, and the operator who follows the stale one lands on the wrong
# step of a production stand-up. It reads the numbers only: a step deleted and
# every later step renumbered to close the hole is internally consistent and
# passes, which is recorded in the tool rather than hoped about.
runbookcheck:
    go run ./tools/runbookcheck .

# Create the first operator using the deployment's existing database credential.
operator-init environment:
    node deploy/cd/operator-init.mjs {{quote(environment)}}

# The built documentation carries its head, and its entity graph resolves.
#
# check-seo.mjs reads www/out and never opens docs/dist, so the documentation,
# which is 76 of the site's roughly 90 pages, had no gate with an opinion about
# what it renders. Six head entries went missing for every one of those pages
# and every stage stayed green, because no stage was looking.
#
# Needs the docs built. It fails rather than skipping when docs/dist is absent,
# because a gate that is green about nothing is the gap it closes.
docscheck:
    go run ./tools/docscheck .

# Every manifest shown in the documentation is one the engine would accept.
#
# The gates already read style, spelling, links and repository paths, and none
# of them knows what a manifest is. A getting started page shipped telling
# readers to set control_plane.url, which the engine refuses with AF-MAN-002
# because the schema closes itself so a typo cannot silently change an
# environment.
manifestcheck:
    go run ./tools/manifestcheck .

# A count of a closed set that lives only in Go constants must be its real
# size.
#
# The schema, the error catalogue, the transform registry and the command tree
# all have a gate because each is declared in a machine readable file. The Go
# constants had none, and that is where the worst instance was: seventeen DDL
# lint rules described in eight places as six. Fourteen wrong counts, every one
# of them an understatement, which is what documentation written accurately at
# one version and never revisited looks like.
constcheck:
    go run ./tools/constcheck .

# The Helm values and the Terraform variables still say what v1.0.0 promised
# they would say.
#
# A self hoster's values file and tfvars file ARE their configuration, kept in
# their repository and applied by their pipeline. Until v1.0.0 the release
# notes said both surfaces could be rearranged in a minor release, which makes
# every upgrade a hand migration nobody can automate. The promise replaces
# that sentence and this holds the tree to it: an input is not removed, not
# renamed, does not change type, and does not become required.
#
# Adding an optional input is compatible and allowed. It fails here only until
# `go run ./tools/inputcheck -update .` records it in the snapshot.
inputcheck:
    go run ./tools/inputcheck .

# A documented variable can actually be DELIVERED by the supported deploy path.
#
# The reference documented 45 variables the hosted control plane reads and the
# Terraform module that is the only route onto that container could set 16.
# `just varcheck` above and web/apps/api/test/config-docs.test.ts both proved
# every one of the 45 was DOCUMENTED, and stayed green the whole time, because
# they answer a nearby question: a variable that is documented, read by the
# application, and unreachable by every apply satisfies both of them exactly.
#
# For every variable the reference documents, either an env block in the module
# sets it or tools/docs/wiring-exemptions.tsv says why it cannot, and a row
# that has stopped being needed is reported so the file cannot rot.
wirecheck:
    go run ./tools/wirecheck .

# Every customer facing capability is reachable from every surface that serves
# customers, or says in writing why it is not.
#
# The concurrent SQL workload shipped as `af load sql` and was reachable from
# nothing else: engine/internal/mcp referenced env.Orchestrator.SQLLoad nowhere
# at all, so an agent driving the MCP server could rehearse a migration, send
# HTTP traffic, drive a browser and explore, and could not ask the one question
# somebody changing an index, a lock or a query is asking. Every instrument here
# was green throughout, because not one of them asks this question: surfacecheck
# is about API stability, wirecheck about whether a documented variable can be
# delivered, routecheck about whether a route the site calls is served.
#
# The inventory is read from the code rather than from a list, because a hand
# written inventory is the same drift with an extra step. It is the exported
# method set of *env.Orchestrator, and the surfaces are the packages that import
# it, so a fourth importer fails rather than being ignored.
paritycheck:
    go run ./tools/paritycheck .

# The number of top level commands, default agent tools, required settings and
# top level manifest blocks stays at the limit in tools/docs/surface-limits.tsv.
#
# Only Vir may raise a limit. A new capability goes inside `af test`. Print the
# names behind each count with `go run ./tools/surfacelimit -list .`
surfacelimit:
    go run ./tools/surfacelimit .

# Every extension point in engine/pkg/extension is implementable from outside
# the engine module, and either consulted by the engine or declared as one that
# is not.
#
# A socket is a promise to two people and only one of them is visible to the
# compiler. The implementer is outside this module and cannot import anything
# under engine/internal, so a signature naming a type from there is a socket
# nobody can implement; that is the defect surfacecheck was written for, in the
# stable packages, and extension was covered by nothing. The registrant expects
# the engine to ask, and extension.AuditSink has an interface, a registry, an
# Add and a forwarding method that NOTHING IN THE ENGINE HAS EVER CALLED, so
# audit_stream forwards nothing and would still forward nothing after somebody
# wrote the sinks.
#
# Both directions fail: a socket that is not consulted and not listed in the
# tool is reported, and so is one that is listed and has since been wired up,
# so the list cannot outlive the gaps it describes.
#
# And a third question, because consulted is not filled. The engine asked the
# emulator registry for an emulator and no binary a customer runs had ever put
# one in it: emulator.RegisterBuiltin had no caller, so eleven hundred lines of
# AWS, Azure and GCP emulators were refused by name while this gate reported
# every socket plugged in. So every socket is also registered by a shipped
# binary, found by walking what that binary's main can reach, or listed in the
# tool as deliberately empty with the reason, and that list fails both ways
# too.
socketcheck:
    go run ./tools/socketcheck .

# The site does not call a control plane route that is not there.
#
# Somebody filled in the careers form on antifailure.dev and was told "Could not
# reach the server". The form was right, the route was right, and
# `POST https://app.antifailure.dev/v1/applications` answered 404: the site
# publishes on every merge to main and the control plane only moves on a `v*`
# tag, so the page was live against an API twenty two commits behind it.
#
# This is the OFFLINE half, which is what a pull request can prove. It checks
# that every control plane URL the site builds is declared in
# www/lib/control-plane-routes.ts and that every route declared there is one
# this repository's control plane actually mounts. It CANNOT see the failure
# above, and says so when it finishes: on the day the careers form broke, main's
# API did declare the route. The half that would have caught it needs a live
# origin and runs in deploy.yml against the control plane the site is about to
# be published in front of.
routecheck:
    go run ./tools/routecheck -root .

# The same command against a control plane that is actually running.
#
# Not part of `just gate`, because it asks the internet and a gate that blocks a
# merge on a network timeout is a gate people learn to re-run rather than read.
# deploy.yml runs it before the publish step, which is where the answer matters:
# the question is not what main declares, it is what the origin this build is
# about to point browsers at will answer them.
routecheck-deployed origin="https://app.antifailure.dev":
    go run ./tools/routecheck -root . -origin {{origin}} -allow-write-probes

# Every hostname the marketing site is served on is one the control plane will
# answer a browser from.
#
# THE FAILURE. antifailure.dev and www.antifailure.dev are two custom domains on
# one Azure Static Web App, both Ready, both serving every page, and neither
# redirects to the other because a Static Web Apps route rule matches on PATH
# and its schema has no hostname condition at all. site_origin in
# production.tfvars held one value, the apex. So every call the site makes was
# refused 403 whenever a visitor had arrived on www: the analytics beacon, the
# enterprise contact form, the careers application form. It was found on a
# phone, by a person, on the live site, and every check anybody had run was
# green because they all asked the apex.
#
# This is the offline half and it is the one that runs on every branch: the
# hostnames in tools/site/hostnames.txt against site_origin in each control
# plane tfvars, in both directions. `just check-origins` is the other half, and
# it is what keeps hostnames.txt from being a list somebody typed.
origincheck:
    go run ./tools/origincheck origins

# The sentences the production smoke waits for are still the ones we produce.
#
# THE OFFLINE HALF of tools/sitesmoke, and it is deliberately modest about what
# it proves. It cannot see a deployment, and on the day the careers form broke
# the tree was perfect: main declared the route and production was serving a
# version from before it existed. What it CAN prove is the one way the online
# half could go quietly wrong. The smoke waits for the control plane's own
# refusal, "Use a public http or https link without credentials", and for the
# site's own confirmation, "It is written down." An expectation waiting for a
# sentence this repository no longer produces fails every deployment forever;
# one satisfied by the wrong page passes every deployment forever. So the
# sentences are read out of the files that are supposed to render them.
sitesmoke:
    go run ./tools/sitesmoke -root .

# The same command against the site that is actually deployed.
#
# Not part of `just gate`, for the reason routecheck-deployed gives: it asks the
# internet, and a gate that blocks a merge on somebody's bad afternoon is a gate
# people learn to re-run rather than read. It runs on a schedule and after a
# deploy in .github/workflows/sitesmoke.yml, which is where the answer matters.
#
# It files no job applications. Add -allow-writes to run the workflow that
# does, which is the only way to prove through a browser that a valid
# application actually reaches the database.
sitesmoke-deployed origin="https://antifailure.dev":
    go run ./tools/sitesmoke -root . -origin {{origin}}

# Mocked providers exercise the rendered payment references without cloud
# access, and the alerting module's rules against the metric each one claims
# to read. The second half exists because the module had ten rules and no
# test, and a rule on a metric name a container app does not emit creates
# cleanly and evaluates nothing.
test-infra-config:
    terraform -chdir=infra/terraform/modules/control-plane init -backend=false -input=false
    terraform -chdir=infra/terraform/modules/control-plane test
    terraform -chdir=infra/terraform/modules/alerting init -backend=false -input=false
    terraform -chdir=infra/terraform/modules/alerting test
    terraform -chdir=infra/terraform/stacks/control-plane init -backend=false -input=false
    terraform -chdir=infra/terraform/stacks/control-plane test

# No file in the tree carries a merge conflict marker.
#
# One reached main inside a documentation table and every other gate was green
# about it, because markdown does not fail to parse and a row inside a conflict
# block still reads as documented to everything that asks whether a variable is
# documented.
conflictcheck:
    go run ./tools/conflictcheck .

# This justfile runs what CI runs.
gatecheck:
    go run ./tools/gatecheck .

# Every script something runs by path is one git records as executable.
#
# tools/site/check-tls.sh was committed at mode 100644 and both of its call
# sites name it as a bare path, so it died with "Permission denied" and status
# 126 the first time a push to main reached the deploy job. It had never run
# anywhere, because the only step that runs it fires on a push and not on a
# pull request.
execcheck:
    go run ./tools/execcheck .

# The serving application and the scheduled DDL job stay on one tested image.
# The test runs the real deploy script against fake Azure and health endpoints,
# including every failure ordering that must leave maintenance unchanged.
deploycheck:
    ./deploy/cd/deploy_test.sh

# Every push to main deploys without waiting for CI. These are the scripts that
# decide the order, what a deploy may skip, and when production goes back.
deployorder:
    ./deploy/cd/fresh-check_test.sh
    ./deploy/cd/changed-since_test.sh
    ./deploy/cd/rollback_test.sh

# Our CI machine decides for itself which jobs it runs, because a pull request
# from a fork brings its own workflow file. Every event it must refuse is here.
cimachine:
    ./deploy/ci-runner/job-allowed_test.sh

# The Kubernetes proof holds a machine for fifty minutes, so a branch asks first
# whether its change touches what the proof reads. This runs that question.
k8sproofcheck:
    ./tools/ci/k8s-proof-needed_test.sh

# The deploy refuses an environment that cannot run the edition it is about to
# be given, and says so after the shift when the origin does not serve it. Runs
# the real script against a fake Azure and a fake origin, in every answer the
# real ones give, including the two that read as success: a 404 from the
# community image and a 402 from a licence that does not permit the feature.
editiondeploycheck:
    ./deploy/cd/edition-check_test.sh

# The configuration apply that runs before every deploy does what its header
# says: init, a targeted plan, the guard, then an apply only when the guard
# said yes, and never a traffic shift. The test runs the real script against
# a fake terraform with the real guard and the real plan fixtures.
applycheck:
    ./deploy/cd/apply-config_test.sh

# The key rotation runbook's verification command starts the verification. The
# test runs step 5's block from the published page against a fake Azure CLI and
# reads what it would send: the argv, and the job's own image, environment and
# resources. It refuses the quoted --command form the page shipped with.
resealrunbookcheck:
    ./deploy/cd/reseal-check-runbook_test.sh

# No YAML key is defined twice in one mapping.
#
# Charts are rendered through three valid profiles before they are read: a
# template is Go template source that no YAML parser can take, and helm lint
# returns clean on a chart whose service.yaml defines `type` twice. Helm's
# source markers prove that every authored YAML template was reached.
keycheck:
    go run ./tools/keycheck .

# The TypeScript that ships: the control plane packages, the agent runner, and
# the console.
typecheck:
    #!/usr/bin/env bash
    set -euo pipefail

    # Every TypeScript project in the tree, found rather than listed.
    #
    # This recipe named its projects by hand and the list was wrong twice, the
    # second time expensively. console had to be added after a type error in it
    # passed here and failed the www job twenty minutes later; that comment is
    # kept below because it is the same story. www was never added at all, and
    # a merge that left contentLastModified declared twice in www/lib/lastmod.ts
    # passed this recipe and failed CI.
    #
    # `just gate` would have caught it, through `just links`, which builds www
    # before it checks the links. That is not a defence. The briefing tells
    # every agent not to run the full gate and to run the targeted gates for
    # what they touched, so somebody who edits TypeScript runs THIS, gets green,
    # and has checked nothing. A gate that takes an hour and is named after link
    # resolution is not where anybody looks for a type error.
    #
    # So the projects come from the tree. One that is checked somewhere else is
    # named with its reason; one that is neither checked here nor named fails
    # this recipe rather than being skipped in silence. Forgetting a new
    # TypeScript project is no longer possible, which is the property the hand
    # written list did not have. Same shape as tools/docs/manifest-exemptions.tsv,
    # and a reason that stops being true fails too.
    checked_elsewhere() {
      case "$1" in
        console)           echo "next build, at the end of this recipe" ;;
        docs)              echo "just links, which builds it; Astro, and tsc does not read .astro" ;;
        ee/web/*)          echo "just test-ee, via npm --prefix ee/web run typecheck" ;;
        examples/next-app) echo "just examples, which builds every example that has a package.json" ;;
        *) return 1 ;;
      esac
    }

    # The npm project a tsconfig belongs to is the nearest directory above it
    # holding a lockfile. web/ has one lockfile and three tsconfigs under it,
    # so the prefix cannot be derived from the tsconfig's own directory.
    npm_root() {
      d=$1
      while [ "$d" != "." ] && [ "$d" != "/" ]; do
        if [ -f "$d/package-lock.json" ]; then echo "$d"; return 0; fi
        d=$(dirname "$d")
      done
      return 1
    }

    # What a project has to write before tsc can read it.
    #
    # www imports lib/cms-snapshot.generated.json, which git ignores and which
    # www's own `npm run typecheck` writes before it runs tsc. This recipe ran
    # tsc alone. In a fresh clone or a new worktree that is four TS2307 errors
    # about a module that was never going to be there, in the recipe somebody
    # runs after editing TypeScript, for a reason that has nothing to do with
    # the edit. It passed only in a tree where an earlier build had left the
    # file behind, and there it was checking against whatever that build wrote.
    # With no published URL in the environment the script writes the defaults
    # in the code and asks the network nothing.
    generated_first() {
      case "$1" in
        www) node www/scripts/cms-snapshot.mjs ;;
      esac
    }

    checked=0
    excused=0
    while IFS= read -r cfg; do
      dir=${cfg#./}
      dir=${dir%/tsconfig.json}
      if reason=$(checked_elsewhere "$dir"); then
        echo "  $dir: $reason"
        excused=$((excused + 1))
        continue
      fi
      root=$(npm_root "$dir") || { echo "  $dir: no lockfile above it, so there is no project to check it in"; exit 1; }
      echo "  $dir"
      # Absent OR stale. This asked only whether the directory existed, in the
      # recipe an agent is most likely to trust after editing TypeScript, so a
      # drifted install was typechecked against the wrong versions and passed.
      go run ./tools/installcheck . "$root" || npm --prefix "$root" ci --no-audit --no-fund --silent
      generated_first "$dir"
      npx --prefix "$root" tsc --noEmit -p "$cfg"
      checked=$((checked + 1))
    done < <(find . -name tsconfig.json \
      -not -path '*/node_modules/*' -not -path '*/.next/*' -not -path '*/dist/*' | sort)

    # A reason that has stopped being true. Without this the excuses rot: a
    # project gets deleted or renamed and its entry sits here claiming another
    # gate covers something that no longer exists.
    for named in console docs ee/web/audit ee/web/features ee/web/rbac ee/web/record ee/web/scim ee/web/sso examples/next-app; do
      [ -f "$named/tsconfig.json" ] || { echo "  $named is named as checked elsewhere and has no tsconfig.json; remove it"; exit 1; }
    done

    # The console, which this file was not checking and ci.yml was.
    #
    # That gap is the interesting part rather than the console itself. The
    # comment at the top of this file says green here means green there, and a
    # type error in console/ passed `just gate` and failed the www job twenty
    # minutes later. It is a separate npm project with its own lockfile, so it
    # is in neither loop above and had to be named.
    #
    # A build rather than a typecheck, because `next build` runs the typecheck
    # too and then does the part a typecheck cannot: an import written as
    # ../lib/guard from a page two directories deep resolves through baseUrl
    # and fails in webpack with "Module not found".
    go run ./tools/installcheck . console || npm --prefix console ci --no-audit --no-fund
    NEXT_TELEMETRY_DISABLED=1 npm --prefix console run build
    echo "typecheck: $checked projects typechecked, $excused checked by another gate"

# Every installed node_modules is the tree its lockfile describes.
#
# First in `gate`, and cheap enough to be, because it compares two files rather
# than installing anything. It answers in milliseconds and needs no network, so
# finding out at second two beats finding out after fifty minutes of gates that
# were all answering about the wrong versions.
#
# The failure it exists for: a week of www work was verified with
# www/node_modules holding Next 15.5.23 against a lockfile pinning 16.3.3.
# Every build, every SEO assertion and a whole prose sweep ran against a
# different Next major from the one CI uses, and every one of them reported
# success in good faith. It also explains `next build` rewriting
# www/tsconfig.json for some people and not others, which several agents chased
# as flakiness: it is Next 16 behaviour and a stale 15 install does not do it.
#
# --drift-only, so a workspace nobody has installed is reported and does not
# fail. It cannot have answered about the wrong versions, every recipe below
# installs what it uses, and a gate that went red on a fresh worktree for a
# directory it was about to create anyway is the false alarm that gets a check
# deleted.
installcheck:
    go run ./tools/installcheck --drift-only .

# G11. Two builds of one commit produce the same release artifact.
#
# The artifact, not the binary. This compared bin/af, which was already
# identical every time, and passed while all four .tar.gz files it stood in for
# differed between builds. The binaries were reproducible; the thing a person
# downloads never was.
#
# The two causes were both in the packaging. tar takes each entry's mtime from
# the filesystem and cp had just set those to now, and gzip writes its own
# timestamp into the header, so the archive carried the wall clock twice.
# tools/reltar writes the archive instead, which is why this can now assert the
# property that matters.
#
# It also runs in a CI job of its own. A gate that only ever runs on a
# workstation is a gate that stops running.
reproducible version="v0.0.0-gate":
    ./tools/release/reproducible.sh {{version}}

# The license parser has to survive arbitrary input, because a licence token
# arrives from outside and a parser that panics on one is a denial of service
# with extra steps. Sixty seconds here, longer in a nightly run.
fuzz-license seconds="60":
    cd ee/engine && GOWORK=off go test ./license -run FuzzParse -fuzz FuzzParse -fuzztime {{seconds}}s

# G6, for the two parsers that read untrusted input from the customer's side.
#
# The manifest is a file from the repository under test and the detection
# engine reads that repository's contents, so both are parsing bytes somebody
# else wrote. C.7 says the customer's repository is data and never code; a
# parser that panics on a crafted file is the cheapest way to break that.
#
# These targets already existed and were never fuzzed. `go test ./...` runs a
# fuzz target against its committed seed corpus only, which is a unit test
# wearing a fuzzer's name: it proves the seeds still pass and explores nothing.
# Sixty seconds each here, matching the licence parser, longer in a nightly.
fuzz-engine seconds="60":
    cd engine && go test ./internal/manifest -run FuzzParse -fuzz FuzzParse -fuzztime {{seconds}}s
    cd engine && go test ./internal/detect -run FuzzAnalyzers -fuzz FuzzAnalyzers -fuzztime {{seconds}}s

# Regenerate everything that is generated, then prove nothing changed.
#
# The comparison is `tools/gendrift`, which knows which generator owns which
# path and says so when one has drifted. Here it looks only at what it owns,
# because you are always in the middle of an edit and a gate that fails on
# uncommitted work is a gate you learn to skip. CI adds -strict, which also
# refuses a changed path no generator claims, and can do that because it runs
# on a clean checkout. The property either way is the same: what is generated
# matches what it is generated from.
# docsembed runs LAST of these on purpose, and the order now lives in the
# ledger in tools/gendrift rather than in this recipe.
#
# It EMBEDS every documentation page into engine/internal/docs/pages.gen.go,
# and six of those pages are themselves generated: errors.md by errgen,
# lint-findings.md by lintgen, the schemas pages by schemadoc, cli.md by
# -update-reference, transforms.md by -update-transforms and dashboard.md by
# -update-frames. Run it before any of those and it embeds the previous
# wording, so a single pass cannot converge and gendrift refuses a tree where
# every generator just reported success. Measured rather than reasoned: with
# docsembed before schemadoc, a one line schema edit left pages.gen.go with a
# different checksum than a second docsembed produced. After it, the two
# match. ci.yml ran docsembed FOURTH of twelve while this recipe ran it last,
# which is the same disagreement as the missing generators and was invisible
# for the same reason.
_generated:
    #!/usr/bin/env bash
    set -euo pipefail
    # The generators are NOT written out here any more, and that is the point.
    # They were written out three times: in tools/gendrift's ledger, here, and
    # in ci.yml. The ledger named fifteen, this recipe ran fifteen, and ci.yml
    # ran twelve, so three generated files could only ever be compared by
    # somebody running this command on a laptop. One of them,
    # engine/internal/manifest/manifest.v1.json, sat stale on main for thirteen
    # commits with CI green throughout. Both callers run the ledger now, so the
    # two lists cannot disagree because there is one list.
    go run ./tools/gendrift -generate .
    # The OpenAPI artifact is generated too, and its generator is TypeScript
    # rather than Go. Its own --check mode is the comparison, so it is run in
    # the same form and the same directory CI runs it in: a gate is the command
    # AND the directory, and two spellings of it are what tools/gatecheck
    # exists to catch.
    go run ./tools/installcheck . web || npm --prefix web ci --no-audit --no-fund
    npm --prefix web run openapi:check --workspace apps/api
    # Scoped to what the generators own, which is what `gendrift` is for.
    # This used to be `git diff` against a literal list of paths spelled out
    # here, and CI compared the whole tree instead, so the two gates asked
    # different questions and only one of them could ever notice a generator
    # that started writing somewhere new. Both ask this now, and the list lives
    # beside the mapping from a path to the command that rewrites it.
    #
    # No -strict here, unlike CI. You are always in the middle of an edit, and
    # a gate that fails on your uncommitted work is a gate you learn to skip.
    #
    # This refuses unless the -generate above ran in this checkout, which is
    # why running it on its own now fails rather than reporting a clean tree.
    # Without that step it compares the committed bytes against themselves and
    # prints the sentence a rebuilt tree prints.
    go run ./tools/gendrift .

# Every manifest field either does something or is refused.
#
# The failure it exists for: replicas, resources.cpu, resources.memory and
# workflows[].tags were all in the schema, all documented, and all read by
# nothing, so a manifest asking for three instances of a worker got one and the
# run went green having never started a second one. replicas is honoured now
# and both runtimes start the number asked for, which is what an exemption row
# leaving this ledger is supposed to mean.
#
# What this check cannot see, said here because the number sounds larger than
# it is: it asks whether a field is READ, not whether the value reaches the
# thing it configures. health_timeout was validated, defaulted, printed by
# af explain and reported over MCP, and never assigned into the spec a runtime
# receives, so both runtimes used their own default and this gate counted the
# field as wired the whole time.
#
# In `gate` as well as in `just test-tools`, which runs the same check as a Go
# test. Two call sites rather than one because they answer to different
# readers: the test is what turns a pull request red, and this is what prints
# the number and the list behind it for somebody who wants to look. The
# `-ambiguous` half prints the size of the check's own blind spot, which is the
# part a number nobody can interrogate would leave out.
fieldsweep:
    go run ./tools/fieldsweep -root . -ambiguous

# How many of one environment fit on one node, once the requests are real.
#
# NOT a gate, and it takes arguments for the reason it cannot be one: there is
# no node size that is right for every reader, so a default here would be an
# invented figure carried into whatever the answer is quoted in. Both sizes are
# what is FREE on the node rather than what it has, which is the quantity a
# scheduler places against.
#
#     just capacityplan 16 64Gi
#     just capacityplan 8 32Gi examples/shop/antifailure.yaml
#
# It refuses to answer for a manifest where any service named no size, because
# an unsized service takes whatever is left and a count computed around it is
# an upper bound wearing the clothes of an answer. That refusal is the state
# every environment this engine placed was in before resources.cpu and
# resources.memory were honoured.
capacityplan cpu memory manifest="antifailure.yaml":
    cd engine && go run ./cmd/capacityplan \
      -manifest "{{justfile_directory()}}/{{manifest}}" \
      -node-cpu "{{cpu}}" -node-memory "{{memory}}"

# Regenerate and keep the result.
# docsembed runs LAST of these on purpose, and the order now lives in the
# ledger in tools/gendrift rather than in this recipe.
#
# It EMBEDS every documentation page into engine/internal/docs/pages.gen.go,
# and six of those pages are themselves generated: errors.md by errgen,
# lint-findings.md by lintgen, the schemas pages by schemadoc, cli.md by
# -update-reference, transforms.md by -update-transforms and dashboard.md by
# -update-frames. Run it before any of those and it embeds the previous
# wording, so a single pass cannot converge and gendrift refuses a tree where
# every generator just reported success. Measured rather than reasoned: with
# docsembed before schemadoc, a one line schema edit left pages.gen.go with a
# different checksum than a second docsembed produced. After it, the two
# match. ci.yml ran docsembed FOURTH of twelve while this recipe ran it last,
# which is the same disagreement as the missing generators and was invisible
# for the same reason.
generate:
    go run ./tools/installcheck . web || npm --prefix web ci --no-audit --no-fund
    # Needs Node and npm. THIRD_PARTY_NOTICES.md is generated from what each
    # control plane image actually installs and what the console export actually
    # bundles, so its generator replays the images' own npm ci and builds the
    # console in temporary directories. A warm npm cache needs no network; offline
    # with a cold one, that generator fails and says so instead of guessing.
    npm --prefix web run openapi --workspace apps/api
    # Every Go generator, from the one ledger, in the one order. It is not a
    # list here for the same reason it is not a list in ci.yml: three copies of
    # it disagreed and nothing could say so.
    go run ./tools/gendrift -generate .

# This machine's own credential store, against the real thing.
#
# The same command the keyring workflow runs, which is what lets `just gate` and
# CI agree about it. What it actually exercises differs per platform and that is
# the point: macOS runs the keychain tests here, Linux runs the Secret Service
# ones, and Windows runs the Credential Manager ones. No single machine can run
# all three, which is why that workflow has a job per platform, and why running
# the local one here is the most a developer's gate can honestly do.
#
# A machine with no keyring daemon skips rather than fails. That is correct: the
# chain's whole design is that an unavailable source is named and stepped over.
#
# -count=1 because it was NOT the same command, which made the sentence above
# false. keyring.yml:68 has always passed -count=1 and this did not, and the
# test reads the operating system's credential store, which is as far outside
# the module as a dependency gets, so nothing it touches is anything the cache
# watches. Measured: 20.677s, then `ok (cached)` on the second run. A gate that
# certifies this machine's keychain works, by not looking at the keychain.
keyring:
    cd engine && go test ./internal/secrets/ -count=1

# The engine's tests on native Windows, which is what windows-tests.yml runs.
#
# Out of `gate` because it needs a Windows machine: on any other one it would
# be `just test` again under another name. On Windows it is the whole check,
# including the decision about Docker that tools/wintest makes from the daemon
# and the floor below which it refuses to call a run green.
windows:
    cd engine && go vet ./...
    go run ./tools/wintest .

# The same linter set, pointed at the module that decides what ships.
#
# tools/ holds prosecheck, gatecheck, routecheck, wirecheck,
# claimcheck and every other instrument this repository trusts to say no, and
# until this recipe existed CI linted the engine only. The gates were the least
# linted code in the tree. It carried 122 findings when somebody finally looked,
# and the count had been reported as 27 because golangci-lint caps repeated
# issues by default; see the issues block in .golangci.yml.
lint-tools:
    #!/usr/bin/env bash
    set -euo pipefail
    if ! command -v golangci-lint > /dev/null; then
      echo "golangci-lint is not installed. brew install golangci-lint"
      exit 1
    fi
    cd tools
    # verify before run, for the reason the engine recipe gives: `run` does not
    # validate the config, so an invalid one passes locally and fails the moment
    # CI's action verifies it.
    golangci-lint config verify
    golangci-lint run --timeout 15m ./...

# The same command the Windows install workflow runs. On Windows it installs
# through install.ps1 under both PowerShells; everywhere else every test in it
# skips and says so, because install.ps1 refuses to run anywhere but Windows.
# That is the keyring recipe's bargain: the workflow is where these must run, and
# it sets AF_INSTALLPS1_REQUIRED so a skip there is a failure. -count=1 because
# the script is run by PowerShell and the cache cannot see the machine it reads.
installps1:
    cd tools && go test ./installps1/ -count=1

# Lint the code the other platforms compile.
#
# The main lint runs on one machine, so it only ever sees the files that
# machine's build tags select. keyring_windows.go and keyring_darwin.go are
# invisible to it, and a file nothing lints drifts: GOOS=windows found an
# unchecked return in the Windows keyring that had been merged and green for a
# day, because no linter on any runner had ever compiled it.
#
# Cross compiling for the lint costs nothing. It needs no runner of that
# platform, since it type checks rather than runs.
lint-platforms:
    cd engine && GOOS=windows golangci-lint run --timeout 15m
    cd engine && GOOS=darwin golangci-lint run --timeout 15m

# The community build does not contain or need the enterprise edition.
#
# editioncheck is the half CI ran and this recipe did not. `just edition` used
# to grep and inspect the binary while the workflow also took ee away and ran
# the whole community suite, so a green run here was never the green CI it
# reads as. It moves ee aside rather than deleting it, and puts it back on any
# exit including an interrupt, because unlike a runner your checkout is not
# thrown away afterwards.
edition:
    #!/usr/bin/env bash
    set -euo pipefail
    go run ./tools/editioncheck .
    if grep -rn --include='*.go' 'antifailure/antifailure/ee' engine tools; then
      echo "an engine package imports ee, which the community build does not have"
      exit 1
    fi
    if grep -rn --include='*.ts' --include='*.json' -e 'antifailure-ee' -e 'ee/web' web/apps web/packages; then
      echo "the community web references enterprise code"
      exit 1
    fi
    cd engine && CGO_ENABLED=0 go build -o /tmp/af-community ./cmd/af
    if strings /tmp/af-community | grep -E 'antifailure/(antifailure/)?ee/'; then
      echo "the community binary contains enterprise package paths"
      exit 1
    fi
    echo "no enterprise symbols in the community binary"

# No new commit is authored by an address that belongs to somebody else. The
# pre-commit hook says so locally and CI says so on every push.
authorship:
    #!/usr/bin/env bash
    set -uo pipefail
    base=$(git merge-base origin/main HEAD 2>/dev/null || echo "HEAD~1")
    bad=$(git log --format='%H %an <%ae>' "$base..HEAD" | grep -F 'potatogreenbean204@gmail.com' || true)
    if [ -n "$bad" ]; then
      echo "These commits are authored by an address belonging to a different GitHub account:"
      echo "$bad"
      echo "  git config user.email 67278851+VirSanghavi@users.noreply.github.com"
      echo "  git commit --amend --reset-author --no-edit"
      exit 1
    fi
    echo "attributed"

# Nothing this repository created is still running.
#
# The machine's ClickHouse and its MySQL are the exceptions, and they are
# exceptions rather than oversights. A store server is not an environment
# resource: goldens and branches are databases on it, several environments
# share one, and `af down` deliberately leaves it running because starting it
# costs the better part of a minute and the next `af up` would pay that again.
# There is exactly one per engine, under a fixed name, so it cannot accumulate,
# and every branch and every golden inside it is still swept by the suites' own
# leak checks.
#
# docker ps has no label!= filter, so the kind is formatted out and the
# exceptions are dropped here rather than by the daemon.
#
# What is inside the two servers is printed first and never fails, the same
# listing as ci.yml's "The goldens the suites left behind": a server is meant
# to outlive a run and the databases on it are not, so this is where a suite
# that forgot its cleanup shows up. The MySQL's root password is read from the
# container's own environment rather than written here.
leaks:
    #!/usr/bin/env bash
    if docker inspect af-clickhouse > /dev/null 2>&1; then
      if dbs=$(docker exec af-clickhouse clickhouse-client --query \
          "SELECT name FROM system.databases WHERE name LIKE 'af_golden_%' FORMAT TSV"); then
        echo "golden databases on the managed ClickHouse: $(printf '%s' "$dbs" | grep -c .)"
        printf '%s\n' "$dbs" | sed '/^$/d; s|^|  |'
      else
        echo "golden databases: could not look, the managed ClickHouse did not answer"
      fi
    fi
    q="SELECT SCHEMA_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME LIKE 'af\\_golden\\_%' OR SCHEMA_NAME LIKE 'af\\_env\\_%' OR SCHEMA_NAME LIKE 'af\\_cand\\_%'"
    if docker inspect af-mysql > /dev/null 2>&1; then
      if dbs=$(docker exec -e Q="$q" af-mysql \
          sh -c 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec mysql -uroot -N -e "$Q"'); then
        echo "golden, branch and candidate databases on the managed MySQL: $(printf '%s' "$dbs" | grep -c .)"
        printf '%s\n' "$dbs" | sed '/^$/d; s|^|  |'
      else
        echo "MySQL databases: could not look, the managed MySQL did not answer"
      fi
    fi
    managed=$(docker ps -a --filter label=dev.antifailure.managed \
      --format '{{{{.ID}} {{{{.Names}} {{{{.Label "dev.antifailure.kind"}}')
    leaked=$(printf '%s\n' "$managed" | grep -v -E ' (clickhouse|mysql)-server$' | grep . || true)
    left=$(printf '%s' "$leaked" | grep -c . || true)
    nets=$(docker network ls -q --filter label=dev.antifailure.managed | wc -l | tr -d ' ')
    echo "containers: $left, networks: $nets"
    if [ "$left" != "0" ] || [ "$nets" != "0" ]; then
      printf '%s\n' "$leaked"
      echo "something was left behind"
      exit 1
    fi

# Remove build output and gate reports.
clean:
    rm -rf bin {{reports}}
    @echo "clean"

# Known vulnerabilities that our code can actually reach.
#
# Not part of `just gate`, and that is deliberate rather than an oversight. The
# answer comes from the Go vulnerability database, so it is not a function of
# this tree: the same commit is clean today and not clean tomorrow. `just gate`
# promises that green here means green in CI, and a scan whose input moves under
# it cannot keep that promise in either direction. It also needs the network.
#
# security.yml runs it on every pull request and again every morning, which is
# where a check like this belongs. Run it here whenever you change a dependency.
vuln:
    go run ./tools/vulncheck .

# The same question for the JavaScript, which nothing was asking.
#
# govulncheck covers the Go modules. Every `npm ci` in ci.yml passes --no-audit,
# so the seven lockfiles here, one of them the control plane that faces the
# internet, had no advisory check at all. tools/npmaudit runs `npm audit`
# against each and holds the result to .npmaudit.yaml the way vulncheck holds
# govulncheck's to .govulncheck.yaml: an advisory with no written decision fails,
# and so does a decision past its expiry or one that matches nothing.
#
# Out of `just gate` for exactly vuln's reason: the answer comes from the
# registry's advisory database rather than from this tree, and `just gate` has
# to work on a plane. security.yml runs it beside vuln, on every pull request
# and again every morning.
npmaudit:
    go run ./tools/npmaudit .

# The linter set CONTRIBUTING describes.
#
# Part of `just gate` since the count reached zero. It was kept out while there
# were findings that predated the config, because a gate that fails every
# branch for something none of them did is one people learn to route around.
lint:
    #!/usr/bin/env bash
    set -euo pipefail
    if ! command -v golangci-lint > /dev/null; then
      echo "golangci-lint is not installed. brew install golangci-lint"
      exit 1
    fi
    cd engine
    # verify before run. `run` does not validate the config, so an invalid one
    # passes locally and fails the moment CI's action verifies it, which is
    # exactly what happened with an empty misspell key.
    golangci-lint config verify
    golangci-lint run --timeout 15m ./...

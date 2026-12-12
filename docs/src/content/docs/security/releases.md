---
title: Releases and how to verify one
description: What a build is made of, how to check that what you downloaded is what we published, and how to rebuild it yourself and compare.
sidebar:
  order: 1
---

The install command on the front page pipes a script into a shell. That is
convenient and it means the build artifacts are the security boundary for
everybody who uses this product. This page is how you stop taking our word for
it.

Three checks are available, and they answer different questions:

| Check | Question it answers |
| --- | --- |
| Checksum | Did the file arrive intact? |
| Signature | Did we publish it? |
| Rebuild | Was it built from the source it claims? |

The first is the weakest and the fastest. The third is the strongest and takes
a few minutes. Most people should do the first two.

## Which build you have

Every commit on `main` that passes CI is published as a build. A build is named
by its build id, which is the date and time of its commit followed by the first
seven characters of the commit, for example `20261212-153045-1a2b3c4`. The
release page titles each build with its id, and `af version` prints it.

The examples below read the build id and the commit from variables, so they
work for the newest build and for any build you name. The first variable
finds the newest one:

```sh
REPO=antifailure/antifailure
TAG=$(curl -fsSI -o /dev/null -w '%{redirect_url}' "https://github.com/$REPO/releases/latest" | sed 's|.*/tag/||')
ID=${TAG#build-}
echo "checking build $ID"
```

To check an older build, set `ID` yourself to the id from the releases page, with
the `build-` prefix removed. Releases from before builds existed are numbered
instead, such as `1.10.0`, published under the tag `v1.10.0`. Their archives are
named with that number, and they are checked the same way, with the differences
noted in the signature section.

## What a build contains

Each build publishes six archives, one per platform, plus the files you check
them with.

| File | What it is |
| --- | --- |
| `antifailure_<id>_<os>_<arch>.tar.gz` | For macOS and Linux, `amd64` and `arm64`: the `af` binary, the agent runner's source, the licence and the README |
| `antifailure_<id>_windows_<arch>.zip` | For Windows, `amd64` and `arm64`: the same, with the binary named `af.exe`. Not code signed yet |
| `checksums.txt` | The SHA256 of every archive |
| `checksums.txt.sigstore.json` | A signature over `checksums.txt`, with the certificate that made it |
| `sbom.spdx.json` | An SPDX bill of materials, read out of the built binaries |
| `sbom.spdx.json.sigstore.json` | A signature over the bill of materials |
| `THIRD_PARTY_NOTICES.md` | Attribution, generated from what is actually linked, as the union over all six platforms |

Only `checksums.txt` is signed rather than each archive. That is deliberate.
`checksums.txt` names every archive by its hash, so one signature covers all of
them, and checking it is two commands instead of eight. Eight things to check
get checked zero times.

## Check the checksum

The installer does this for you and refuses to install a file that does not
match. If you downloaded an archive by hand, put it in the same folder as
`checksums.txt`, then run:

```sh
sha256sum --check --ignore-missing checksums.txt
```

On macOS, `shasum -a 256 -c --ignore-missing checksums.txt`.

This proves the file is not corrupt. It proves nothing about who wrote
`checksums.txt`, which is what the signature is for.

## Check the signature

Everything on this page works for builds, and for releases from v1.0.0 onwards.
v0.1.0 and v0.1.1 were built before the signing and the reproducible archives
existed, so they carry no `.sigstore.json` bundle and rebuilding them does not
produce the bytes that were published. A release that ran these steps carries
`checksums.txt.sigstore.json` and `sbom.spdx.json`; a release that carries
neither did not, and that is a thing you can check rather than take on trust.

Install [cosign](https://docs.sigstore.dev/cosign/system_config/installation/).
The identity is long and you need it three times, so name it once. It is the
publish workflow on `main`, the workflow that signs every build:

```sh
IDENTITY="https://github.com/$REPO/.github/workflows/publish.yml@refs/heads/main"
ISSUER="https://token.actions.githubusercontent.com"
```

Then check the checksums:

```sh
cosign verify-blob \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity "$IDENTITY" \
  --certificate-oidc-issuer "$ISSUER" \
  checksums.txt
```

`Verified OK` means the file is the one that was signed.

Releases numbered before builds were signed by a different workflow, the release
workflow, at the tag of the release. For those, set the identity to
`IDENTITY="https://github.com/$REPO/.github/workflows/release.yml@refs/tags/v$ID"`
and use the same commands.

There is no public key to fetch, because there is no signing key. The publish
workflow asks GitHub for a short lived identity token, proves to Sigstore that
this workflow in this repository is running, and gets a certificate that expires
almost immediately. Nothing is stored, so there is nothing to leak and nothing
to rotate.

`--certificate-identity` is the part that makes this mean anything. Without it
you would be checking that somebody signed the file, which anybody can do.
With it you are checking that this workflow, in this repository, on `main`
signed it. If you leave it out, cosign refuses rather than checking less.

The bill of materials is signed the same way, with its own bundle:

```sh
cosign verify-blob \
  --bundle sbom.spdx.json.sigstore.json \
  --certificate-identity "$IDENTITY" \
  --certificate-oidc-issuer "$ISSUER" \
  sbom.spdx.json
```

### Proving your check can fail

A verification you have only ever run against good input has told you nothing.
Change a byte and watch it refuse:

```sh
cp checksums.txt tampered.txt
printf 'x' >> tampered.txt
cosign verify-blob \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity "$IDENTITY" \
  --certificate-oidc-issuer "$ISSUER" \
  tampered.txt
```

That must fail. The publish workflow runs this same pair, the good file and the
tampered copy, on every build, and refuses to publish if the tampered one is
accepted.

## Rebuild it yourself

The archives are reproducible. Building a build's commit again produces the same
bytes, so you can compare a hash you computed against the one we published
instead of trusting either of us.

The build id names the commit, and the same commit has the git tag
`build-<id>`. Check that tag out, then read the two values the build needs from
it:

```sh
git clone https://github.com/antifailure/antifailure
cd antifailure
git checkout "build-$ID"
SHA=$(git rev-parse HEAD)
DATE=$(git show -s --format=%cI HEAD)
./tools/release/build.sh linux amd64 "$ID" "$SHA" "$DATE" dist stage
sha256sum "dist/antifailure_${ID}_linux_amd64.tar.gz"
```

Change `linux amd64` to your own platform, and the hash should be the line for
that archive in `checksums.txt`. For a release from before builds existed,
replace `build-$ID` with its tag, `v$ID`, and set `ID` to the version without
the `v`. You need the same Go version the build used, which is the one in
`engine/go.mod`.

Three things make this work, and all three are load bearing:

* `-trimpath`, so the directory you built in does not reach the binary.
* The build date comes from the commit, not from the clock. Every build of one
  commit therefore agrees.
* The archive is written by `tools/reltar` rather than by `tar`, with a fixed
  modification time, no ownership, normalised permissions and sorted entries.

Without the third the binaries matched and the archives never did. `tar` takes
each entry's timestamp from the filesystem and `gzip` writes another into its
own header, so two builds a minute apart produced two different archives of one
identical binary. That is fixed, and `just reproducible` builds twice in two
directories and compares, on every pull request.

### What reproducibility here does and does not cover

Covered: the six release archives and the binaries inside them.

Not covered: `sbom.spdx.json`. An SPDX document records the moment it was
created and a unique document namespace, so two runs differ by design. Verify
it with its signature, not by rebuilding it.

## The bill of materials

`sbom.spdx.json` lists what is inside the binaries. It is read out of the built
artifacts rather than generated from `go.mod`, because Go records the module
graph it actually linked inside the binary. Reading the artifact answers what
shipped; reading `go.mod` answers what was asked for. Those differ whenever a
build constraint or a pruned dependency changes what the linker kept.

Every build runs `tools/sbomcheck` over it before publishing. That validates
the document against the published SPDX 2.3 schema and then asks the question a
schema cannot: does it record the SHA256 of every binary that actually ships. A
bill of materials can be perfectly valid SPDX and describe nothing at all, which
is exactly what this one did before the check existed.

One gap, stated rather than left to be found: the agent runner ships as source
with `playwright` declared as a version range, resolved on your machine when you
run `af runner install`. The bill of materials covers the Go dependencies
compiled into `af` and cannot name a runner dependency version that is not
chosen yet.

## If a build goes out wrong

Do not delete a published build or move its tag. Anyone who already fetched it
has the bytes they fetched, and the signature names the build's commit. Ship a
new commit instead, and use the rollback command in
[How a change ships](/docs/self-hosting/releasing#rolling-back) to move people
off the bad build in the meantime.

For maintainers, the path from a commit to a published build, and what to check
at each stage, is [How a change ships](/docs/self-hosting/releasing).

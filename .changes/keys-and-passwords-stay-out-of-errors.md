# security

A password or an access key could be printed in an error, a CI log or a comment on a
pull request: from a line of a `.env` file that does not parse, from the address of a
model gateway or an audit destination that is down, from `af net explain`, and from a
form that the SDK recorded. Each is now masked. With one Vault secret for every
variable, a pull request could name a path outside the configured one and be given
another team's secret; such a name is refused. The key check no longer reports a page
that only shows what a key looks like.

# fixed

Audit entries are no longer reported as sent when the receiver redirected them, had hung
up, or was an S3 archive under a folder name with an equals sign. The compliance report
no longer calls an untouched audit log broken on an installation with two organizations,
and no longer fails a company because it removed a member. A Vault AppRole logs in at the
start and again when its token ends.

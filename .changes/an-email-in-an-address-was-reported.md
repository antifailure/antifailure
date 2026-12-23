# security

An email address in the path of a page was reported as it was.

A report keeps the path of an address and replaces the parts that hold a value,
such as a number, a token or a key. An email address or a handle has none of
those shapes, so `/customers/anna@example.com` stood in reports and pull request
comments as it was. A part with an at sign is now replaced with `:token` too,
also when it is escaped, in the runner and again in the engine.

A plain name, such as `/customers/anna`, is still kept.

package verify

// ProductionLimits are the time limits that the login of the refresh gets in production.
// A copy does not have them: they belong to the server, the database or the login, and a
// dump of one database carries none of those.
type ProductionLimits struct {
	Statement TimeLimit `json:"statement_timeout"`
	Lock      TimeLimit `json:"lock_timeout"`
}

// TimeLimit is one of them in milliseconds, and 0 means that there is none.
type TimeLimit struct {
	MS int64 `json:"ms"`
	// Source is where Postgres took it from, in the words of pg_settings.
	Source string `json:"source"`
	// OthersMS is what the database gives a login without a limit of its own. It is
	// recorded only when the login of the refresh has its own, which hides it.
	OthersMS *int64 `json:"others_ms,omitempty"`
	// SomeLonger says whether any login has a longer limit of its own than the others, or
	// has turned it off. It names none, and it is missing when that could not be read.
	SomeLonger *bool `json:"some_longer,omitempty"`
}

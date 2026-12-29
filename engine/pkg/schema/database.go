package schema

// DBNone leaves storage to the application, for example a local SQLite file.
const DBNone DBProvider = "none"

// HasPostgres includes the default Docker database even before normalization.
// Only an explicit provider of none opts out.
func (m *Manifest) HasPostgres() bool {
	return m != nil && (m.Database == nil || m.Database.Provider != DBNone)
}

package masking

import "strings"

// A migration tool writes one row for each migration it ran, and reads the names
// back on the next start. Replaced, they say that nothing ran, and the
// application runs every migration again on tables that exist. The names are
// file names from the repository, so there is nothing of a customer's in them.
//
// A table is taken for one of these only when its name is right and it has no
// column the tool does not make. A column that can hold more than a name (the
// error text of a failed migration, who ran it) is left out, and is replaced
// like any other.
var migrationLedgers = []struct {
	table string
	// names are the columns kept. others are the ones the tool also makes.
	names, others string
}{
	{"_prisma_migrations", "id checksum migration_name", "finished_at logs rolled_back_at started_at applied_steps_count"},
	{"django_migrations", "app name", "id applied"},
	{"django_content_type", "app_label model", "id"},
	{"auth_permission", "name codename", "id content_type_id"},
	{"schema_migrations", "version", "dirty inserted_at"},
	{"ar_internal_metadata", "key value", "created_at updated_at"},
	{"schema_version", "version", ""},
	{"alembic_version", "version_num", ""},
	{"knex_migrations", "name", "id batch migration_time"},
	{"migrations", "name migration", "id timestamp batch"},
	{"sequelizemeta", "name", ""},
	{"pgmigrations", "name", "id run_on"},
	{"mikro_orm_migrations", "name", "id executed_at"},
	{"kysely_migration", "name timestamp", ""},
	{"kysely_migration_lock", "id", "is_locked"},
	{"__drizzle_migrations", "hash", "id created_at"},
	{"__diesel_schema_migrations", "version", "run_on"},
	{"__efmigrationshistory", "migrationid productversion", ""},
	{"_sqlx_migrations", "description checksum", "version installed_on success execution_time"},
	{"flyway_schema_history", "version description type script", "installed_rank checksum installed_by installed_on execution_time success"},
}

const migrationLedgerWhy = "The migration tool wrote this from file names in the repository and reads it back on the next start, so it is kept."

// migrationLedger reports a column a migration tool keeps its own record in.
func migrationLedger(t Table, column string) bool {
	for _, l := range migrationLedgers {
		if !strings.EqualFold(l.table, t.Name) {
			continue
		}
		names, others := setOf(l.names), setOf(l.others)
		for _, c := range t.Columns {
			if n := strings.ToLower(c.Name); !names[n] && !others[n] {
				return false
			}
		}
		return names[strings.ToLower(column)]
	}
	return false
}

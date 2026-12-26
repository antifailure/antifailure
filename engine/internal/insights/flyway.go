package insights

import (
	"context"
	"hash/crc32"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Flyway checksums UTF-8 lines without their terminators or initial BOM.
// Postgres stores the resulting 32 bits as a signed integer.
func flywayChecksum(sql string) int32 {
	sql = strings.TrimPrefix(sql, "\ufeff")
	sql = strings.ReplaceAll(sql, "\r", "")
	sql = strings.ReplaceAll(sql, "\n", "")
	return int32(crc32.ChecksumIEEE([]byte(sql)))
}

// A repeatable has no version. Match the last successful installation of
// each script, including its folder relative to the Flyway location.
func (s MigrationSet) recordedRepeatables(ctx context.Context, conn *pgx.Conn, applied map[string]bool) error {
	want := map[string]Migration{}
	for _, m := range s.Migrations {
		if strings.HasPrefix(m.Name, "R__") {
			want[m.Name] = m
		}
	}
	if len(want) == 0 {
		return nil
	}
	rows, err := conn.Query(ctx, `SELECT DISTINCT ON (script) script, checksum
 FROM flyway_schema_history WHERE success AND version IS NULL
 ORDER BY script, installed_rank DESC`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var script string
		var sum *int32
		if err := rows.Scan(&script, &sum); err != nil {
			return err
		}
		if m, ok := want[script]; ok && sum != nil && flywayChecksum(m.SQL) == *sum {
			applied[m.Version] = true
		}
	}
	return rows.Err()
}

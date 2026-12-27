package mysql_test

import (
	"context"
	"fmt"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/datastore/mysql"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// A column in one of the older East Asian encodings holds a few thousand characters.
// A replacement outside them stops the refresh, because the server is strict.
func TestMask_ReplacesLettersInsideTheEncodingOfTheColumn(t *testing.T) {
	server := requireServer(t)
	for charset, names := range map[string][]string{
		"euckr":  {"김하늘별", "歐陽小明", "Тильда"},
		"gb2312": {"欧阳小明", "さくらこ", "キャサリン", "Θαλεια"},
		"big5":   {"歐陽小明", "諸葛月華"},
		"sjis":   {"桜井花子", "さくらこ", "キャサリン", "Тильда"},
	} {
		t.Run(charset, func(t *testing.T) {
			name, db := source(t, server)
			exec(t, db, "CREATE TABLE people (id int PRIMARY KEY, phone varchar(40), code varchar(40)) CHARACTER SET "+charset)
			for i := range 400 {
				v := fmt.Sprintf("%s %d", names[i%len(names)], i)
				_, err := db.Exec("INSERT INTO people VALUES (?, ?, ?)", i, v, v)
				require.NoError(t, err)
			}
			var lost int
			require.NoError(t, db.QueryRow("SELECT count(*) FROM people WHERE phone LIKE '%?%'").Scan(&lost))
			require.Zero(t, lost, "%s does not hold one of these names, so the fixture proves nothing", charset)
			rules, err := masking.NewRuleSet([]masking.Rule{
				{Column: "phone", Transform: "phone", Why: "a number"},
				{Column: "code", Transform: "string_fpe", Why: "a code"},
			})
			require.NoError(t, err)
			at, err := url.Parse(server.Reveal())
			require.NoError(t, err)
			at.Path = "/" + name
			_, err = mysql.Mask(context.Background(), secrets.New(at.String()), mysql.MaskOptions{Key: liveKey(t), Rules: rules, RulesHash: "live"})
			require.NoError(t, err)
			for _, n := range names {
				var left int
				require.NoError(t, db.QueryRow("SELECT count(*) FROM people WHERE phone LIKE ? OR code LIKE ? OR phone LIKE '%?%' OR code LIKE '%?%'", "%"+n+"%", "%"+n+"%").Scan(&left))
				require.Zero(t, left, n)
			}
		})
	}
}

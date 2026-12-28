package mysql_test

import (
	"context"
	"fmt"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/datastore/mysql"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/verify"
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

// Such a column holds a character outside its encoding only as \u.
func TestMask_KeepsAnEscapedCharacterEscaped(t *testing.T) {
	server := requireServer(t)
	for charset, v := range map[string]string{
		"utf8mb3": `{"home":"0770 \ud83d\ude00"}`,
		"latin1":  `{"home":"\u0422\u0438\u043b"}`,
	} {
		t.Run(charset, func(t *testing.T) {
			name, db := source(t, server)
			exec(t, db, "CREATE TABLE people (id int PRIMARY KEY, phone varchar(40), code varchar(40)) CHARACTER SET "+charset)
			_, err := db.Exec("INSERT INTO people VALUES (1, ?, ?)", v, v)
			require.NoError(t, err)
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
			for _, c := range []string{"phone", "code"} {
				var got string
				require.NoError(t, db.QueryRow("SELECT "+c+" FROM people").Scan(&got))
				require.NotEqual(t, v, got)
				require.Len(t, got, len(v), "every escape is one still: %s", got)
			}
		})
	}
}

// The copy says which column with JSON the app may not be able to read.
func TestMask_SaysWhereKeysInsideJSONWereReplaced(t *testing.T) {
	server := requireServer(t)
	name, db := source(t, server)
	exec(t, db, "CREATE TABLE people (id int PRIMARY KEY, phone varchar(80), code varchar(80))",
		`INSERT INTO people VALUES (1, '{"tilda":"0770","home":null}', '{"tilda":"0770"}')`)
	rules, err := masking.NewRuleSet([]masking.Rule{
		{Column: "phone", Transform: "phone", Why: "a number"},
		{Column: "code", Transform: "string_fpe", Why: "a code", KeepKeys: true},
	})
	require.NoError(t, err)
	at, err := url.Parse(server.Reveal())
	require.NoError(t, err)
	at.Path = "/" + name
	res, err := mysql.Mask(context.Background(), secrets.New(at.String()), mysql.MaskOptions{Key: liveKey(t), Rules: rules, RulesHash: "live"})
	require.NoError(t, err)
	require.Len(t, res.ReplacedKeys, 1)
	require.Contains(t, res.ReplacedKeys[0].Column, "people.phone")
	require.Equal(t, 1, res.ReplacedKeys[0].Keys)
	var phone, code string
	require.NoError(t, db.QueryRow("SELECT phone, code FROM people").Scan(&phone, &code))
	require.NotContains(t, phone, "tilda")
	require.Contains(t, phone, `"home":null`)
	require.Contains(t, code, `"tilda"`)
	require.NotContains(t, code, "0770")
}

// Names that a broad rule keeps stop the copy, under the name of the copy, and the line in
// the refusal has the name of the source. It works at the next refresh.
func TestMask_TheLineKeepsAColumnWithNames(t *testing.T) {
	server := requireServer(t)
	rules := []masking.Rule{{Column: "composer", Transform: "preserve", Why: "a shortcut"}, {Column: "notes", Transform: "preserve", Why: "a shortcut"}}
	refresh := func() verify.Report {
		name, db := source(t, server)
		exec(t, db, "CREATE TABLE track (id int PRIMARY KEY, composer varchar(80), notes text)",
			"INSERT INTO track VALUES (1, 'Maria Quennel', 'we asked Maria Quennel about it'), (2, 'Peter Marrable', 'nothing left to do here at all')")
		set, err := masking.NewRuleSet(rules)
		require.NoError(t, err)
		at, err := url.Parse(server.Reveal())
		require.NoError(t, err)
		at.Path = "/" + name
		res, err := mysql.Mask(context.Background(), secrets.New(at.String()), mysql.MaskOptions{Key: liveKey(t), Rules: set, RulesHash: "live", Schema: "shop"})
		require.NoError(t, err)
		report, err := mysql.Scan(context.Background(), secrets.New(at.String()), mysql.ScanOptions{Masked: res.Masked})
		require.NoError(t, err)
		return report
	}
	report := refresh()
	require.Len(t, report.Findings, 1)
	require.Equal(t, verify.LooksPerson, report.Findings[0].Detector)
	require.Equal(t, 2, report.Findings[0].Rows)
	require.Len(t, report.Kept, 1)
	require.Contains(t, report.Findings[0].Keep, `table: "shop.track"`)
	var added []masking.Rule
	require.NoError(t, yaml.Unmarshal([]byte(report.Findings[0].Keep), &added))
	rules = append(added, rules...)
	report = refresh()
	require.Empty(t, report.Findings)
	require.Len(t, report.Kept, 2)
}

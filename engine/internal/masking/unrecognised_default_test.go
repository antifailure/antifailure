package masking_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// public.production_usage.reasons was a text[] that held an email. Init drafted
// "Decide whether that is fine" preserve for it and only the verifier, on the
// fourth run, caught it (fifth Posthouse proof, which counted 29 such columns).
// A list of text gets what a text column gets, never an automatic preserve.
func TestUnrecognisedTypes_GetTheDefaultTheirTypeDeserves(t *testing.T) {
	tables := []masking.Table{{
		Schema: "public", Name: "usage",
		Columns: []masking.ColumnInfo{
			{Name: "reasons", Type: "ARRAY", SQLType: "text[]", Nullable: true},
			{Name: "labels", Type: "ARRAY", SQLType: "character varying(20)[]", Nullable: false},
			{Name: "counts", Type: "ARRAY", SQLType: "integer[]", Nullable: true},
			{Name: "state", Type: "USER-DEFINED", SQLType: "usage_state", Enum: true},
			{Name: "states", Type: "ARRAY", SQLType: "usage_state[]", Enum: true},
			{Name: "rel", Type: "regclass", SQLType: "regclass", Nullable: true},
			{Name: "blob", Type: "bytea", SQLType: "bytea", Nullable: true},
			{Name: "blob_required", Type: "bytea", SQLType: "bytea"},
		},
	}}
	byCol := assignmentsFor(t, tables, nil)
	for _, c := range []string{"usage.reasons", "usage.labels"} {
		require.Equal(t, "each:free_text", byCol[c].Transform, c)
	}
	require.Equal(t, masking.PreserveTransform, byCol["usage.state"].Transform)
	require.Equal(t, masking.PreserveTransform, byCol["usage.states"].Transform)
	require.Contains(t, byCol["usage.state"].Why, "enum")
	require.Equal(t, masking.PreserveTransform, byCol["usage.rel"].Transform)
	require.Equal(t, "nullify", byCol["usage.blob"].Transform)
	require.Equal(t, "hash_hex", byCol["usage.blob_required"].Transform)
	// A list of numbers holds no text and is reported as before.
	require.Empty(t, byCol["usage.counts"].Transform)
	require.True(t, byCol["usage.counts"].Unmatched)

	for _, c := range []string{"usage.reasons", "usage.state", "usage.rel", "usage.blob", "usage.blob_required"} {
		require.False(t, byCol[c].Unmatched, c+" is decided, not left to a person to notice")
	}

	// The drafted file says the same, and never asks anybody to decide.
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	for _, r := range masking.DraftRules(tables, rs.Assign(tables)) {
		if r.Column == "counts" {
			continue
		}
		require.False(t, strings.Contains(r.Why, "Decide whether that is fine"), "%s: %s", r.Column, r.Why)
	}
	for _, r := range masking.DraftRules(tables, rs.Assign(tables)) {
		if r.Column == "reasons" {
			require.Equal(t, "each:free_text", r.Transform)
		}
	}
}

func TestCatalog_ReadsEnumsAndEnumListsAsEnums(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TYPE mood AS ENUM ('ok', 'bad');
CREATE DOMAIN shortname AS text;
CREATE TABLE feelings (id integer PRIMARY KEY, now_mood mood, past_moods mood[], note text, tags text[], who shortname, ref regclass);
`)
	defer done()
	tables, err := masking.ReadCatalog(context.Background(), conn)
	require.NoError(t, err)
	var f masking.Table
	for _, tb := range tables {
		if tb.Name == "feelings" {
			f = tb
		}
	}
	enum := map[string]bool{}
	for _, c := range f.Columns {
		enum[c.Name] = c.Enum
	}
	require.True(t, enum["now_mood"])
	require.True(t, enum["past_moods"])
	require.False(t, enum["note"])
	require.False(t, enum["tags"])
	require.False(t, enum["who"], "a domain over text is not an enum")
	byCol := assignmentsFor(t, tables, nil)
	require.Equal(t, masking.PreserveTransform, byCol["feelings.now_mood"].Transform)
	require.Equal(t, "each:free_text", byCol["feelings.tags"].Transform)
}

package report_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
)

func revenue() report.PageChange {
	return report.PageChange{Kind: "value", Page: "/orders", Person: "ann", Label: "Revenue", Named: true, Before: "1,200.00", After: "1,320.00"}
}

func passed() report.Run {
	return report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "w", Verdict: report.VerdictPass}}}
}

// The answer can be "ready", so the first thing under it is the question.
func TestQuestions_StandRightUnderTheAnswer(t *testing.T) {
	run := passed()
	run.PageChanges = []report.PageChange{revenue()}
	run.Findings = []report.Finding{{Rule: "x", Level: report.LevelFail, Title: "A problem"}}
	lines := strings.Split(run.Markdown(), "\n")
	require.Equal(t, "### Antifailure: Not ready to merge", lines[0], "other programs know this line word for word")
	require.Contains(t, lines[2], "1 change to read.")
	require.Contains(t, lines[4], "Did you mean to?")
	require.Contains(t, lines[6], "**Revenue** on `/orders` for ann: **1,200.00** before, **1,320.00** now.")

	run.Findings = nil
	require.Contains(t, run.Markdown(), "### Antifailure: Ready to merge\n", "a question stops no merge")
	require.NotContains(t, passed().Markdown(), "to read")
}

func TestQuestions_FiveAreAskedAndTheRestIsBelow(t *testing.T) {
	run := passed()
	for _, page := range []string{"/a", "/b", "/c", "/d", "/e", "/f", "/g"} {
		c := revenue()
		c.Page = page
		run.PageChanges = append(run.PageChanges, c)
	}
	above, below, found := strings.Cut(run.Markdown(), "<details>")
	require.True(t, found)
	require.Contains(t, above, "`/e`")
	require.NotContains(t, above, "`/f`")
	require.Contains(t, above, "And 2 more, listed below.")
	require.Contains(t, below, "`/f`")
	require.Contains(t, below, "`/g`")
}

// Only numbers, the names of columns and counts leave the machine.
func TestQuestions_WhatIsSharedHoldsNobodysName(t *testing.T) {
	run := passed()
	run.PageChanges = []report.PageChange{
		revenue(),
		{Kind: "value", Page: "/orders", Label: "Ann Smith", Before: "12", After: "13"},
		{Kind: "value", Page: "/orders", Label: "Owner", Named: true, Before: "Bob Jones", After: "Cleo Hart"},
		{Kind: "value", Page: "/orders", Label: "Phone", Named: true, Before: "5550123456", After: "5550123457"},
		{Kind: "cells", Page: "/orders", Label: "Total", Named: true, Before: "10.00", After: "11.00", Rows: 4, Of: 9, Words: "Dora Finch"},
		{Kind: "rows_missing", Page: "/orders", Rows: 9, Of: 9, Words: "Emil Gray"},
	}
	local := run.Markdown()
	raw, err := json.Marshal(run.ForSharing())
	require.NoError(t, err)
	for _, secret := range []string{"Ann Smith", "Bob Jones", "Cleo Hart", "5550123456", "Dora Finch", "Emil Gray"} {
		require.Contains(t, local, secret)
		require.NotContains(t, run.Comment(), secret)
		require.NotContains(t, string(raw), secret)
	}
	for _, open := range []string{"1,200.00", "1,320.00", "Revenue", "Owner", "Total", "10.00", "11.00", "4 of 9 rows"} {
		require.Contains(t, run.Comment(), open)
	}
	require.Equal(t, "Bob Jones", run.PageChanges[2].Before, "the run itself keeps its words")
}

func TestQuestions_EachKindIsASentence(t *testing.T) {
	for want, c := range map[string]report.PageChange{
		"2 of 6 rows in a list on `/o` are gone.":   {Kind: "rows_missing", Page: "/o", Rows: 2, Of: 6},
		"`/o` answers with 403, and opened before.": {Kind: "page", Page: "/o", What: "answers with 403, and opened before"},
		"A number on `/o`: it says something else now. The two values can be about somebody, so only `af ci` on your own computer shows them.": {Kind: "value", Page: "/o"},
		"A column on `/o` is different in 1 of 1 row. The two values can be about somebody, so only `af ci` on your own computer shows them.":  {Kind: "cells", Page: "/o", Rows: 1, Of: 1},
		"A number on `/o`: **3** before, **4** now, and the same on 2 more pages.":                                                             {Kind: "value", Page: "/o", Before: "3", After: "4", More: 2},
		"**Total** on `/o` is different in 1 of 6 rows. One of them: **3** before, **4** now.":                                                 {Kind: "cells", Page: "/o", Label: "Total", Before: "3", After: "4", Rows: 1, Of: 6},
	} {
		require.Equal(t, want, c.Says())
	}
}

// It is the one question that keeps a run from being ready.
func TestQuestions_AnEmptyListHasNoAnswer(t *testing.T) {
	run := passed()
	run.PageChanges = []report.PageChange{{Kind: report.PageListEmpty, Page: "/people/Ren%C3%A9", Person: "ann", Rows: 6, Of: 6, Words: "It says: No friends of Anna"}, revenue()}
	require.Equal(t, report.MayMergeUnknown, run.Answer().MayMerge)
	require.Len(t, run.Answer().Gaps, 1)
	require.NotContains(t, run.Answer().Gaps[0].Name, "/people", "the names of the application stay out of it")
	lines := strings.Split(run.Comment(), "\n")
	require.Equal(t, "### Antifailure: Could not tell if this is ready to merge", lines[1])
	require.Contains(t, lines[7], "`/people/:token` for ann has a list that is empty now and had 6 rows before.")
	require.Contains(t, lines[7], "path `/people/:token`")
	require.Contains(t, lines[7], "No table in the database was found with fewer rows.")
	require.NotContains(t, lines[7], "still in the database", "nobody looked at which rows they were")
	require.NotContains(t, run.Comment(), "Anna")
	require.Contains(t, run.Markdown(), "No friends of Anna")
	run.Findings = []report.Finding{{Rule: "x", Level: report.LevelFail, Title: "A problem"}}
	require.Equal(t, report.MayMergeNo, run.Answer().MayMerge, "a problem is still a problem")
}

// A question that shows no value cannot be answered, so every value that says nothing about a
// person is shown.
func TestQuestions_WhichValuesAreShared(t *testing.T) {
	for value, shared := range map[string]bool{
		"12": true, "$1,250.00": true, "7.5 %": true, "-3": true, "195 / 200": true, "3 / 1,204": true, "12 EUR": true, "1,250.00 USD": true, "14:05": true, "9:30 pm": true, "14:05:59": true,
		"4m 30s": true, "2 hours": true, "5 minutes ago": true, "34 years": false, "250 ms": true, "1.2k": true, "3.4 MB": true,
		"12/27": false, "3/1984": false, "12/5": false, "120/80": false, "12 /27": false, "12/ 27": false, "12 MAR": false, "10 ANN": false,
		"1984-03-02": false, "02.03.1984": false, "3/2/1984": false, "030/1234567": false, "555 / 1234567": false, "4111 1111": false, "10 Ann": false, "5 Bob 3": false,
		"25:00": false, "Ann": false, "12 34": false,
	} {
		c := report.PageChange{Kind: "value", Before: value, After: value}.ForSharing()
		require.Equal(t, shared, c.Before != "" && c.After != "", value)
	}
	require.Empty(t, report.PageChange{Before: "12", After: "10 Ann"}.ForSharing().Before, "both or none")
}

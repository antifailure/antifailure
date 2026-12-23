package env

import "encoding/json"

// MarshalJSON writes a workflow with no expect as an empty list.
//
// A nil slice is null in JSON. The runner read null as a list and threw, once
// while judging the page and again while writing the result, so one workflow
// without expect ended the run for every workflow and the report blamed the
// environment. It is done here, where the document is written, so no code that
// builds one has to remember it.
func (d workflowDoc) MarshalJSON() ([]byte, error) {
	type plain workflowDoc
	if d.Expect == nil {
		d.Expect = []string{}
	}
	return json.Marshal(plain(d))
}

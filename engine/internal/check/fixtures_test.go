package check

import "github.com/antifailure/antifailure/engine/pkg/schema"

// checkNamed is a manifest check with only the fields these tests read set.
func checkNamed(name, timeout string) schema.Check {
	return schema.Check{Name: name, Command: "npm", Timeout: timeout}
}

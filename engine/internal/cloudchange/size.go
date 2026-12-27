package cloudchange

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	number  = regexp.MustCompile(`^([\d.]+)\s*([A-Za-z]*)$`)
	units   = map[string]float64{"": 1, "m": 1e-3, "k": 1e3, "M": 1e6, "G": 1e9, "Ki": 1 << 10, "Mi": 1 << 20, "Gi": 1 << 30, "Ti": 1 << 40}
	awsSize = regexp.MustCompile(`^db\.([a-z])\w*\.(\d*)(\w+)$`)
	gcpSize = regexp.MustCompile(`^db-(?:custom-\d+-(\d+)|n1-(standard|highmem)-(\d+)|(f1-micro)|(g1-small)|perf-optimized-N-(\d+))$`)
	azSize  = regexp.MustCompile(`^(?:GP|MO|B)_Standard_([BDE])(\d+)(ms)?`)
	awsGB   = map[string]float64{"nano": .5, "micro": 1, "small": 2, "medium": 4, "large": 8, "xlarge": 16}
)

// quantity reads an amount of memory, processor time or copies. It is -1 for what
// it cannot read.
func quantity(s string) float64 {
	m := number.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return -1
	}
	n, err := strconv.ParseFloat(m[1], 64)
	unit, known := units[m[2]]
	if err != nil || !known {
		return -1
	}
	return n * unit
}

// serverSize is about how much memory in GB a database machine has, from its name.
func serverSize(s string) float64 {
	n := func(t string) float64 { v, _ := strconv.ParseFloat(t, 64); return v }
	if m := awsSize.FindStringSubmatch(s); m != nil && awsGB[m[3]] > 0 {
		gb := awsGB[m[3]]
		if m[2] != "" {
			gb *= n(m[2])
		}
		if m[1] == "r" || m[1] == "x" {
			gb *= 2
		}
		return gb
	}
	if m := gcpSize.FindStringSubmatch(s); m != nil {
		switch {
		case m[1] != "":
			return n(m[1]) / 1024
		case m[2] == "standard":
			return n(m[3]) * 3.75
		case m[2] == "highmem":
			return n(m[3]) * 6.5
		case m[4] != "":
			return .6
		case m[5] != "":
			return 1.7
		}
		return n(m[6]) * 8
	}
	if m := azSize.FindStringSubmatch(s); m != nil {
		switch {
		case m[1] == "E":
			return n(m[2]) * 8
		case m[1] == "B" && m[3] == "":
			return n(m[2]) * 2
		}
		return n(m[2]) * 4
	}
	return -1
}

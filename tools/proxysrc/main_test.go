package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// The packaged sources are part of every engine, and the file that holds them is too
// large for a reviewer. This compares all of it with what the generator makes, so
// nothing can stand in it that is not in the packages it was made from.
func TestTheGeneratedFileIsWhatTheGeneratorMakes(t *testing.T) {
	engine := filepath.Join("..", "..", "engine")
	want, err := Generate(engine)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(engine, "internal", "proxyimage", "sources.gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("sources.gen.go is not what tools/proxysrc makes: %d bytes, and the generator makes %d. Run 'go run ./tools/proxysrc'.", len(got), len(want))
	}
}

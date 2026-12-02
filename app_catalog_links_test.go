package main

import (
	"strings"
	"testing"
)

func TestCatalogAccessHelp(t *testing.T) {
	if got := catalogAccessHelp("  Ask the platform team\n in #ops\t"); got != "Ask the platform team in #ops" {
		t.Fatalf("got %q", got)
	}
	if got := catalogAccessHelp(""); got != "" {
		t.Fatalf("empty = %q", got)
	}
	if got := catalogAccessHelp(strings.Repeat("a", 600)); len([]rune(got)) != 500 {
		t.Fatalf("len = %d", len([]rune(got)))
	}
}

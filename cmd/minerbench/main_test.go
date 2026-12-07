package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestBenchmarkTable(t *testing.T) {
	var out bytes.Buffer
	if err := run(&out, []string{"-seeds", "1", "-minutes", "0.05", "-tool", "eff5", "-fortune", "0"}); err != nil {
		t.Fatal(err)
	}
	table := out.String()
	for _, word := range []string{"ore/min", "diamonds/min", "blocks/diamond", "violations", "deaths", "avg plan ms",
		"max plan ms", "A planner", "B greedy", "C strip", "max expansions", "turn penalty", "3000", "20000"} {
		if !strings.Contains(table, word) {
			t.Fatalf("missing %q in benchmark table:\n%s", word, table)
		}
	}
}

func TestBenchmarkRejectsInvalidArguments(t *testing.T) {
	for _, args := range [][]string{{"-seeds", "0"}, {"-minutes", "NaN"}, {"-minutes", "-1"}, {"extra"},
		{"-tool", "wood"}, {"-fortune", "2"}, {"-suite", "unknown"}} {
		var out bytes.Buffer
		if err := run(&out, args); err == nil {
			t.Errorf("accepted args %v", args)
		}
	}
}

func TestBenchmarkSearchAndProfileSuites(t *testing.T) {
	for _, tt := range []struct {
		name    string
		rows    int
		markers []string
	}{
		{"search", 13, []string{"3000", "10000", "20000", "1.0", "1.5", "2.0", "3.0", "horizontal", "tight"}},
		{"profiles", 4, []string{"plain", "eff5", "fortune", "diamonds/min"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := run(&out, []string{"-suite", tt.name, "-seeds", "1", "-minutes", "0.05"}); err != nil {
				t.Fatal(err)
			}
			table := out.String()
			if got := strings.Count(strings.TrimSpace(table), "\n"); got != tt.rows {
				t.Fatalf("got %d benchmark rows, want %d:\n%s", got, tt.rows, table)
			}
			for _, marker := range tt.markers {
				if !strings.Contains(table, marker) {
					t.Errorf("missing %q in %s table", marker, tt.name)
				}
			}
		})
	}
}

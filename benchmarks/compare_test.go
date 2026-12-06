package benchmarks

import (
	"strings"
	"testing"
)

func timed(wallMS float64, rssKB int64) []Run {
	return []Run{{WallMS: wallMS, TreeRSSKB: rssKB}, {WallMS: wallMS, TreeRSSKB: rssKB}, {WallMS: wallMS + 1000, TreeRSSKB: rssKB}}
}

func TestCompareAppliesTheRegressionBudget(t *testing.T) {
	row := func(scenario string, wall float64, rss int64, outcome string) Result {
		return Result{Workload: "laravel", Variant: "no-scripts", Scenario: scenario, Runs: timed(wall, rss), Outcome: outcome}
	}
	base := []Result{
		row("slower by 11% and 6 ms", 50, 1000, ""),
		row("slower by 11% and 4 ms", 36, 1000, ""),
		row("slower by 9% and 50 ms", 550, 1000, ""),
		row("rss 11% higher", 100, 1000, ""),
		row("rss 9% higher", 100, 1000, ""),
		row("faster but other set", 100, 1000, "aaa"),
		row("missing in the candidate", 100, 1000, ""),
		{Workload: "symfony", Variant: "default", Scenario: "not run in both", NotRun: "reason"},
	}
	candidate := []Result{
		row("slower by 11% and 6 ms", 55.5, 1000, ""),
		row("slower by 11% and 4 ms", 40, 1000, ""),
		row("slower by 9% and 50 ms", 599.5, 1000, ""),
		row("rss 11% higher", 100, 1110, ""),
		row("rss 9% higher", 100, 1090, ""),
		row("faster but other set", 50, 1000, "bbb"),
		{Workload: "symfony", Variant: "default", Scenario: "not run in both", NotRun: "reason"},
	}
	want := map[string]bool{
		"slower by 11% and 6 ms":   false,
		"slower by 11% and 4 ms":   true,
		"slower by 9% and 50 ms":   true,
		"rss 11% higher":           false,
		"rss 9% higher":            true,
		"faster but other set":     false,
		"missing in the candidate": false,
		"not run in both":          true,
	}
	rows := Compare(base, candidate)
	if len(rows) != len(want) {
		t.Fatalf("got %d rows, want %d: %+v", len(rows), len(want), rows)
	}
	for _, r := range rows {
		if r.Pass != want[r.Scenario] {
			t.Errorf("%s: pass = %v (%s), want %v", r.Scenario, r.Pass, r.Reason, want[r.Scenario])
		}
		if !r.Pass && r.Reason == "" {
			t.Errorf("%s fails without a reason", r.Scenario)
		}
	}
	for _, r := range rows {
		if r.Scenario == "faster but other set" && !strings.Contains(r.Reason, "different outcome") {
			t.Errorf("digest mismatch reason = %q", r.Reason)
		}
	}
}

func TestCompareOutcomesIgnoresTimesAndFlagsDifferentSets(t *testing.T) {
	composer := []Result{
		{Workload: "laravel", Variant: "no-scripts", Scenario: "unlocked resolution", Runs: timed(900, 100), Outcome: "aaa (110 packages)"},
		{Workload: "laravel", Variant: "no-scripts", Scenario: "audit", Runs: timed(120, 50), Outcome: "exit 1, output 111"},
		{Workload: "laravel", Variant: "no-scripts", Scenario: "cold install", Runs: timed(1500, 100)},
		{Workload: "symfony", Variant: "no-scripts", Scenario: "unlocked resolution", Runs: timed(900, 100), Outcome: "ccc"},
	}
	pico := []Result{
		{Workload: "laravel", Variant: "no-scripts", Scenario: "unlocked resolution", Runs: timed(3000, 900), Outcome: "aaa (110 packages)"},
		{Workload: "laravel", Variant: "no-scripts", Scenario: "audit", Runs: timed(30, 20), Outcome: "exit 0, output 222"},
		{Workload: "laravel", Variant: "no-scripts", Scenario: "cold install", Runs: timed(600, 80)},
	}
	got := map[string]bool{}
	for _, row := range CompareOutcomes(composer, pico) {
		got[row.Workload+" "+row.Scenario] = row.Pass
	}
	want := map[string]bool{"laravel unlocked resolution": true, "laravel audit": false, "symfony unlocked resolution": false}
	if len(got) != len(want) {
		t.Fatalf("rows %v, want only rows with an outcome: %v", got, want)
	}
	for row, pass := range want {
		if got[row] != pass {
			t.Errorf("%s: pass = %v, want %v (times must not matter across tools)", row, got[row], pass)
		}
	}
}

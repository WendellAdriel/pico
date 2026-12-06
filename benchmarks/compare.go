package benchmarks

import (
	"fmt"
	"slices"
)

// The regression budget (Phase 15 kickoff decision 2): a candidate row fails when its median wall time is
// more than 10% and at least 5 ms worse than the baseline's, or its median tree RSS is more than 10% worse.
const (
	budgetRatio  = 1.10
	budgetWallMS = 5
)

// Comparison is one row of two reports, checked against the regression budget.
type Comparison struct {
	Workload, Variant, Scenario string
	BaseWallMS, WallMS          float64
	BaseRSSKB, RSSKB            float64
	BaseDiskKB, DiskKB          float64
	Pass                        bool
	Reason                      string
}

// Compare checks every baseline row against the candidate's row of the same workload, variant and scenario.
// A row only one side ran, or that produced a different outcome, fails whatever its times.
func Compare(base, candidate []Result) []Comparison {
	key := func(r Result) string { return r.Workload + "\x00" + r.Variant + "\x00" + r.Scenario }
	byKey := map[string]Result{}
	for _, r := range candidate {
		byKey[key(r)] = r
	}
	var rows []Comparison
	for _, b := range base {
		row := Comparison{Workload: b.Workload, Variant: b.Variant, Scenario: b.Scenario, Pass: true}
		c, ok := byKey[key(b)]
		switch {
		case !ok:
			row.Pass, row.Reason = false, "missing in the candidate"
		case b.NotRun != "" || c.NotRun != "":
			if (b.NotRun == "") != (c.NotRun == "") {
				row.Pass, row.Reason = false, "run by only one side"
			}
		case b.DiskBytes > 0 || c.DiskBytes > 0:
			row.BaseDiskKB, row.DiskKB = float64(b.DiskBytes)/1024, float64(c.DiskBytes)/1024
			if row.DiskKB > row.BaseDiskKB*budgetRatio {
				row.Pass, row.Reason = false, "disk use over the budget"
			}
		default:
			row.BaseWallMS, row.WallMS = MedianOf(b.Runs, runWallMS), MedianOf(c.Runs, runWallMS)
			row.BaseRSSKB, row.RSSKB = MedianOf(b.Runs, runTreeRSSKB), MedianOf(c.Runs, runTreeRSSKB)
			switch {
			case b.Outcome != c.Outcome:
				row.Pass, row.Reason = false, fmt.Sprintf("produced a different outcome (%s, was %s)", c.Outcome, b.Outcome)
			case row.WallMS > row.BaseWallMS*budgetRatio && row.WallMS-row.BaseWallMS >= budgetWallMS:
				row.Pass, row.Reason = false, "wall time over the budget"
			case row.RSSKB > row.BaseRSSKB*budgetRatio:
				row.Pass, row.Reason = false, "tree RSS over the budget"
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// CompareOutcomes checks only what the runs produced, for rows of two tools whose times are not comparable,
// such as Composer against Pico: every baseline row with an outcome must have the same outcome.
func CompareOutcomes(base, candidate []Result) []Comparison {
	key := func(r Result) string { return r.Workload + "\x00" + r.Variant + "\x00" + r.Scenario }
	byKey := map[string]Result{}
	for _, r := range candidate {
		byKey[key(r)] = r
	}
	var rows []Comparison
	for _, b := range base {
		if b.Outcome == "" {
			continue
		}
		row := Comparison{Workload: b.Workload, Variant: b.Variant, Scenario: b.Scenario, Pass: true}
		switch c, ok := byKey[key(b)]; {
		case !ok:
			row.Pass, row.Reason = false, "missing in the candidate"
		case c.Outcome != b.Outcome:
			row.Pass, row.Reason = false, fmt.Sprintf("produced a different outcome (%s, was %s)", c.Outcome, b.Outcome)
		}
		rows = append(rows, row)
	}
	return rows
}

func runWallMS(run Run) float64    { return run.WallMS }
func runTreeRSSKB(run Run) float64 { return float64(run.TreeRSSKB) }

// Sorted returns one value of every run, in ascending order.
func Sorted(runs []Run, value func(Run) float64) []float64 {
	values := make([]float64, len(runs))
	for i, run := range runs {
		values[i] = value(run)
	}
	slices.Sort(values)
	return values
}

// Median is the middle of sorted values, or the mean of the two middle ones.
func Median(sorted []float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

// MedianOf is the median of one value across runs.
func MedianOf(runs []Run, value func(Run) float64) float64 { return Median(Sorted(runs, value)) }

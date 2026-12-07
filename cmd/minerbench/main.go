package main

import (
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"text/tabwriter"
	"time"

	"mcproxy/internal/miner/sim"
)

func main() {
	if err := run(os.Stdout, os.Args[1:]); err != nil && err != flag.ErrHelp {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
}

func run(out io.Writer, args []string) error {
	config := sim.DefaultConfig()
	flags := flag.NewFlagSet("minerbench", flag.ContinueOnError)
	flags.SetOutput(out)
	seeds := flags.Int("seeds", 10, "number of seeded worlds (starting at seed 0)")
	minutes := flags.Float64("minutes", 20, "simulated minutes per strategy per seed")
	tool := flags.String("tool", string(config.Tool), "diamond pickaxe profile (plain or eff5)")
	fortune := flags.Int("fortune", config.Fortune, "fortune level (0 or 3)")
	suite := flags.String("suite", "strategies", "benchmark suite (strategies, search, or profiles)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *seeds <= 0 || !(*minutes*sim.TicksPerMinute >= 1) ||
		*minutes*sim.TicksPerMinute >= float64(math.MaxInt) {
		return fmt.Errorf("expected positive seeds and minutes covering at least one tick, with no positional arguments")
	}
	config.Tool, config.Fortune = sim.Tool(*tool), *fortune
	if !config.Valid() {
		return fmt.Errorf("expected -tool plain|eff5 and -fortune 0|3")
	}
	ticks := int(*minutes * sim.TicksPerMinute)
	if *seeds > math.MaxInt/ticks {
		return fmt.Errorf("total simulated ticks exceed the supported range")
	}
	table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	switch *suite {
	case "strategies":
		strategies(table, *seeds, ticks, config)
	case "search":
		search(table, *seeds, ticks, config)
	case "profiles":
		profiles(table, *seeds, ticks, config)
	default:
		return fmt.Errorf("expected -suite strategies|search|profiles")
	}
	return table.Flush()
}

const columns = "ore/min\tdiamonds/min\tblocks/diamond\tviolations\tdeaths\tavg plan ms\tmax plan ms"

func strategies(table io.Writer, seeds, ticks int, config sim.Config) {
	fmt.Fprintln(table, "strategy\t"+columns)
	var baseline sim.Result
	for _, strategy := range []struct {
		name string
		kind sim.Strategy
	}{{"A planner", sim.Planner}, {"B greedy", sim.Greedy}, {"C strip", sim.Strip}} {
		totals := benchmark(seeds, ticks, strategy.kind, config)
		if strategy.kind == sim.Planner {
			baseline = totals
		}
		writeRow(table, strategy.name, totals)
	}
	fmt.Fprintln(table, "\nPlanner sensitivity")
	fmt.Fprintln(table, "max expansions\tturn penalty\t"+columns)
	for _, budget := range [...]int{3000, 20000} {
		for _, penalty := range [...]int{0, 6} {
			trial := config
			trial.MaxExpansions, trial.TurnPenalty = budget, penalty
			totals := baseline
			if trial != config {
				totals = benchmark(seeds, ticks, sim.Planner, trial)
			}
			writeRow(table, fmt.Sprintf("%d\t%d", budget, penalty), totals)
		}
	}
}

func search(table io.Writer, seeds, ticks int, config sim.Config) {
	fmt.Fprintln(table, "heuristic\tmax expansions\tweight\t"+columns)
	baseline := config
	baseline.MaxExpansions, baseline.HeuristicWeight, baseline.HorizontalHeuristic = 3000, 1, true
	writeRow(table, "horizontal\t3000\t1.0", benchmark(seeds, ticks, sim.Planner, baseline))
	for _, budget := range [...]int{3000, 10000, 20000} {
		for _, weight := range [...]float64{1, 1.5, 2, 3} {
			trial := config
			trial.MaxExpansions, trial.HeuristicWeight = budget, weight
			writeRow(table, fmt.Sprintf("tight\t%d\t%.1f", budget, weight), benchmark(seeds, ticks, sim.Planner, trial))
		}
	}
}

func profiles(table io.Writer, seeds, ticks int, config sim.Config) {
	fmt.Fprintln(table, "tool\tfortune\t"+columns)
	for _, tool := range [...]sim.Tool{sim.Plain, sim.Eff5} {
		for _, fortune := range [...]int{0, 3} {
			trial := config
			trial.Tool, trial.Fortune = tool, fortune
			writeRow(table, fmt.Sprintf("%s\t%d", tool, fortune), benchmark(seeds, ticks, sim.Planner, trial))
		}
	}
}

func benchmark(seeds, ticks int, strategy sim.Strategy, config sim.Config) sim.Result {
	var totals sim.Result
	for seed := range seeds {
		t := sim.RunWithConfig(int64(seed), strategy, ticks, config)
		totals.Ticks += t.Ticks
		totals.OresMined += t.OresMined
		totals.Diamonds += t.Diamonds
		totals.BlocksMined += t.BlocksMined
		totals.Violations += t.Violations
		totals.Deaths += t.Deaths
		totals.Plans += t.Plans
		totals.PlannerTime += t.PlannerTime
		totals.MaxPlanTime = max(totals.MaxPlanTime, t.MaxPlanTime)
	}
	return totals
}

func writeRow(out io.Writer, label string, totals sim.Result) {
	minutes := float64(totals.Ticks) / sim.TicksPerMinute
	blocks := "—"
	if totals.Diamonds > 0 {
		blocks = fmt.Sprintf("%.2f", float64(totals.BlocksMined)/float64(totals.Diamonds))
	}
	avgMS := 0.0
	if totals.Plans > 0 {
		avgMS = float64(totals.PlannerTime) / float64(time.Millisecond) / float64(totals.Plans)
	}
	fmt.Fprintf(out, "%s\t%.2f\t%.2f\t%s\t%d\t%d\t%.2f\t%.2f\n", label,
		float64(totals.OresMined)/minutes, float64(totals.Diamonds)/minutes, blocks,
		totals.Violations, totals.Deaths, avgMS, float64(totals.MaxPlanTime)/float64(time.Millisecond))
}

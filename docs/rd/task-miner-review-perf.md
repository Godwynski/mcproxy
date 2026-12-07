# TASK (sol): adversarial review of the diamondminer module + lookup performance

## A. Review (fix what you confirm)
Read internal/hack/mod_diamondminer.go (written by another agent) against docs/rd/diamond-miner-design.md.
Hunt for real bugs, each confirmed with a failing test first, then fix:
- forward left held in any exit path (halt, panic, disable, death, dimension change, session close, plan fail);
- digging without SafeToDig re-check at execution time (world changed since planning), shell ores incl.;
- breaking the block under the player's feet; breaking while another module owns the slot/breaker;
- drops not collected (ore broken from a stance where the drop can't reach pickup range);
- data races (go test -race ./internal/hack/ -run DiamondMiner), stale plan results applied after
  replan/dimension change, goroutine leaks; unbounded maps (skip sets, blacklist) over long runs;
- watchdog false positives during long breaks (deepslate ore 17+ ticks; mining fatigue) and lag.
Note: the probe feature (`.miner probe`) is being added concurrently by another agent in the same file —
coordinate by keeping your edits minimal and localized; re-read the file right before each edit.
## B. Performance
`xray.ChunkCache.BlockAt` re-parses a sub-chunk payload on every uncached lookup under the cache mutex.
1. Add a Go benchmark measuring a 40k-expansion PlanToOres over a CachedGrid backed by a real ChunkCache
   populated from synthetic serialized sub-chunks (reuse helpers in internal/xray tests if present).
2. Implement a decoded-sub-chunk cache: `func (c *ChunkCache) SubChunkIDs(dim, sx, sy, sz int32) (*[4096]uint32, bool)`
   (decode once, LRU-bounded e.g. 512 entries, invalidated on new chunk data and on UpdateBlock edits
   applied on top) and make the miner's grid use it via a new World hook `BlockIDsSub` (wire in relay.go
   next to BlockIDAt) with the per-cell fallback kept.
3. Report before/after ns/op and allocs/op, and the max mutex hold time.
Files: internal/xray/*, internal/hack/mod_diamondminer*.go, internal/hack/world.go (hook field only),
internal/proxy/relay.go (wiring only), internal/miner/* (if needed). Keep all tests passing.
Done when go vet ./... (internal) and go test -race ./internal/hack/ ./internal/miner/... ./internal/xray/
./internal/proxy/ pass; 2 check-fix passes. Report bugs found (with test names) and the perf table.
End with `REVIEW PERF COMPLETE`. Do not build .exe files in the repo root.

## C. Search efficiency (sim showed MaxExpansions 3k→20k = 3.7× more ore/min, so search quality is the yield lever)
- Add `Options.HeuristicWeight float64` (weighted A*, default 1.0 = optimal). Benchmark weights 1.0/1.5/2.0/3.0
  at 3k, 10k, 20k expansions: ore/min, blocks/diamond, avg/max plan ms. Also try a tighter admissible
  heuristic: include min vertical cost (|dy| × WalkTicks, since each step changes Y by ≤1 → max(h,v)) and the
  minimum break cost of a solid goal cell. Pick the best default by ore/min with plan max ≤ 100 ms and set it
  in DefaultOptions (and in the module's planner options).
- Run minerbench 10 seeds × 20 sim-minutes (not 2) for the final table: plain vs eff5, fortune 0 vs 3.
Report the tables.

# DiamondMiner review and performance

## A. Confirmed regressions

| Finding | Regression tests |
|---|---|
| Route cancellation, restart, and failure could leave forward held. An asynchronous failure could dispatch another plan after reaching the halt limit. | `TestDiamondMinerReleasesForwardOnReplan`, `TestDiamondMinerAsyncFailureHaltsWithoutReplan` |
| A stale route could dig the current support or continue after the landing floor disappeared. The probe could dig after lava appeared or another module borrowed the slot. | `TestDiamondMinerRefusesSupportDig`, `TestDiamondMinerAbortsUnsafeBreakAndMove`, `TestDiamondMinerProbeRechecksBreakSafety` |
| Walkerless lookahead and stale shell targets could break ore beyond the current pickup stance. | `TestDiamondMinerWaitsForPickupStance` |
| Another module's synthetic break could share a packet with a miner break. Selecting another slot with the same pickaxe type could leave a break running with stale timing. | `TestDiamondMinerYieldsSyntheticBreak`, `TestDiamondMinerAbortsOnSameToolSlotChange` |
| A result could apply after the player moved. Canceling a request could start an overlapping worker, and blocked actuator calls could accumulate workers. | `TestDiamondMinerRejectsPlanAfterPlayerMoved`, `TestDiamondMinerSerializesPlannerAcrossCancellation`, `TestDiamondMinerCoalescesPendingWalkerCalls` |
| Target failures accumulated indefinitely, and the watchdog interrupted a long break that was progressing through delayed input packets. | `TestDiamondMinerBoundsAndExpiresFailedTargets`, `TestDiamondMinerWatchdogAllowsLongBreak` |

## B. Chunk lookups

The same serialized chunks and planner were used for both routes. Each operation reached the 40,000-expansion cap. The table shows medians from three five-iteration runs. Maximum mutex hold time was measured in a separate pass with the Windows high-resolution counter.

| Lookup | ns/op | Allocs/op | Max mutex hold |
|---|---:|---:|---:|
| Per-cell `BlockAt` | 287,952,400 | 43,628 | 82.8 µs |
| `SubChunkIDs` with 512-entry decoded LRU | 274,493,780 | 843 | 8.5 µs |

The miner memoizes each immutable sub-chunk snapshot for the duration of a plan. Missing snapshots and unrecognized IDs use the per-cell hook. Live execution checks current terrain.

`TestDiamondMinerPlannerReadsBulkBlocksWithFallback` verifies the planner integration. `TestSubChunkIDsNewInlinePayloadSupersedesRequestData`, `TestSubChunkIDsDoesNotRevealOldInlineDataAfterRequestEviction`, and `TestSubChunkIDsNeverExposeDiscardedEditsAsRawTerrain` cover stale terrain. Additional cache tests exercise serialized palettes, snapshot immutability, LRU, pruning, and concurrent edits.

## C. Search sensitivity

The selection sweep used 10 seeds × 2 simulated minutes with a plain diamond pickaxe and Fortune III. The tighter estimate takes the maximum of horizontal and vertical movement distances and adds the unavoidable break cost at a goal. Weight 1.0 uses the admissible estimate. Every row recorded zero violations and deaths.

| Expansions | Weight | Heuristic | Ore/min | Blocks/diamond | Avg plan ms | Max plan ms |
|---:|---:|---|---:|---:|---:|---:|
| 3,000 | 1.0 | Horizontal baseline | 2.40 | 7.38 | 4.66 | 20.54 |
| 3,000 | 1.0 | Tight | 3.85 | 5.38 | 4.93 | 22.47 |
| 3,000 | 1.5 | Tight | 5.10 | 4.45 | 4.59 | 22.20 |
| 3,000 | 2.0 | Tight | 5.20 | 4.35 | 4.64 | 22.59 |
| 3,000 | 3.0 | Tight | 7.30 | 3.39 | 4.32 | 21.57 |
| 10,000 | 1.0 | Tight | 7.65 | 3.29 | 15.34 | 64.96 |
| 10,000 | 1.5 | Tight | 8.65 | 2.63 | 11.17 | 65.67 |
| 10,000 | 2.0 | Tight | 8.60 | 2.60 | 8.74 | 65.16 |
| 10,000 | 3.0 | Tight | 8.65 | 2.68 | 5.59 | 48.10 |
| 20,000 | 1.0 | Tight | 9.10 | 2.50 | 17.08 | 121.23 |
| **20,000** | **1.5** | **Tight, selected** | **9.00** | **2.46** | **10.96** | **78.78** |
| 20,000 | 2.0 | Tight | 8.75 | 2.52 | 8.26 | 69.26 |
| 20,000 | 3.0 | Tight | 8.65 | 2.68 | 5.70 | 46.91 |

The selected setting had the highest ore rate among rows with a measured maximum at or below 100 ms. The live module uses this setting through `DefaultOptions`.

### Twenty-minute Planner profiles

Each profile used the same 10 seeds × 20 simulated minutes at the selected setting. The longer runs recorded plan times above 100 ms in all four profiles.

| Tool | Fortune | Ore/min | Diamonds/min | Blocks/diamond | Violations | Deaths | Avg plan ms | Max plan ms |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| Plain | 0 | 6.89 | 6.89 | 6.88 | 0 | 0 | 25.94 | 338.61 |
| Plain | 3 | 6.89 | 15.46 | 3.07 | 0 | 0 | 26.27 | 337.06 |
| Efficiency V | 0 | 15.35 | 15.35 | 7.98 | 0 | 0 | 8.70 | 146.72 |
| Efficiency V | 3 | 15.35 | 34.09 | 3.59 | 0 | 0 | 8.68 | 188.49 |

## Reproduction

- `go test ./internal/xray/ -run '^$' -bench BenchmarkPlanToOresChunkCache40k -benchtime 5x -count 3`
- `go run ./cmd/minerbench -suite search -seeds 10 -minutes 2`
- `go run ./cmd/minerbench -suite profiles -seeds 10 -minutes 20`

## Verification

`go vet ./...` passed. The changed packages and minerbench recorded 560 passing test and subtest results with zero failures. The full suite recorded 837 passes and three failures. Windows denied permissions in `TestTokenSourceUsesCache` and `TestTokenCacheWindowsPermissions`, and the interactive F24 hook timed out in `TestRunHookFiresBoundKey`.

The race build stopped before running tests because this Windows environment lacks the C compiler required by cgo. The pickup regressions verify the mining stance in the test world. Live Bedrock pickup distance remains to be verified.

# Draining an ocean monument, fast

Status: plan, 2026-12-26. Nothing is built. Numbers marked **measured** come from a local 1.26.70 server today, set up with console commands; times are estimates.

## The job

- A monument is 58 x 58 (**measured**), water from about y39 to y62, about 66,000 water blocks in one sampled monument (83,528 **measured** in a 64 x 64 area around it).
- That one held 88 wet sponges (**measured**). Each of the three elder guardians adds one. Other monuments can have fewer or none.

## What decides the speed

| Fact, all measured | What it means |
|---|---|
| One sponge takes 64 water blocks | At least about 1,030 uses for the whole monument |
| A straight side and a flat top do not refill; corners with two water sources beside them do | Work from the top down and along straight edges |
| Sponges in open water keep 36 of 64 at best (one round, every 5 blocks), 21 over many simple rounds | 1,850 to 3,200 uses |
| In lanes 4 or 5 wide, walled on both sides, they keep 64 or 62 | About 900 to 1,050 uses. Lanes 7 wide failed |
| A wet sponge put down in the Nether is dry at once | No furnaces needed if a portal is near |

Not measured: lanes over the uneven roof and through the rooms, where walls dropped from above cannot reach.

## Ways to do it

| | Way | Actions | Good when |
|---|---|---|---|
| **A** | Outer sand wall, then sand lanes 5 wide, sponges in each lane | about 5,700 sand outside, 10,000 for the lanes (the sand of one lane is used again), 900 or more sponge uses | **Pick**, with under about 300 sponges |
| **B** | Outer wall, then sponges only, placed by a planner that works out what refills and plugs those cells | 5,700 sand, 1,850 sponge uses or more | You own several hundred sponges |
| **C** | Outer wall, then put a block into every water cell and break it again | about 130,000 | No sponges at all, and for leftovers |
| **D** | Drain only a part, such as one wing or the rooms | a fraction | You want the loot or one room |

Sand sinks from the surface and stacks up from the sea floor, so nobody has to dive, and the top of the finished wall is the path to walk on.

## Suggested feature: Drain (Jobs)

Half automatic. The proxy does the repeated clicks; the player fights, walks and decides.

1. **Survey.** Finds the monument from its prismarine, shows its box, counts the water, lists the sand and sponges needed and an estimate. Tells which way fits the stock.
2. **Sand walls.** Drops the outer wall while you walk along it, then one lane wall at a time. Shows gaps in red.
3. **Sponge rounds.** In reach of the player: puts sponges at the planned places from the top down, waits for the water to go, breaks the wet ones, says when to move on.
4. **Drying.** Fills and empties a row of furnaces, or empties the wet ones onto the floor in the Nether and picks them up, once you walked through the portal.
5. **Leaks.** Marks water that would come back and plugs it with a block from the hotbar.
6. **Take the lanes down.** Digs the used wall while the next lane drains and uses the sand again.

It can use AutoBuild's fast placing, the water rules in `mcstructure/fluid.go` and `mod_autobuilder_drain.go`, the furnace code, the Organizer for refilling the hotbar, and the ghost blocks for the walls.

## Order of play

1. Kill the three elder guardians first. Their Mining Fatigue makes breaking very slow; placing is not affected.
2. Collect the wet sponges.
3. Outer wall, lanes, sponge rounds.
4. Take the lanes down, keep the outer wall.

Bring: about 8,000 sand or gravel (5 shulker boxes), an Efficiency V shovel and hoe, water breathing and night vision, a bed or portal near by, 20 to 30 furnaces with fuel if there is no portal.

## Time, estimated

With 90 sponges, at a careful 20 sand and 5 sponges a second: walls 13 minutes, digging lanes 9, sponges 6, drying 5 to 10. **About 35 to 45 minutes** after the guardians are dead. The real speed on a Realm is not known and may be much lower.

## Build order

0. Tests on the local server with a test player: sand dropped from the wall top, sponge rounds in a real monument with its rooms, placing and breaking speed. **If lanes fail over the roof, way B becomes the pick.**
1. Survey and sand walls.
2. Sponge rounds with leaks.
3. Drying and digging the lanes.
4. Only if it is still slow: walking by itself.

## Risks

- A gap in the outer wall refills everything beside it. The survey checks the wall before the first sponge.
- Guardians keep spawning in water inside the monument until it is dry.
- Items float away or despawn after 5 minutes: collect after each round.
- On a Realm: ask the owner first, and start with one lane.

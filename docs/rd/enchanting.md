# Choosing enchants at the table (2026-12-24)

Measured on the local BDS 1.26.71 only, with `cmd/probebench -offline -only enchant`. Never run on the Realm.

**Result:** the table is not random once you know the player's enchant seed, and the server sends that seed at login (`StartGame.EnchantmentSeed`). Every offer for every item and shelf count can be worked out before touching a table. The server also sends the full enchant list of all three offers (`PlayerEnchantOptions`), where the game shows one hint.

Proof: from the login seed alone, Fortune III + Efficiency IV + Unbreaking III was planned at 13 shelves, and Silk Touch + Efficiency IV + Unbreaking III at 15 for another player. Both were taken and read back from the saved player after a rejoin.

## What moves the offers

| Lever | Effect |
|---|---|
| Spend any enchant, on any item | New seed: every offer changes. The cheapest is 1 level + 1 lapis. This is the reroll. |
| Bookshelf count 0-15 | Different offers from the same seed, but at the top end it adds little (table below). |
| Item | Same seed, different enchantability and enchant list. Diamond, gold and netherite can differ. |
| Put the item back in, relog | Nothing changes. The seed is saved with the player. |
| `PlayerAction` SetEnchantmentSeed | Ignored by the server. |
| Spend one item's offer on another item | Refused (status 37, FailedToEnchant). |

The seed after an enchant is not known until the next login; the new offers are visible at the table at once.

## Odds per seed

1500 simulated seeds, any of the three offers, diamond gear. Rerolls needed on average are about 1/odds - 1.

| Target | 15 shelves | best of 0-15 shelves |
|---|---|---|
| Pickaxe Fortune III + Efficiency IV + Unbreaking III | 15.6% | 16.5% |
| Pickaxe Silk Touch + Efficiency IV + Unbreaking III | 9.5% | 10.3% |
| Pickaxe Fortune III, any extras | 22.8% | 24.1% |
| Sword Looting III | 11.4% | 12.1% |
| Sword Sharpness IV + Looting III | 3.9% | 4.1% |
| Chestplate Protection IV + Unbreaking III | 8.9% | 9.6% |
| Bow Infinity + Power IV | 10.0% | 11.1% |

## The algorithm

One MT19937 generator seeded with the seed; `n(k)` = next output mod k, `f()` = next output / 2^32. It is never reseeded between offers.

1. `base = 1 + n(8) + shelves/2 + n(shelves+1)`. Costs: `max(1, base/3)`, `base*2/3 + 1`, `max(base, 2*shelves)`.
2. For each offer in order, with `q = enchantability/4 + 1`:
   1. `e = cost + 1 + n(q) + n(q)`, then `e = max(1, int(e * (0.85 + 0.3*f()) + 0.5))`.
   2. Candidates: the item's enchants in id order, each at the highest level whose minimum is <= e (no maximum check). Pick one by weight with `n(total)`.
   3. While `n(50) <= e`: remove the last pick from the candidates, stop if none are left, pick again, keep it only if it is compatible with the ones already chosen, then `e = e*4/5 + 1`.
   4. The offer's name: `3 + n(2)` words, one draw each. Skipping these breaks offers 2 and 3.

Divisions are integer. Weights and minimum costs are the wiki's, except Breach weight 2, Lunge (id 41) weight 5 and minimum 5 + 8 per level, mace enchantability about 10. No treasure enchants.

| Gear | Offers matched |
|---|---|
| Pickaxe, sword, chestplate, boots, bow (5 seeds) | 540/540 |
| Helmet, leggings, axe, shovel, hoe, crossbow, fishing rod, spear, leather, turtle, netherite, copper, wooden (4 seeds) | 48/48 each |
| Mace | 48/48, after fitting its numbers to the same data |
| Trident | 42/48, table not solved |
| Book | not solved; read its offers at the table |

## Re-running

`WHO=21` joins as a saved player (keeps its seed), `ENCHTABLE=1` dumps offers per shelf count, `ENCHKIT=item,item` changes the items, `ENCHTAKE="13 0 2"` takes offer 3 on item 0 at 13 shelves. BDS needs `online-mode=false`; wait for "Server started" in `bds/console.log`.

With `-proxy` the seed reads 0: gophertunnel's `GameData` drops `EnchantmentSeed`, so a proxy feature must read it from the raw upstream `StartGame`.

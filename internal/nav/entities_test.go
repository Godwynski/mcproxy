package nav

import (
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestHostileClassification(t *testing.T) {
	hostiles := []string{
		"minecraft:zombie", "zombie", "minecraft:skeleton", "minecraft:creeper",
		"minecraft:spider", "minecraft:cave_spider", "minecraft:enderman",
		"minecraft:witch", "minecraft:blaze", "minecraft:ghast",
		"minecraft:wither_skeleton", "minecraft:hoglin", "minecraft:piglin_brute",
		"minecraft:warden", "minecraft:phantom", "minecraft:drowned",
		"minecraft:husk", "minecraft:stray", "minecraft:pillager",
		"minecraft:vindicator", "minecraft:evocation_illager", "minecraft:ravager",
		"minecraft:slime", "minecraft:magma_cube", "minecraft:silverfish",
		"minecraft:endermite", "minecraft:guardian", "minecraft:elder_guardian",
		"minecraft:shulker", "minecraft:breeze", "minecraft:bogged",
	}
	for _, et := range hostiles {
		if !IsHostileEntityType(et) {
			t.Errorf("IsHostileEntityType(%q) = false, want true", et)
		}
	}

	nonHostiles := []string{
		"minecraft:cow", "minecraft:pig", "minecraft:villager_v2",
		"minecraft:iron_golem", "minecraft:wolf", "minecraft:armor_stand",
		"minecraft:xp_orb", "minecraft:item", "",
	}
	for _, et := range nonHostiles {
		if IsHostileEntityType(et) {
			t.Errorf("IsHostileEntityType(%q) = true, want false", et)
		}
	}
}

func TestEntityIndexLifecycleMoveRemoveAndDimensionClear(t *testing.T) {
	idx := NewEntityIndex(64)
	now := time.Date(2026, 11, 21, 16, 0, 0, 0, time.UTC)

	// Add hostile zombie, passive cow, hostile creeper, and a dropped item.
	idx.ObserveServerPacket(&packet.AddActor{
		EntityUniqueID:  101,
		EntityRuntimeID: 1001,
		EntityType:      "minecraft:zombie",
		Position:        mgl32.Vec3{10, 64, 0},
	}, now)
	idx.ObserveServerPacket(&packet.AddActor{
		EntityUniqueID:  102,
		EntityRuntimeID: 1002,
		EntityType:      "minecraft:cow",
		Position:        mgl32.Vec3{2, 64, 0},
	}, now)
	idx.ObserveServerPacket(&packet.AddActor{
		EntityUniqueID:  103,
		EntityRuntimeID: 1003,
		EntityType:      "minecraft:creeper",
		Position:        mgl32.Vec3{50, 64, 0},
	}, now)
	idx.ObserveServerPacket(&packet.AddItemActor{
		EntityUniqueID:  201,
		EntityRuntimeID: 2001,
		Position:        mgl32.Vec3{0, 64, -5},
		Item: protocol.ItemInstance{
			Stack: protocol.ItemStack{
				ItemType: protocol.ItemType{NetworkID: 311},
				Count:    4,
			},
		},
	}, now)

	if idx.Len() != 4 {
		t.Fatalf("Len() = %d, want 4", idx.Len())
	}

	// Within radius 20 of origin: only zombie (10m) is hostile; cow is passive, creeper is 50m away.
	count, nearest := idx.NearbyHostiles(0, 64, 0, 20)
	if count != 1 || nearest == nil || nearest.Type != "minecraft:zombie" || !almostEqual(nearest.Distance, 10, 0.01) {
		t.Fatalf("NearbyHostiles(r=20) = (%d, %+v), want (1, zombie@10m)", count, nearest)
	}

	// MoveActorDelta moves creeper to (3, 64, 4) -> distance 5m (closer than zombie!).
	idx.ObserveServerPacket(&packet.MoveActorDelta{
		EntityRuntimeID: 1003,
		PositionX:       protocol.Option[float32](3),
		PositionZ:       protocol.Option[float32](4),
	}, now.Add(time.Second))

	count, nearest = idx.NearbyHostiles(0, 64, 0, 20)
	if count != 2 || nearest == nil || nearest.Type != "minecraft:creeper" || !almostEqual(nearest.Distance, 5, 0.01) {
		t.Fatalf("after MoveActorDelta, NearbyHostiles = (%d, %+v), want (2, creeper@5m)", count, nearest)
	}

	// MoveActorAbsolute moves zombie out of range.
	idx.ObserveServerPacket(&packet.MoveActorAbsolute{
		EntityRuntimeID: 1001,
		Position:        mgl32.Vec3{100, 64, 0},
	}, now.Add(2*time.Second))

	count, nearest = idx.NearbyHostiles(0, 64, 0, 20)
	if count != 1 || nearest == nil || nearest.Type != "minecraft:creeper" {
		t.Fatalf("after MoveActorAbsolute, NearbyHostiles = (%d, %+v), want (1, creeper)", count, nearest)
	}

	// Dropped item query finds the item at 5m.
	itemCount, nearestItem := idx.NearbyItems(0, 64, 0, 10)
	if itemCount != 1 || nearestItem == nil || nearestItem.ItemID != 311 || nearestItem.ItemCount != 4 || !almostEqual(nearestItem.Distance, 5, 0.01) {
		t.Fatalf("NearbyItems = (%d, %+v), want (1, item 311 x4 @ 5m)", itemCount, nearestItem)
	}

	// RemoveActor removes creeper by EntityUniqueID.
	idx.ObserveServerPacket(&packet.RemoveActor{EntityUniqueID: 103}, now.Add(3*time.Second))
	count, nearest = idx.NearbyHostiles(0, 64, 0, 20)
	if count != 0 || nearest != nil {
		t.Fatalf("removed entity still returned by NearbyHostiles: (%d, %+v)", count, nearest)
	}

	// Moving a removed entity must NOT resurrect it.
	idx.ObserveServerPacket(&packet.MoveActorAbsolute{
		EntityRuntimeID: 1003,
		Position:        mgl32.Vec3{1, 64, 1},
	}, now.Add(4*time.Second))
	if count, _ := idx.NearbyHostiles(0, 64, 0, 20); count != 0 {
		t.Fatalf("removed entity resurrected by MoveActorAbsolute")
	}

	// ChangeDimension clears all tracked entities.
	idx.ObserveServerPacket(&packet.ChangeDimension{Dimension: DimensionNether}, now.Add(5*time.Second))
	if idx.Len() != 0 {
		t.Fatalf("Len() after ChangeDimension = %d, want 0", idx.Len())
	}
}

func TestEntityIndexBusyFixtureBoundAndTiming(t *testing.T) {
	const maxEntries = 512
	const totalActors = 1500
	idx := NewEntityIndex(maxEntries)
	base := time.Date(2026, 11, 21, 17, 0, 0, 0, time.UTC)

	startIngest := time.Now()
	for i := 1; i <= totalActors; i++ {
		uid := int64(i)
		rid := uint64(10000 + i)
		ts := base.Add(time.Duration(i) * time.Millisecond)

		switch i % 3 {
		case 0:
			idx.ObserveServerPacket(&packet.AddActor{
				EntityUniqueID:  uid,
				EntityRuntimeID: rid,
				EntityType:      "minecraft:zombie",
				Position:        mgl32.Vec3{float32(i % 60), 64, float32((i * 7) % 60)},
			}, ts)
		case 1:
			idx.ObserveServerPacket(&packet.AddItemActor{
				EntityUniqueID:  uid,
				EntityRuntimeID: rid,
				Position:        mgl32.Vec3{float32(i % 40), 64, float32((i * 5) % 40)},
				Item: protocol.ItemInstance{
					Stack: protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 4}, Count: 1},
				},
			}, ts)
		default:
			idx.ObserveServerPacket(&packet.AddActor{
				EntityUniqueID:  uid,
				EntityRuntimeID: rid,
				EntityType:      "minecraft:sheep",
				Position:        mgl32.Vec3{float32(i % 80), 64, float32((i * 3) % 80)},
			}, ts)
		}

		// Interleave moves and removals to exercise churn.
		if i > 10 && i%4 == 0 {
			idx.ObserveServerPacket(&packet.MoveActorDelta{
				EntityRuntimeID: rid - 2,
				PositionX:       protocol.Option[float32](float32(i % 30)),
			}, ts)
		}
		if i > 200 && i%5 == 0 {
			idx.ObserveServerPacket(&packet.RemoveActor{
				EntityUniqueID: uid - 200,
			}, ts)
		}

		if idx.Len() > maxEntries {
			t.Fatalf("memory bound violated at step %d: Len()=%d > maxEntries=%d", i, idx.Len(), maxEntries)
		}
	}
	ingestElapsed := time.Since(startIngest)

	if idx.Len() > maxEntries || idx.Len() == 0 {
		t.Fatalf("unexpected final Len()=%d (max=%d)", idx.Len(), maxEntries)
	}

	// Verify removed entity IDs are genuinely absent.
	for i := 1; i <= totalActors-200; i++ {
		if (i+200)%5 == 0 {
			rid := uint64(10000 + i)
			if _, ok := idx.Get(rid); ok {
				t.Fatalf("removed entity runtimeID=%d still present in index", rid)
			}
		}
	}

	// Measure 1,000 queries on the full bounded index.
	const queryRuns = 1000
	startQuery := time.Now()
	var lastHostiles, lastItems int
	for q := 0; q < queryRuns; q++ {
		hCount, _ := idx.NearbyHostiles(15, 64, 15, 48)
		iCount, _ := idx.NearbyItems(15, 64, 15, 48)
		lastHostiles = hCount
		lastItems = iCount
	}
	queryElapsed := time.Since(startQuery)
	avgQuery := queryElapsed / queryRuns

	// Each query over <=512 entities should easily complete well under 1ms.
	if avgQuery > time.Millisecond {
		t.Fatalf("query too slow: avg=%v over %d runs", avgQuery, queryRuns)
	}

	t.Logf("busy fixture: totalActors=%d maxEntries=%d finalLen=%d ingest=%v avgQuery=%v (hostiles=%d items=%d)",
		totalActors, maxEntries, idx.Len(), ingestElapsed, avgQuery, lastHostiles, lastItems)
}

func TestEntityIndexLRUPromotionAndEdgeRadii(t *testing.T) {
	idx := NewEntityIndex(2)
	now := time.Now()

	idx.ObserveServerPacket(&packet.AddActor{
		EntityUniqueID: 1, EntityRuntimeID: 1, EntityType: "minecraft:zombie", Position: mgl32.Vec3{0, 64, 0},
	}, now)
	idx.ObserveServerPacket(&packet.AddActor{
		EntityUniqueID: 2, EntityRuntimeID: 2, EntityType: "minecraft:skeleton", Position: mgl32.Vec3{5, 64, 0},
	}, now)

	// Touch entity 1 so entity 2 becomes the LRU eviction candidate.
	idx.ObserveServerPacket(&packet.MoveActorAbsolute{
		EntityRuntimeID: 1, Position: mgl32.Vec3{1, 64, 0},
	}, now.Add(time.Second))

	// Adding entity 3 must evict entity 2, keeping entities 1 and 3.
	idx.ObserveServerPacket(&packet.AddActor{
		EntityUniqueID: 3, EntityRuntimeID: 3, EntityType: "minecraft:creeper", Position: mgl32.Vec3{2, 64, 0},
	}, now.Add(2*time.Second))

	if idx.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", idx.Len())
	}
	if _, ok := idx.Get(2); ok {
		t.Fatalf("expected LRU entity 2 to be evicted")
	}
	if _, ok := idx.Get(1); !ok {
		t.Fatalf("expected recently moved entity 1 to remain")
	}

	// Negative radius returns 0/nil; zero radius matches exact position only.
	if c, n := idx.NearbyHostiles(1, 64, 0, -5); c != 0 || n != nil {
		t.Fatalf("negative radius returned (%d, %+v), want (0, nil)", c, n)
	}
	if c, n := idx.NearbyHostiles(1, 64, 0, 0); c != 1 || n == nil || n.RuntimeID != 1 {
		t.Fatalf("zero radius at exact entity coords returned (%d, %+v), want (1, entity 1)", c, n)
	}
}

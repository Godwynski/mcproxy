// Package organize decides where items belong: inside one inventory or chest, and across a whole
// storage room with shulker boxes. It is pure: it reads snapshots and answers with moves, and never
// talks to the game. Every answer keeps the exact number of every item.
package organize

// Item is the content of one slot. Count 0 is an empty slot.
type Item struct {
	Key   string // slots with the same Key stack together (name, variant and data)
	Name  string // "minecraft:oak_log"
	Count int
	Max   int  // stack size
	Fixed bool // must stay where it is: locked by the player, or not known well enough to move
	// Inside is what a shulker box in this slot holds, by item name; nil for other items or when unknown.
	Inside map[string]int
}

// Rule is what the player wants a container to hold.
type Rule struct {
	// Mode: "auto" (the planner decides), "only" (just Want), "overflow" (what fits nowhere else),
	// "take" (empty it, like an unloading chest), "ignore" (never touch it).
	Mode string   `json:"mode"`
	Want []string `json:"want,omitempty"` // item names, or "@" and a category id such as "@ores"
}

// Container is a snapshot of one container.
type Container struct {
	ID    string
	Kind  string // "chest", "barrel", "shulker", "ender", "inventory"
	Pos   [3]int32
	Slots []Item
	Rule  Rule
}

// Ref names a slot.
type Ref struct {
	Container string
	Slot      int
}

// Move takes Count items from one slot to another. With Swap the two whole stacks trade places.
type Move struct {
	From, To Ref
	Count    int
	Swap     bool
}

package hack

import (
	"slices"
	"sort"
	"strings"

	"mcproxy/internal/mcstructure"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type builderRecipe struct {
	id         uint32
	output     protocol.ItemStack
	name       string
	needsTable bool
	inputs     []protocol.ItemDescriptorCount
}

type builderCraftPlan struct {
	recipe builderRecipe
	slots  map[int]byte
	inputs []protocol.ItemDescriptorCount
	uses   []builderRecipeUse
}

type builderRecipeUse struct {
	slot  int
	count byte
}

func (b *AutoBuilder) observeServerPacket(w *World, pk packet.Packet) {
	data, ok := pk.(*packet.CraftingData)
	if !ok {
		return
	}
	if b.craftRecipes == nil || data.ClearRecipes {
		b.craftRecipes = make(map[string][]builderRecipe)
		b.craftRejected = make(map[uint32]bool)
	}
	add := func(id uint32, station string, table bool, inputs []protocol.ItemDescriptorCount, outputs []protocol.ItemStack) {
		if id == 0 || strings.TrimPrefix(station, "minecraft:") != "crafting_table" ||
			len(inputs) == 0 || len(inputs) > 9 || len(outputs) != 1 {
			return
		}
		output := outputs[0]
		name := w.ItemNames[output.NetworkID]
		if !strings.HasPrefix(name, "minecraft:") || output.Count == 0 || output.Count > 64 ||
			isProtectedHotbarItem(name) || len(output.NBTData) > 0 || len(b.craftRecipes[name]) >= 16 {
			return
		}
		valid, hasIngredient := true, false
		for _, input := range inputs {
			switch descriptor := input.Descriptor.(type) {
			case *protocol.DefaultItemDescriptor:
				hasIngredient = true
				if !strings.HasPrefix(descriptor.Name, "minecraft:") || input.Count < 1 || input.Count > 64 ||
					isProtectedHotbarItem(descriptor.Name) {
					valid = false
				}
			case *protocol.InvalidItemDescriptor, nil:
				valid = valid && input.Count == 0
			case *protocol.ItemTagItemDescriptor:
				hasIngredient = true
				valid = valid && descriptor.Tag == "minecraft:planks" && input.Count > 0 && input.Count <= 64
			default:
				valid = false
			}
		}
		if valid && hasIngredient {
			b.craftRecipes[name] = append(b.craftRecipes[name], builderRecipe{
				id: id, name: name, output: output, needsTable: table, inputs: inputs,
			})
		}
	}
	for _, recipe := range data.ShapedRecipes {
		if recipe.Width > 0 && recipe.Height > 0 && recipe.Width <= 3 && recipe.Height <= 3 &&
			int(recipe.Width*recipe.Height) == len(recipe.Input) {
			add(recipe.RecipeNetworkID, recipe.Block, recipe.Width > 2 || recipe.Height > 2, recipe.Input, recipe.Output)
		}
	}
	for _, recipe := range data.ShapelessRecipes {
		add(recipe.RecipeNetworkID, recipe.Block, len(recipe.Input) > 4, recipe.Input, recipe.Output)
	}
	for name := range b.craftRecipes {
		candidates := b.craftRecipes[name]
		sort.SliceStable(candidates, func(i, j int) bool {
			if candidates[i].needsTable != candidates[j].needsTable {
				return !candidates[i].needsTable
			}
			return candidates[i].id < candidates[j].id
		})
	}
}

func (b *AutoBuilder) craftPlan(w *World, atTable bool) (builderCraftPlan, bool) {
	if !b.job.Config.usesCrafting() || builderFreeSlot(w) < 0 || len(b.craftRecipes) == 0 {
		return builderCraftPlan{}, false
	}
	materials := b.computeMaterialSummaries(w)
	reserve := make(map[string]int, len(materials))
	for _, material := range materials {
		reserve[material.ItemName] = material.Needed
	}
	seen := make(map[string]bool)
	var search func(string, int) (builderCraftPlan, bool)
	search = func(name string, depth int) (builderCraftPlan, bool) {
		if depth > 2 || seen[name] || len(seen) >= 24 {
			return builderCraftPlan{}, false
		}
		seen[name] = true
		for _, recipe := range b.craftRecipes[name] {
			if b.craftRejected[recipe.id] || (recipe.needsTable && !atTable && b.job.Config.Workbench == nil) {
				continue
			}
			plan, deficit := builderRecipeInputs(w, recipe, reserve)
			if deficit == "" {
				return plan, true
			}
			if next, ok := search(deficit, depth+1); ok {
				return next, true
			}
		}
		return builderCraftPlan{}, false
	}
	for _, material := range materials {
		if material.Missing > 0 {
			if next, ok := search(material.ItemName, 0); ok {
				return next, true
			}
		}
	}
	return builderCraftPlan{}, false
}

func builderRecipeInputs(w *World, recipe builderRecipe, reserve map[string]int) (builderCraftPlan, string) {
	consumed := make(map[string]int)
	plan := builderCraftPlan{recipe: recipe, slots: make(map[int]byte), inputs: make([]protocol.ItemDescriptorCount, 0, len(recipe.inputs))}
	for _, input := range recipe.inputs {
		descriptor, named := input.Descriptor.(*protocol.DefaultItemDescriptor)
		if tagged, ok := input.Descriptor.(*protocol.ItemTagItemDescriptor); ok {
			descriptor = builderPlankIngredient(w, tagged.Tag, int(input.Count), &plan, reserve, consumed)
			if descriptor == nil {
				return builderCraftPlan{}, "minecraft:oak_planks"
			}
			input.Descriptor = descriptor
		} else if !named {
			plan.inputs = append(plan.inputs, input)
			continue
		}
		if builderItemCount(w, descriptor.Name)-reserve[descriptor.Name]-consumed[descriptor.Name] < int(input.Count) {
			return builderCraftPlan{}, descriptor.Name
		}
		remaining := int(input.Count)
		for slot, stack := range w.Inventory[:min(36, len(w.Inventory))] {
			if !builderIngredientMatches(w, stack, descriptor) {
				continue
			}
			count := min(remaining, int(stack.Stack.Count)-int(plan.slots[slot]))
			if count > 0 {
				plan.slots[slot] += byte(count)
				plan.uses = append(plan.uses, builderRecipeUse{slot, byte(count)})
				remaining -= count
			}
			if remaining == 0 {
				break
			}
		}
		if remaining != 0 {
			return builderCraftPlan{}, descriptor.Name
		}
		plan.inputs = append(plan.inputs, input)
		consumed[descriptor.Name] += int(input.Count)
	}
	return plan, ""
}

func builderIngredientMatches(w *World, stack protocol.ItemInstance, desc *protocol.DefaultItemDescriptor) bool {
	return w.ItemName(stack) == desc.Name && stack.StackNetworkID > 0 && len(stack.Stack.NBTData) == 0 &&
		(desc.MetadataValue == 32767 || uint32(desc.MetadataValue) == stack.Stack.MetadataValue)
}

func builderPlankIngredient(w *World, tag string, count int, plan *builderCraftPlan, reserve, consumed map[string]int) *protocol.DefaultItemDescriptor {
	if tag != "minecraft:planks" {
		return nil
	}
	for _, stack := range w.Inventory[:min(36, len(w.Inventory))] {
		name := w.ItemName(stack)
		if !strings.HasPrefix(name, "minecraft:") || !strings.HasSuffix(name, "_planks") ||
			builderItemCount(w, name)-reserve[name]-consumed[name] < count {
			continue
		}
		candidate := &protocol.DefaultItemDescriptor{Name: name, MetadataValue: int32(stack.Stack.MetadataValue)}
		available := 0
		for slot, stack := range w.Inventory[:min(36, len(w.Inventory))] {
			if builderIngredientMatches(w, stack, candidate) {
				available += int(stack.Stack.Count) - int(plan.slots[slot])
			}
		}
		if available >= count {
			return candidate
		}
	}
	return nil
}

func (b *AutoBuilder) tryCraft(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	if b.job == nil || !b.job.Config.usesCrafting() || b.pendingInv != nil || w.Container != nil || w.Inv.state != 0 || w.Inv.userOpening {
		return false
	}
	plan, ok := b.craftPlan(w, false)
	if !ok {
		return false
	}
	if !plan.recipe.needsTable {
		return b.sendCraft(ctx, w, plan, false)
	}
	pos := *b.job.Config.Workbench
	if b.tick < b.storage.failed[pos] {
		return false
	}
	loaded, _, name := b.blockInfoAt(w, pos)
	if !loaded || name != "minecraft:crafting_table" {
		return false
	}
	face, reachable := b.interactionFace(w, p.Position, pos)
	if !reachable {
		return b.planMovement(w, p.Position, []mcstructure.Pos{pos}, walkTouch)
	}
	if b.requestSupplyWindow(w, p, face, protocol.ContainerTypeWorkbench) {
		b.activity = "Opening the designated crafting table"
		return true
	}
	return false
}

func (b *AutoBuilder) serviceWorkbench(ctx Ctx, w *World) {
	plan, ok := b.craftPlan(w, true)
	if !ok || !b.sendCraft(ctx, w, plan, true) {
		b.closeBuilderStorage(ctx, w)
	}
}

func (b *AutoBuilder) sendCraft(ctx Ctx, w *World, plan builderCraftPlan, atTable bool) bool {
	slot := builderFreeSlot(w)
	if slot < 0 || ctx == nil {
		return false
	}
	recipe := plan.recipe
	id := w.Inv.NextRequestID()
	move := &builderInventoryMove{id: id, deadline: b.tick + 120, inventory: make(map[byte]protocol.ItemInstance)}
	move.finished = func(ok bool) {
		if ok {
			b.addJobEvent("Crafted " + recipe.name)
		} else {
			b.craftRejected[recipe.id] = true
			b.addJobEvent("The server rejected the recipe for " + recipe.name)
		}
		if atTable {
			b.closeBuilderStorage(ctx, w)
		}
	}
	actions := []protocol.StackRequestAction{
		&protocol.AutoCraftRecipeStackRequestAction{RecipeNetworkID: recipe.id, NumberOfCrafts: 1, Ingredients: plan.inputs},
		&protocol.CraftResultsDeprecatedStackRequestAction{TimesCrafted: 1, ResultItems: []protocol.StackRequestItem{
			recipe.output.StackRequestItem(recipe.name),
		}},
	}
	for _, used := range plan.uses {
		stack := w.Inventory[used.slot]
		actions = append(actions, &protocol.ConsumeStackRequestAction{DestroyStackRequestAction: protocol.DestroyStackRequestAction{
			Count: used.count, Source: builderCombinedSlot(used.slot, stack),
		}})
		move.inventory[byte(used.slot)] = stack
	}
	take := &protocol.TakeStackRequestAction{}
	take.Count = byte(recipe.output.Count)
	take.Source = protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: protocol.ContainerCreatedOutput}, Slot: 50, StackNetworkID: id}
	take.Destination = builderCombinedSlot(slot, w.Inventory[slot])
	actions = append(actions, take)
	move.inventory[byte(slot)] = protocol.ItemInstance{Stack: recipe.output}
	req := protocol.ItemStackRequest{RequestID: id, FilterCause: -1, Actions: actions}
	b.pendingInv = move
	fail := func() {
		if b.pendingInv == move {
			b.pendingInv = nil
			b.addJobEvent("Crafting inventory did not open")
		}
	}
	done := func(r protocol.ItemStackResponse) { b.finishMove(ctx, w, move, r) }
	if atTable {
		if err := ctx.SendToServer(&packet.ItemStackRequest{Requests: []protocol.ItemStackRequest{req}}); err != nil {
			fail()
			return false
		}
		w.Inv.Expect(id, done)
	} else if err := w.Inv.Send(ctx, w.Self.RuntimeID, req, fail, done); err != nil {
		fail()
		return false
	}
	b.activity = "Crafting " + recipe.name
	return true
}

func builderCombinedSlot(slot int, stack protocol.ItemInstance) protocol.StackRequestSlotInfo {
	return protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory},
		Slot: byte(slot), StackNetworkID: stack.StackNetworkID}
}

func (b *AutoBuilder) supplyNeeds(w *World) []mcstructure.MaterialSummary {
	materials := b.computeMaterialSummaries(w)
	if b.job != nil && b.tick < b.supportWanted && builderItemCount(w, b.job.Config.Scaffold) == 0 {
		if need := b.job.Config.MaxScaffold - len(b.job.Scaffolds); need > 0 && b.job.Config.Scaffold != "" {
			materials = append(materials, mcstructure.MaterialSummary{ItemName: b.job.Config.Scaffold, Needed: need, Missing: need})
		}
	}
	if b.job == nil || b.job.Config.Material != "full" {
		return materials
	}
	var additional []mcstructure.MaterialSummary
	addMissing := func(name string, needed int) {
		if name == "" || slices.ContainsFunc(materials, func(r mcstructure.MaterialSummary) bool { return r.ItemName == name }) ||
			slices.ContainsFunc(additional, func(r mcstructure.MaterialSummary) bool { return r.ItemName == name }) {
			return
		}
		have := builderItemCount(w, name)
		if have < needed {
			additional = append(additional, mcstructure.MaterialSummary{ItemName: name, Needed: needed, Have: have, Missing: needed - have})
		}
	}
	visited := make(map[string]bool)
	var explainRecipe func(string, int)
	explainRecipe = func(output string, depth int) {
		if visited[output] || depth > 2 || len(visited) >= 48 {
			return
		}
		visited[output] = true
		for _, candidate := range b.craftRecipes[output] {
			if candidate.needsTable && b.job.Config.Workbench == nil {
				continue
			}
			_, deficit := builderRecipeInputs(w, candidate, nil)
			if deficit != "" {
				count := 0
				for _, input := range candidate.inputs {
					switch descriptor := input.Descriptor.(type) {
					case *protocol.DefaultItemDescriptor:
						if descriptor.Name == deficit {
							count += int(input.Count)
						}
					case *protocol.ItemTagItemDescriptor:
						if descriptor.Tag == "minecraft:planks" && deficit == "minecraft:oak_planks" {
							count += int(input.Count)
						}
					}
				}
				addMissing(deficit, max(1, count))
				explainRecipe(deficit, depth+1)
			}
			break
		}
	}
	for _, row := range materials {
		if row.Missing == 0 {
			continue
		}
		if b.job.Config.usesCrafting() {
			explainRecipe(row.ItemName, 0)
		}
		if b.job.Config.usesFurnace() {
			if input, ok := builderSmeltInputs[row.ItemName]; ok {
				addMissing(input, min(8, row.Missing))
				if builderFuel(w) < 0 {
					addMissing("minecraft:coal", 1)
				}
			}
		}
	}
	return append(materials, additional...)
}

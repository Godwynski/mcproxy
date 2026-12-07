package worldmap

import (
	"image/color"
	"strings"
)

var (
	// BackgroundColor is used for unexplored columns in rendered map PNGs.
	BackgroundColor = color.NRGBA{R: 20, G: 24, B: 32, A: 255}
	// DefaultBlockColor is used for known or unknown non-air blocks not in the colour table.
	DefaultBlockColor = color.NRGBA{R: 136, G: 136, B: 136, A: 255}
)

var exactBlockColors = map[string]color.NRGBA{
	"grass_block":           {R: 93, G: 156, B: 66, A: 255},
	"grass_path":            {R: 162, G: 137, B: 82, A: 255},
	"moss_block":            {R: 89, G: 130, B: 46, A: 255},
	"podzol":                {R: 109, G: 78, B: 43, A: 255},
	"mycelium":              {R: 118, G: 105, B: 118, A: 255},
	"dirt":                  {R: 139, G: 99, B: 67, A: 255},
	"coarse_dirt":           {R: 125, G: 89, B: 60, A: 255},
	"dirt_with_roots":       {R: 132, G: 95, B: 64, A: 255},
	"rooted_dirt":           {R: 132, G: 95, B: 64, A: 255},
	"farmland":              {R: 114, G: 76, B: 46, A: 255},
	"mud":                   {R: 60, G: 57, B: 61, A: 255},
	"packed_mud":            {R: 142, G: 106, B: 79, A: 255},
	"clay":                  {R: 158, G: 164, B: 176, A: 255},
	"gravel":                {R: 131, G: 127, B: 126, A: 255},
	"sand":                  {R: 219, G: 209, B: 154, A: 255},
	"sandstone":             {R: 214, G: 202, B: 146, A: 255},
	"red_sand":              {R: 196, G: 107, B: 51, A: 255},
	"red_sandstone":         {R: 184, G: 98, B: 44, A: 255},
	"terracotta":            {R: 152, G: 94, B: 68, A: 255},
	"stone":                 {R: 127, G: 127, B: 127, A: 255},
	"cobblestone":           {R: 118, G: 118, B: 118, A: 255},
	"stone_bricks":          {R: 122, G: 122, B: 122, A: 255},
	"granite":               {R: 149, G: 103, B: 85, A: 255},
	"diorite":               {R: 188, G: 188, B: 188, A: 255},
	"andesite":              {R: 136, G: 136, B: 136, A: 255},
	"deepslate":             {R: 82, G: 82, B: 89, A: 255},
	"cobbled_deepslate":     {R: 77, G: 77, B: 84, A: 255},
	"deepslate_bricks":      {R: 72, G: 72, B: 78, A: 255},
	"tuff":                  {R: 108, G: 109, B: 102, A: 255},
	"calcite":               {R: 223, G: 224, B: 220, A: 255},
	"bedrock":               {R: 40, G: 40, B: 40, A: 255},
	"water":                 {R: 46, G: 107, B: 198, A: 255},
	"flowing_water":         {R: 46, G: 107, B: 198, A: 255},
	"lava":                  {R: 232, G: 93, B: 26, A: 255},
	"flowing_lava":          {R: 232, G: 93, B: 26, A: 255},
	"snow":                  {R: 238, G: 246, B: 255, A: 255},
	"snow_layer":            {R: 238, G: 246, B: 255, A: 255},
	"ice":                   {R: 143, G: 196, B: 240, A: 255},
	"packed_ice":            {R: 132, G: 184, B: 235, A: 255},
	"blue_ice":              {R: 116, G: 168, B: 245, A: 255},
	"netherrack":            {R: 120, G: 49, B: 49, A: 255},
	"nether_brick":          {R: 60, G: 30, B: 35, A: 255},
	"crimson_nylium":        {R: 130, G: 31, B: 31, A: 255},
	"warped_nylium":         {R: 22, G: 126, B: 134, A: 255},
	"soul_sand":             {R: 84, G: 64, B: 51, A: 255},
	"soul_soil":             {R: 75, G: 57, B: 46, A: 255},
	"blackstone":            {R: 44, G: 41, B: 48, A: 255},
	"basalt":                {R: 78, G: 78, B: 84, A: 255},
	"smooth_basalt":         {R: 72, G: 72, B: 78, A: 255},
	"end_stone":             {R: 216, G: 214, B: 154, A: 255},
	"obsidian":              {R: 28, G: 20, B: 41, A: 255},
	"crying_obsidian":       {R: 48, G: 24, B: 84, A: 255},
	"ancient_debris":        {R: 102, G: 71, B: 58, A: 255},
	"diamond_ore":           {R: 74, G: 224, B: 224, A: 255},
	"deepslate_diamond_ore": {R: 74, G: 224, B: 224, A: 255},
	"gold_ore":              {R: 242, G: 201, B: 76, A: 255},
	"deepslate_gold_ore":    {R: 242, G: 201, B: 76, A: 255},
	"nether_gold_ore":       {R: 242, G: 201, B: 76, A: 255},
	"iron_ore":              {R: 200, G: 168, B: 140, A: 255},
	"deepslate_iron_ore":    {R: 200, G: 168, B: 140, A: 255},
	"emerald_ore":           {R: 46, G: 204, B: 113, A: 255},
	"deepslate_emerald_ore": {R: 46, G: 204, B: 113, A: 255},
	"coal_ore":              {R: 51, G: 51, B: 51, A: 255},
	"deepslate_coal_ore":    {R: 51, G: 51, B: 51, A: 255},
	"redstone_ore":          {R: 192, G: 57, B: 43, A: 255},
	"lapis_ore":             {R: 44, G: 90, B: 160, A: 255},
	"copper_ore":            {R: 196, G: 124, B: 82, A: 255},
	"sculk":                 {R: 16, G: 42, B: 52, A: 255},
	"hay_block":             {R: 186, G: 154, B: 48, A: 255},
	"sponge":                {R: 196, G: 192, B: 74, A: 255},
}

// IsAirName reports whether a block name represents air.
func IsAirName(name string) bool {
	short := strings.TrimPrefix(name, "minecraft:")
	return short == "air" || short == "cave_air" || short == "void_air"
}

// BlockColor maps a block name (with or without "minecraft:" prefix) to a top-down map colour.
func BlockColor(name string) color.NRGBA {
	short := strings.TrimPrefix(name, "minecraft:")
	if c, ok := exactBlockColors[short]; ok {
		return c
	}
	switch {
	case strings.Contains(short, "leaves"):
		return color.NRGBA{R: 59, G: 122, B: 44, A: 255}
	case strings.Contains(short, "log") || strings.Contains(short, "wood") || strings.Contains(short, "planks"):
		return color.NRGBA{R: 156, G: 122, B: 76, A: 255}
	case strings.Contains(short, "water"):
		return color.NRGBA{R: 46, G: 107, B: 198, A: 255}
	case strings.Contains(short, "lava"):
		return color.NRGBA{R: 232, G: 93, B: 26, A: 255}
	case strings.Contains(short, "chest") || strings.Contains(short, "barrel"):
		return color.NRGBA{R: 176, G: 124, B: 56, A: 255}
	case strings.Contains(short, "wool"):
		return color.NRGBA{R: 210, G: 210, B: 210, A: 255}
	case strings.Contains(short, "snow") || strings.Contains(short, "quartz"):
		return color.NRGBA{R: 235, G: 240, B: 245, A: 255}
	case strings.Contains(short, "ice"):
		return color.NRGBA{R: 143, G: 196, B: 240, A: 255}
	case strings.Contains(short, "wheat") || strings.Contains(short, "carrots") || strings.Contains(short, "potatoes") || strings.Contains(short, "beetroot"):
		return color.NRGBA{R: 150, G: 175, B: 56, A: 255}
	default:
		return DefaultBlockColor
	}
}

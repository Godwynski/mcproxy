# The 30 Laws of UX in the World Launcher

Source: [lawsofux.com](https://lawsofux.com/), all 30 pages read on 2026-12-24. This table says what each law asks and where the launcher answers it, so a later change knows what it would break. The rules that follow from it are in [CONVENTIONS.md](../CONVENTIONS.md#ui-rules).

The one idea behind the look: the page is laid out like the game's own screen. You already know where hearts, food, the XP bar and the hotbar are, so there is nothing to learn (Jakob, Mental Model).

| Law | What it asks | Where it is applied |
| --- | --- | --- |
| Aesthetic-Usability Effect | A good look makes people more patient, and hides problems in tests | One pixel language for windows, slots and icons. Because it can hide problems, contrast, hit areas and cut-off text were measured, not judged by eye |
| Choice Overload | Too many options at once stall people | Home shows pinned jobs and switches only. Modules open grouped, with filters. A job panel keeps the rest under More settings |
| Chunking | Group content into small wholes | Every group is one window. X, Y and Z are three separate lines, not one string |
| Cognitive Bias | People see what they expect | State is said in words and shape as well as colour: a check mark, a moved switch, "Stop" where "Start" was |
| Cognitive Load | Remove what does not help the task | One screen per question. A healthy connection shows a short route, a broken one names only the broken stop |
| Doherty Threshold | Answer within 400 ms | A switch flips at once and corrects itself if the proxy refuses. Hover and press react without a transition |
| Fitts's Law | Big and near is faster; screen edges are infinitely big | Panic fills the bottom right corner and Cut the bottom left, so you can throw the mouse there. The whole module row is the switch. Nothing is smaller than 24 px |
| Flow | Keep people in the task, with clear feedback | The HUD line and XP bar report a job in every view. Keys 1 to 9 work without the mouse. Notifications come only while the page is in the background |
| Goal-Gradient Effect | People speed up near a goal, so show progress | The XP bar and page title show how far a job is. The route on the join screen fills stop by stop |
| Hick's Law | More choices take longer | Five views, one main button per state: Play, Start or Stop |
| Jakob's Law | People expect what they know from elsewhere | HUD, hotbar and slots as in Minecraft, Ctrl+K and / as in other apps |
| Law of Common Region | A border makes a group | Windows: what shares a border belongs together |
| Law of Proximity | Near things belong together | Label, control and its result share one row. The hint for a field sits under that field |
| Law of Prägnanz | People read the simplest shape | Flat blocks, square corners, no gradients, 12-pixel icons |
| Law of Similarity | What looks the same acts the same | Everything green is on, running or "go". Every item, icon and readout sits in the same slot. Links look like links |
| Law of Uniform Connectedness | A line between things ties them | The connection stops, and the numbered steps of a job, hang on one line |
| Mental Model | Match how people think it works | The depth gauge is a cut through the ground beside you. The background is where you are: sky, stone, Nether, End |
| Miller's Law | Chunk; do not use "seven" as an excuse | Coordinates, times and counts are split. Chat time shows once a minute, not on every line |
| Occam's Razor | Remove until it breaks | No second copy of any control. No row of view links in each pane: one hotbar, and a pane's title is its picker |
| Paradox of the Active User | Nobody reads the manual, so help inside the task | Empty lists say what to do next. Disabled buttons say why. Notes sit where the mistake would happen |
| Pareto Principle | A few features get most of the use | Pinned jobs, pinned switches and presets are on Home. Slots 6 to 9 hold the first four pins |
| Parkinson's Law | A task fills the time it is given | Jobs show time left and end by themselves. Forms start filled in: Here, the last settings, the current dimension |
| Peak-End Rule | People remember the peak and the end | A finished job says how long it took and how much it did, with its icon, and stays in Recent runs. Leaving a world shows a summary of the session |
| Postel's Law | Accept anything reasonable, answer cleanly | Coordinates can be pasted in any common shape into any coordinate field or the finder. Search takes words in any order, with or without spaces |
| Selective Attention | People ignore what looks like an ad or never changes | Warnings have their own colour and place. The HUD line stays empty when there is nothing to say. Nothing moves by itself |
| Serial Position Effect | First and last are remembered best | Home is slot 1. Cut and Panic are the two ends of the bar |
| Tesler's Law | Some complexity cannot be removed, only moved to the software | The proxy fixes the MuMu link before Play, picks the item, and turns Nether into Overworld coordinates |
| Von Restorff Effect | The one that differs is remembered | One large green button on the join screen. One red block on the page: Panic |
| Working Memory | Recognise, do not recall | The finder lists what you used last. A pane shows its name. Icons are the same in every view. The new-waypoint form keeps the name you typed while you move the mark |
| Zeigarnik Effect | Unfinished tasks stay in mind | A running job keeps its count in the hotbar, its line in the HUD and its bar, until it ends |

## What was checked

- Contrast of all text in 8 screens (each dimension, join with a fault, every view): at least 4.5:1, or 3:1 for large text.
- No hit area under 24 × 24 px, no text under 12 px, no control without a name.
- No sideways scrolling and no cut-off button text at 1440, 1000, 480 and 420 px wide, with 1 to 3 panes.
- Map clicks land on the right block at all three text sizes.

The numbers come from a fake server with sample data in headless Edge. A run with a real world is still worth a look.

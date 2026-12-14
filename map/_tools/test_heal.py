"""Behavioral tests for heal.py:  python -I map/_tools/test_heal.py"""
import json
import os
import shutil
import sys
import tempfile
import unittest
from pathlib import Path

TOOLS = Path(__file__).resolve().parent
sys.path.insert(0, str(TOOLS))
import heal  # noqa: E402

GO = "package foo\n\nfunc A() {\n\treturn\n}\n\nfunc B() {}\n"


def card(status="verified", date="2026-01-01", cite="`internal/foo/a.go:3-5`", extra=""):
    return (f"---\ntype: object\ncluster: c\nuniverse: live\nstatus: {status}\n"
            f"verified_date: {date}\ndescription: d\n---\n\n# Foo\n\nCitations: {cite}.{extra}\n")


class HealTest(unittest.TestCase):
    def setUp(self):
        self.repo = Path(tempfile.mkdtemp())
        self.map = self.repo / "map"
        (self.map / "objects" / "c").mkdir(parents=True)
        (self.map / "_tools").mkdir()
        for t in ("index.py", "links.py", "viz.py", "heal.py"):
            shutil.copy(TOOLS / t, self.map / "_tools" / t)
        (self.repo / "internal" / "foo").mkdir(parents=True)
        self.src = self.repo / "internal" / "foo" / "a.go"
        self.src.write_text(GO, encoding="utf-8")
        (self.map / "CONTEXT.md").write_text("# Walk\n\n## Healing\n", encoding="utf-8")
        self.card = self.map / "objects" / "c" / "foo.md"
        self.put_card(card())

    def tearDown(self):
        shutil.rmtree(self.repo, ignore_errors=True)

    def put_card(self, text, newer=True):
        self.card.write_text(text, encoding="utf-8")
        t = os.stat(self.src).st_mtime + (10 if newer else -10)
        os.utime(self.card, (t, t))

    def run_heal(self, **kw):
        return heal.heal(self.map, self.repo, **kw)

    def status(self):
        return heal.field(heal.split(self.card.read_text(encoding="utf-8"))[0], "status")

    # happy path
    def test_new_card_with_older_source_is_anchored_and_healthy(self):
        r = self.run_heal()
        self.assertTrue(r["healthy"], r)
        anchors = json.loads((self.map / "_meta" / "anchors.json").read_text(encoding="utf-8"))
        self.assertIn("internal/foo/a.go:3-5", anchors["objects/c/foo.md"]["cites"])
        self.assertIn("healthy", (self.map / "_status.md").read_text(encoding="utf-8"))

    def test_inserted_lines_relocate_citation_and_keep_verified(self):
        self.run_heal()
        self.src.write_text("// header\n// more\n" + GO, encoding="utf-8")
        r = self.run_heal()
        self.assertTrue(r["healthy"], r)
        self.assertIn("`internal/foo/a.go:5-7`", self.card.read_text(encoding="utf-8"))
        self.assertEqual(self.status(), "verified")
        self.assertTrue(self.run_heal()["healthy"])  # stable on rerun

    def test_relocation_picks_nearest_duplicate(self):
        self.put_card(card(cite="`internal/foo/a.go:6`"))  # a blank line: lines 2 and 6 match
        self.run_heal()
        self.src.write_text("\n" + GO, encoding="utf-8")
        self.run_heal()
        self.assertIn("`internal/foo/a.go:7`", self.card.read_text(encoding="utf-8"))

    def test_chained_relocations_do_not_merge_citations(self):
        # A moves onto B's old line while B moves further: each must keep its own line.
        self.put_card(card(cite="A `internal/foo/a.go:3`, B `internal/foo/a.go:7`"))
        self.run_heal()
        self.src.write_text("//\n//\n//\n//\n" + GO, encoding="utf-8")
        r = self.run_heal()
        self.assertTrue(r["healthy"], r)
        self.assertIn("A `internal/foo/a.go:7`, B `internal/foo/a.go:11`", self.card.read_text(encoding="utf-8"))

    # drift
    def test_changed_cited_lines_flip_card_to_stale(self):
        self.run_heal()
        self.src.write_text(GO.replace("\treturn", "\tpanic(1)"), encoding="utf-8")
        r = self.run_heal()
        self.assertFalse(r["healthy"])
        self.assertEqual(r["newly_stale"], ["objects/c/foo.md"])
        self.assertEqual(self.status(), "stale")
        self.assertIn("foo.md", (self.map / "_status.md").read_text(encoding="utf-8"))
        r2 = self.run_heal()  # stays stale, not "newly" stale again
        self.assertEqual(r2["newly_stale"], [])
        self.assertEqual([c for c, _ in r2["stale"]], ["objects/c/foo.md"])

    def test_change_outside_cited_lines_is_not_drift(self):
        self.run_heal()
        self.src.write_text(GO.replace("func B() {}", "func B() { _ = 1 }"), encoding="utf-8")
        self.assertTrue(self.run_heal()["healthy"])

    def test_deleted_source_flips_stale(self):
        self.run_heal()
        self.src.unlink()
        r = self.run_heal()
        self.assertEqual(self.status(), "stale")
        self.assertIn("no longer exists", r["stale"][0][1][0])

    def test_new_card_older_than_its_source_starts_stale(self):
        self.put_card(card(), newer=False)
        r = self.run_heal()
        self.assertEqual(r["newly_stale"], ["objects/c/foo.md"])

    # healing
    def test_reverified_card_with_new_date_is_reanchored(self):
        self.run_heal()
        self.src.write_text(GO.replace("\treturn", "\tpanic(1)"), encoding="utf-8")
        self.run_heal()
        self.put_card(card(status="verified", date="2026-12-06"))
        r = self.run_heal()
        self.assertTrue(r["healthy"], r)
        self.assertEqual(r["reanchored"], ["objects/c/foo.md"])

    def test_status_flip_without_new_date_does_not_accept(self):
        self.run_heal()
        self.src.write_text(GO.replace("\treturn", "\tpanic(1)"), encoding="utf-8")
        self.run_heal()
        self.put_card(card(status="verified"))  # same verified_date as before
        r = self.run_heal()
        self.assertFalse(r["healthy"])
        self.assertEqual(self.status(), "stale")

    def test_same_day_reverify_is_accepted(self):
        today = heal.datetime.now().strftime("%Y-%m-%d")
        self.put_card(card(date=today))
        self.run_heal()
        self.src.write_text(GO.replace("\treturn", "\tpanic(1)"), encoding="utf-8")
        self.run_heal()
        self.assertEqual(self.status(), "stale")
        self.put_card(card(date=today, extra=" Now panics."))
        self.assertTrue(self.run_heal()["healthy"])

    def test_stale_card_edited_but_left_stale_stays_stale(self):
        self.put_card(card(status="stale"))
        self.assertFalse(self.run_heal()["healthy"])

    # errors / boundaries
    def test_out_of_range_citation_is_broken(self):
        self.put_card(card(cite="`internal/foo/a.go:3-99`"))
        r = self.run_heal()
        self.assertEqual(r["broken"], ["objects/c/foo.md: `internal/foo/a.go:3-99`"])
        self.assertFalse(r["healthy"])

    def test_host_port_is_not_a_citation(self):
        self.put_card(card(extra=" Listens on `127.0.0.1:8787` and `localhost:19132`."))
        r = self.run_heal()
        self.assertTrue(r["healthy"], r)

    def test_uncovered_package_reported(self):
        (self.repo / "internal" / "bar").mkdir()
        (self.repo / "internal" / "bar" / "b.go").write_text("package bar\n", encoding="utf-8")
        (self.repo / "internal" / "foobar").mkdir()
        (self.repo / "internal" / "foobar" / "c.go").write_text("package foobar\n", encoding="utf-8")
        r = self.run_heal()
        self.assertEqual(r["uncovered"], ["internal/bar", "internal/foobar"])

    def test_check_mode_writes_nothing(self):
        self.run_heal()
        before = self.card.read_text(encoding="utf-8")
        anchors = (self.map / "_meta" / "anchors.json").read_text(encoding="utf-8")
        self.src.write_text(GO.replace("\treturn", "\tpanic(1)"), encoding="utf-8")
        r = self.run_heal(write_files=False)
        self.assertFalse(r["healthy"])
        self.assertEqual(self.card.read_text(encoding="utf-8"), before)
        self.assertEqual((self.map / "_meta" / "anchors.json").read_text(encoding="utf-8"), anchors)

    def test_crlf_card_keeps_line_endings(self):
        self.put_card(card().replace("\n", "\r\n"))
        self.run_heal()
        self.src.write_text("// x\n" + GO, encoding="utf-8")
        self.run_heal()
        raw = self.card.read_bytes()
        self.assertIn(b"a.go:4-6", raw)
        self.assertNotIn(b"\n", raw.replace(b"\r\n", b""))

    # hook
    def test_hook_blocks_when_unhealthy_and_regenerates(self):
        self.run_heal()
        self.src.write_text(GO.replace("\treturn", "\tpanic(1)"), encoding="utf-8")
        out = heal.run_hook(self.map, self.repo, "{}")
        self.assertEqual(json.loads(out)["decision"], "block")
        self.assertIn("STALE objects/c/foo.md", json.loads(out)["reason"])
        self.assertTrue((self.map / "_graph.jsonl").exists())
        self.assertTrue((self.map / "objects" / "c" / "_index.md").exists())

    def test_hook_silent_when_healthy(self):
        self.assertIsNone(heal.run_hook(self.map, self.repo, "{}"))

    def test_hook_never_blocks_twice(self):
        self.put_card(card(status="stale"))
        self.assertIsNone(heal.run_hook(self.map, self.repo, '{"stop_hook_active": true}'))

    def test_hook_blocks_on_broken_markdown_link(self):
        self.put_card(card(extra="\n\nSee [gone](missing.md)."))
        out = heal.run_hook(self.map, self.repo, "not json")
        self.assertIn("BROKEN LINKS", json.loads(out)["reason"])


if __name__ == "__main__":
    unittest.main()

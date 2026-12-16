"""Behavioral tests for check.py:  python -I scripts/test_check.py"""
import json
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import check  # noqa: E402

INDEX = ('<script src="/core.js" defer></script><link rel="stylesheet" href="/style.css">\n'
         '<button id="a" type="button">A</button>\n')


class CheckTest(unittest.TestCase):
    def setUp(self):
        self.repo = Path(tempfile.mkdtemp())
        subprocess.run(["git", "init", "-q"], cwd=self.repo, check=True)
        self.write(".gitignore", "token.json\nbds/\n")
        self.write("README.md", "# x\n")
        self.write("go.mod", "module x\n")
        self.write("internal/foo/foo.go", "package foo\n")
        self.write("internal/foo/foo_test.go", "package foo\n")
        self.write("internal/launcher/web/index.html", INDEX)
        self.write("internal/launcher/web/core.js", "const a = 1;\n")
        self.write("internal/launcher/web/style.css", "body{}\n")
        self.write("docs/README.md", "# docs\n")
        self.write("docs/plans/2026-12-16-thing.md", "# plan\n")

    def tearDown(self):
        shutil.rmtree(self.repo, ignore_errors=True)

    def write(self, rel, text):
        p = self.repo / rel
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(text, encoding="utf-8")

    def rules(self):
        errors, _ = check.check(self.repo)
        return [e.split(":")[0] for e in errors], errors

    def test_clean_workspace_has_no_errors(self):
        self.assertEqual(self.rules()[0], [])

    def test_stray_root_file_is_an_error_but_ignored_root_entries_are_not(self):
        self.write("notes.txt", "x")
        self.write("bds/server.bin", "x")
        rules, errors = self.rules()
        self.assertEqual(rules, ["root"])
        self.assertIn("notes.txt", errors[0])

    def test_unignored_secret_and_binary_are_errors_ignored_secret_is_not(self):
        self.write("token.json", "{}")  # ignored by .gitignore
        self.write("scripts/tool.exe", "MZ")
        self.write("scripts/config.json", "{}")
        self.write("scripts/cache/x.pyc", "b")
        rules, errors = self.rules()
        self.assertEqual(sorted(rules), ["forbidden"] * 3)
        self.assertFalse(any("token.json" in e for e in errors))

    def test_big_file_is_an_error(self):
        self.write("scripts/data.bin", "x" * (check.MAX_BYTES + 1))
        self.assertEqual(self.rules()[0], ["big-file"])

    def test_markdown_outside_docs_is_an_error_except_addon_readme(self):
        self.write("internal/foo/notes.md", "x")
        self.write("addons/pack/README.md", "x")
        self.write("NOTES.md", "x")
        rules, errors = self.rules()
        self.assertEqual(sorted(rules), ["md-home", "md-home", "root"])
        self.assertFalse(any("addons/pack" in e for e in errors))

    def test_docs_layout_and_names(self):
        self.write("docs/random.md", "x")
        self.write("docs/misc/a.md", "x")
        self.write("docs/rd/Bad_Name.md", "x")
        self.write("docs/archive/Anything_Goes.TXT", "x")
        self.assertEqual(sorted(self.rules()[0]), ["docs-layout", "docs-layout", "docs-name"])

    def test_focused_or_skipped_tests_are_errors(self):
        self.write("internal/launcher/a_test.mjs", "test.only('x', () => {});\n")
        self.write("addons/p/test/b.test.mjs", "describe.skip('y', () => {});\n")
        self.write("internal/launcher/c_test.mjs", "test('fine', () => {});\n")
        rules, errors = self.rules()
        self.assertEqual(rules, ["focused-test", "focused-test"])
        self.assertFalse(any("c_test" in e for e in errors))

    def test_go_package_without_tests_is_an_error_cmd_is_exempt(self):
        self.write("internal/bar/bar.go", "package bar\n")
        self.write("cmd/tool/main.go", "package main\n")
        rules, errors = self.rules()
        self.assertEqual(rules, ["go-tests"])
        self.assertIn("internal/bar", errors[0])

    def test_oversized_go_file_is_a_warning_not_an_error(self):
        self.write("internal/foo/big.go", "package foo\n" + "//\n" * (check.SPLIT_LINES + 1))
        errors, warnings = check.check(self.repo)
        self.assertEqual(errors, [])
        self.assertTrue(any(w.startswith("split: internal/foo/big.go") for w in warnings))

    def test_ui_orphan_and_missing_assets(self):
        self.write("internal/launcher/web/orphan.js", "1;\n")
        self.write("internal/launcher/web/index.html", INDEX + '<script src="/gone.js"></script>\n')
        rules, errors = self.rules()
        self.assertEqual(sorted(rules), ["ui-asset", "ui-asset"])
        self.assertTrue(any("orphan.js" in e for e in errors) and any("gone.js" in e for e in errors))

    def test_ui_button_without_type_is_an_error(self):
        self.write("internal/launcher/web/index.html", INDEX + "<button class=\"x\">B</button>\n")
        self.assertEqual(self.rules()[0], ["ui-button"])

    def test_ui_blocking_dialogs_are_errors_but_lookalikes_are_not(self):
        self.write("internal/launcher/web/core.js", "if (x) window.confirm('sure?');\nobj.prompt('ok');\nshowPrompt();\n")
        rules, errors = self.rules()
        self.assertEqual(rules, ["ui-modal"])
        self.assertIn("confirm()", errors[0])

    def test_hook_blocks_on_errors_and_never_twice(self):
        self.write("stray.txt", "x")
        out = json.loads(check.run_hook(self.repo, "{}"))
        self.assertEqual(out["decision"], "block")
        self.assertIn("root: stray.txt", out["reason"])
        self.assertIsNone(check.run_hook(self.repo, json.dumps({"stop_hook_active": True})))
        self.assertEqual(json.loads(check.run_hook(self.repo, "not json"))["decision"], "block")

    def test_hook_is_silent_when_clean(self):
        self.assertIsNone(check.run_hook(self.repo, "{}"))

    def test_report_summarizes_counts(self):
        self.assertTrue(check.report([], ["split: a"]).endswith("0 error(s), 1 warning(s): workspace OK"))
        self.assertTrue(check.report(["root: x: y"], []).endswith("1 error(s), 0 warning(s)"))


if __name__ == "__main__":
    unittest.main()

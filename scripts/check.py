"""Workspace rules checker: enforces docs/CONVENTIONS.md mechanically for every agent.

    python -I scripts/check.py           # print findings; exit 1 on any error
    python -I scripts/check.py --hook    # Claude Code Stop hook: reads hook JSON on stdin

Runs from build.ps1 and .githooks/pre-commit, so Claude, Codex, Gemini and any other
agent hit the same gate. Warnings never fail; errors do.
"""
import json
import re
import subprocess
import sys
from pathlib import Path

ROOT_ALLOW = {
    ".claude", ".gitattributes", ".githooks", ".gitignore", "addons", "cmd", "docs", "internal", "map", "scripts",
    "AGENTS.md", "CLAUDE.md", "GEMINI.md", "README.md", "build.ps1", "go.mod", "go.sum",
    "config.example.json", "config.bds.json", "macros.example.json",
}
FORBIDDEN = re.compile(r"(^|/)(config\.json|token\.json)$|\.(exe|pem|tar|log|tmp|pyc)$", re.I)
MAX_BYTES = 1_000_000
ROOT_MD = {"AGENTS.md", "CLAUDE.md", "GEMINI.md", "README.md"}
DOCS_DIRS = {"rd", "plans", "archive"}
DOCS_TOP = {"docs/README.md", "docs/CONVENTIONS.md"}
DOC_NAME = re.compile(r"^[a-z0-9][a-z0-9.-]*\.[a-z0-9]+$")
TEST_FILE = re.compile(r"(_test|\.test|\.spec)\.(mjs|cjs|js|ts)$")
FOCUSED = re.compile(r"\b(it|test|describe|suite)\.(only|skip|todo|fails)\s*\(")
WEB = "internal/launcher/web/"
MODAL = re.compile(r"(?<![\w.])(?:window\.)?(alert|confirm|prompt)\s*\(")
ASSET_REF = re.compile(r'(?:src|href)="/([A-Za-z0-9_.-]+\.(?:js|css))"')
BUTTON = re.compile(r"<button\b[^>]*>", re.S)
SPLIT_LINES = 1200


def list_files(repo):
    """Tracked plus untracked-but-not-ignored files, repo-relative with forward slashes."""
    out = subprocess.run(["git", "ls-files", "-z", "--cached", "--others", "--exclude-standard"],
                         cwd=repo, capture_output=True, check=True).stdout
    return sorted({p for p in out.decode("utf-8").split("\0") if p and (repo / p).is_file()})


def read(repo, rel):
    return (repo / rel).read_text(encoding="utf-8", errors="replace")


def check(repo):
    """Returns (errors, warnings): lists of 'rule: path: message' strings."""
    repo = Path(repo)
    files = list_files(repo)
    errors, warnings = [], []
    err = lambda rule, path, msg: errors.append(f"{rule}: {path}: {msg}")

    for top in sorted({f.split("/")[0] for f in files} - ROOT_ALLOW):
        err("root", top, "not an allowed top-level entry; move it under scripts/, docs/, cmd/ or internal/")

    go_dirs, go_tested = set(), set()
    for f in files:
        if FORBIDDEN.search(f):
            err("forbidden", f, "secret, binary, archive or log; keep it out of git (add to .gitignore)")
        elif (repo / f).stat().st_size > MAX_BYTES:
            err("big-file", f, f"larger than {MAX_BYTES // 1_000_000} MB; keep build outputs and data out of git")

        if f.endswith(".md") and "/" not in f and f not in ROOT_MD:
            err("md-home", f, "docs live in docs/; root holds only AGENTS/CLAUDE/GEMINI/README")
        elif f.endswith(".md") and not re.match(r"^(docs|map)/|^addons/[^/]+/README\.md$", f) and "/" in f:
            err("md-home", f, "docs live in docs/ (plans, rd, archive); code folders hold code")

        if f.startswith("docs/") and not f.startswith("docs/archive/"):
            parts = f.split("/")
            if len(parts) == 2 and f not in DOCS_TOP:
                err("docs-layout", f, "docs/ top level holds only README.md and CONVENTIONS.md")
            elif len(parts) > 2 and parts[1] not in DOCS_DIRS:
                err("docs-layout", f, f"docs/ subfolders are {sorted(DOCS_DIRS)}")
            elif len(parts) > 2 and not DOC_NAME.match(parts[-1]):
                err("docs-name", f, "use lowercase-kebab names (plans: YYYY-MM-DD-topic.md)")

        if TEST_FILE.search(f) and FOCUSED.search(read(repo, f)):
            err("focused-test", f, "remove .only/.skip/.todo/.fails; every test runs every time")

        if f.endswith(".go") and f.startswith("internal/"):
            d = f.rsplit("/", 1)[0]
            (go_tested if f.endswith("_test.go") else go_dirs).add(d)
            if not f.endswith("_test.go"):
                n = read(repo, f).count("\n")
                if n > SPLIT_LINES:
                    warnings.append(f"split: {f}: {n} lines; split new work into mod_<id>_<aspect>.go files")

    for d in sorted(go_dirs - go_tested):
        err("go-tests", d, "Go package has no _test.go; add behavioral tests beside the code")

    if WEB + "index.html" in files:
        html = read(repo, WEB + "index.html")
        refs = set(ASSET_REF.findall(html))
        web_top = {f[len(WEB):] for f in files if f.startswith(WEB) and "/" not in f[len(WEB):]}
        for name in sorted(refs - web_top):
            err("ui-asset", WEB + "index.html", f"references /{name}, which does not exist")
        for name in sorted(n for n in web_top - refs if n.endswith((".js", ".css"))):
            err("ui-asset", WEB + name, "not loaded by index.html; wire it in or delete it")
        for tag in BUTTON.findall(html):
            if "type=" not in tag:
                err("ui-button", WEB + "index.html", f"button without type=: {tag[:60]}")
        for f in sorted(f for f in files if f.startswith(WEB) and f.endswith(".js")):
            m = MODAL.search(read(repo, f))
            if m:
                err("ui-modal", f, f"{m.group(1)}() blocks the page; use toast with Undo or a two-step button")
    return errors, warnings


def report(errors, warnings):
    lines = errors + warnings
    lines.append(f"{len(errors)} error(s), {len(warnings)} warning(s)" + ("" if errors else ": workspace OK"))
    return "\n".join(lines)


def run_hook(repo, stdin):
    try:
        event = json.loads(stdin or "{}")
    except ValueError:
        event = {}
    if event.get("stop_hook_active"):
        return None  # asked once this stop already; never wedge the session
    errors, _ = check(repo)
    if not errors:
        return None
    reason = ("Workspace rules failed (docs/CONVENTIONS.md). Fix each error, then rerun "
              "`python -I scripts/check.py` until it exits 0.\n" + "\n".join(errors))
    return json.dumps({"decision": "block", "reason": reason})


def main(argv=None):
    args = sys.argv[1:] if argv is None else argv
    repo = Path(__file__).resolve().parent.parent
    if "--hook" in args:
        try:
            out = run_hook(repo, sys.stdin.read())
        except Exception as e:  # a broken checker must not trap the agent
            print(f"check.py hook error: {e}", file=sys.stderr)
            return 0
        if out:
            print(out)
        return 0
    errors, warnings = check(repo)
    print(report(errors, warnings))
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())

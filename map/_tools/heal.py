#!/usr/bin/env python3
"""Keep the System map honest against the code it cites. Run from anywhere:

    python -I map/_tools/heal.py            # heal what a script can, report the rest
    python -I map/_tools/heal.py --check    # same verdict, writes nothing (exit 1 = needs healing)
    python -I map/_tools/heal.py --hook     # Claude Code Stop hook: reads hook JSON on stdin

Every backticked `path:line` or `path:a-b` citation in an object/process card is anchored in
map/_meta/anchors.json (generated, never hand-edit) by the content of the lines it cites.

- Cited lines moved (code inserted above them): the citation is rewritten to the new lines.
- Cited lines changed or vanished: a `verified` card is flipped to `status: stale`.
- A card you edited and left at `status: verified` is re-anchored: that is how a heal is accepted.
- A new card whose cited files are newer than the card starts `stale`.
- A Go package under internal/ or cmd/ that no card names is reported as uncovered.

Then it rebuilds the cluster _index.md files, _graph.jsonl and viz.html, and writes map/_status.md.
Exit 0 = healthy; 1 = an agent or person must heal (see map/CONTEXT.md, Healing).
Standard library only.
"""
import hashlib
import json
import re
import subprocess
import sys
from datetime import datetime
from pathlib import Path

try:
    sys.stdout.reconfigure(encoding="utf-8")
except Exception:
    pass

CITE = re.compile(r"`([A-Za-z0-9_./-]+\.[A-Za-z][A-Za-z0-9]*):(\d+)(?:-(\d+))?`")  # not 127.0.0.1:8787
STATUS = re.compile(r"^status:[ \t]*(\S+)", re.M)


def split(text):
    if text.startswith("---"):
        end = text.find("\n---", 3)
        if end != -1:
            return text[3:end], text[end + 4:]
    return "", text


def field(front, name):
    m = re.search(rf"^{name}:[ \t]*(\S+)", front, re.M)
    return m.group(1) if m else ""


def digest(text):
    return hashlib.sha1(text.encode("utf-8")).hexdigest()[:16]


def read(path):
    with open(path, encoding="utf-8-sig", newline="") as f:
        return f.read()


def write(path, text):
    with open(path, "w", encoding="utf-8", newline="") as f:
        f.write(text)


def source_lines(path):
    return [l.rstrip() for l in read(path).splitlines()]


def block(lines, a, b):
    return digest("\n".join(lines[a - 1:b]))


def relocate(lines, a, b, want):
    """New (a, b) of a block whose digest is `want`, nearest the old position, or None."""
    k = b - a + 1
    hits = [i + 1 for i in range(len(lines) - k + 1) if block(lines, i + 1, i + k) == want]
    if not hits:
        return None
    start = min(hits, key=lambda s: abs(s - a))
    return start, start + k - 1


def cite_key(path, a, b):
    return f"{path}:{a}" if a == b else f"{path}:{a}-{b}"


def cards(map_root):
    for f in sorted(map_root.rglob("*.md")):
        parts = f.relative_to(map_root).parts
        if any(p.startswith((".", "_")) for p in parts[:-1]) or f.name.startswith("_"):
            continue
        text = read(f)
        if field(split(text)[0], "type") in ("object", "process"):
            yield f, text


def packages(repo):
    dirs = set()
    for top in ("internal", "cmd"):
        base = repo / top
        if base.is_dir():
            dirs.update(p.parent for p in base.rglob("*.go") if "testdata" not in p.parts)
    return sorted(d.relative_to(repo).as_posix() for d in dirs)


def heal(map_root, repo, write_files=True):
    """Return a report dict; when write_files, apply fixes and save anchors/cards."""
    anchors_path = map_root / "_meta" / "anchors.json"
    anchors = json.loads(read(anchors_path)) if anchors_path.exists() else {}
    report = {"relocated": [], "newly_stale": [], "stale": [], "broken": [], "uncovered": [],
              "reanchored": []}
    new_anchors, all_text = {}, []

    for f, text in cards(map_root):
        rel = f.relative_to(map_root).as_posix()
        front = split(text)[0]
        status, vdate = field(front, "status"), field(front, "verified_date")
        old = anchors.get(rel)
        cites, broken, drift = {}, [], []
        line_cache = {}

        def src(path):
            if path not in line_cache:
                p = repo / path
                line_cache[path] = source_lines(p) if p.is_file() else None
            return line_cache[path]

        found = list(dict.fromkeys((m.group(1), int(m.group(2)), int(m.group(3) or m.group(2)))
                                   for m in CITE.finditer(text)))

        if old is None or old.get("card") != digest(text):
            # New card, or a person/agent edited it: take the card as written. An edit only
            # vouches for changed code if it also moved verified_date; a typo fix does not.
            redated = old is not None and (vdate != old.get("verified_date") or vdate == f"{datetime.now():%Y-%m-%d}")
            for path, a, b in found:
                key, lines = cite_key(path, a, b), src(path)
                if lines is None or a < 1 or b < a or b > len(lines):
                    broken.append(key)
                    continue
                cites[key] = block(lines, a, b)
                if old is None and (repo / path).stat().st_mtime > f.stat().st_mtime:
                    drift.append(f"`{path}` changed after the card was written")
                elif old is not None and not redated and old.get("cites", {}).get(key, cites[key]) != cites[key]:
                    drift.append(f"`{key}` changed (edit did not bump verified_date)")
                    cites[key] = old["cites"][key]  # keep the old anchor so a status flip alone can't accept it
            drift = list(dict.fromkeys(drift))
            if old is not None and status == "verified" and not drift:
                report["reanchored"].append(rel)
        else:
            renames = {}
            for key, want in old.get("cites", {}).items():
                path, rng = key.rsplit(":", 1)
                a, _, b = rng.partition("-")
                a, b = int(a), int(b or a)
                lines = src(path)
                if lines is None:
                    drift.append(f"{path} no longer exists")
                    continue
                if b <= len(lines) and block(lines, a, b) == want:
                    cites[key] = want
                    continue
                moved = relocate(lines, a, b, want)
                if moved:
                    new_key = cite_key(path, *moved)
                    renames[key] = new_key
                    cites[new_key] = want
                    report["relocated"].append(f"{rel}: {key} -> {new_key}")
                else:
                    drift.append(f"`{key}` changed")
                    cites[key] = want  # keep the old anchor so the drift stays visible
            if renames:  # one pass, so a cite moved onto another's old line is not renamed twice
                def rename(m):
                    key = cite_key(m.group(1), int(m.group(2)), int(m.group(3) or m.group(2)))
                    return f"`{renames[key]}`" if key in renames else m.group(0)
                text = CITE.sub(rename, text)

        if drift and status == "verified":
            text = STATUS.sub("status: stale", text, count=1)
            status = "stale"
            report["newly_stale"].append(rel)
        if status == "stale":
            reasons = drift or (old or {}).get("why", ["marked stale"])
            report["stale"].append((rel, reasons))
        report["broken"] += [f"{rel}: `{c}`" for c in broken]

        entry = {"card": digest(text), "cites": dict(sorted(cites.items())), "verified_date": vdate}
        if status == "stale":
            entry["why"] = drift or (old or {}).get("why", ["marked stale"])
        new_anchors[rel] = entry
        all_text.append(text)
        if write_files and text != read(f):
            write(f, text)

    corpus = "\n".join(all_text)
    report["uncovered"] = [p for p in packages(repo)
                           if not re.search(re.escape(p) + r"(?![A-Za-z0-9_-])", corpus)]

    if write_files:
        anchors_path.parent.mkdir(parents=True, exist_ok=True)
        write(anchors_path, json.dumps(new_anchors, indent=1, sort_keys=True) + "\n")
        write(map_root / "_status.md", status_page(report))
    report["healthy"] = not (report["stale"] or report["broken"] or report["uncovered"])
    return report


def status_page(r):
    out = ["---", "type: catalog", "description: Generated by _tools/heal.py; never hand-edit", "---", "",
           "# Map status", "",
           f"Generated {datetime.now():%Y-%m-%d %H:%M} by `python -I map/_tools/heal.py`. "
           "Heal per [CONTEXT.md](CONTEXT.md#healing).", ""]
    if not (r["stale"] or r["broken"] or r["uncovered"]):
        out.append("healthy: every card's citations match the code.")
    if r["stale"]:
        out += ["## Stale cards", ""]
        out += [f"- [{c}]({c}): " + "; ".join(why) for c, why in r["stale"]] + [""]
    if r["broken"]:
        out += ["## Broken citations", ""] + [f"- {b}" for b in r["broken"]] + [""]
    if r["uncovered"]:
        out += ["## Uncovered packages (no card names them)", ""] + [f"- `{p}`" for p in r["uncovered"]] + [""]
    if r["relocated"]:
        out += ["## Citations moved this run", ""] + [f"- {x}" for x in r["relocated"]] + [""]
    return "\n".join(out).rstrip() + "\n"


def regenerate(map_root):
    tools, py = map_root / "_tools", [sys.executable, "-I"]
    clusters = [d for d in (map_root / "objects").iterdir() if d.is_dir()] if (map_root / "objects").is_dir() else []
    if (map_root / "processes").is_dir():
        clusters.append(map_root / "processes")
    if clusters:
        subprocess.run(py + [str(tools / "index.py")] + [str(c) for c in clusters], check=False,
                       stdout=subprocess.DEVNULL)
    graph = map_root / "_graph.jsonl"
    before = graph.read_bytes() if graph.exists() else b""
    links = subprocess.run(py + [str(tools / "links.py"), str(map_root), "--graph", str(graph)],
                           capture_output=True, text=True, encoding="utf-8")
    if graph.read_bytes() != before or not (map_root / "viz.html").exists():
        subprocess.run(py + [str(tools / "viz.py"), str(graph)], check=False, stdout=subprocess.DEVNULL)
    return links.returncode == 0, links.stdout.strip()


def summary(r):
    lines = [f"relocated {len(r['relocated'])} citation(s); newly stale: {len(r['newly_stale'])}"]
    lines += [f"STALE {c}: " + "; ".join(why) for c, why in r["stale"]]
    lines += [f"BROKEN {b}" for b in r["broken"]]
    lines += [f"UNCOVERED {p}" for p in r["uncovered"]]
    return "\n".join(lines)


def run_hook(map_root, repo, stdin):
    try:
        event = json.loads(stdin or "{}")
    except ValueError:
        event = {}
    if event.get("stop_hook_active"):
        return None  # already asked once this stop; never wedge the session
    r = heal(map_root, repo)
    links_ok, links_out = regenerate(map_root)
    if r["healthy"] and links_ok:
        return None
    reason = ("The System map in map/ drifted from the code. Heal it before finishing: follow "
              "map/CONTEXT.md, section Healing (open map/_status.md, fix each listed card against "
              "its cited source, set status: verified with today's verified_date, then rerun "
              "`python -I map/_tools/heal.py` until it exits 0).\n" + summary(r))
    if not links_ok:
        reason += "\nBROKEN LINKS:\n" + links_out
    return json.dumps({"decision": "block", "reason": reason})


def main():
    args = sys.argv[1:]
    map_root = Path(__file__).resolve().parent.parent
    repo = map_root.parent
    if "--hook" in args:
        try:
            out = run_hook(map_root, repo, sys.stdin.read())
        except Exception as e:  # a broken healer must not trap the agent
            print(f"heal.py hook error: {e}", file=sys.stderr)
            return 0
        if out:
            print(out)
        return 0
    check = "--check" in args
    r = heal(map_root, repo, write_files=not check)
    links_ok = True
    if not check:
        links_ok, links_out = regenerate(map_root)
        print(links_out)
    print(summary(r))
    healthy = r["healthy"] and links_ok
    print("healthy" if healthy else "needs healing: see map/_status.md and map/CONTEXT.md#healing")
    return 0 if healthy else 1


if __name__ == "__main__":
    sys.exit(main())

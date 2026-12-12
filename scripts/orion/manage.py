"""Preview, apply or remove only the known Orion rules with revision checks."""
import argparse
from copy import deepcopy
import json
from pathlib import Path

from bench import Panel, cases
from rules import ANCHOR, RULES


def state(panel):
    routing = panel.call("routing")
    if (routing["pending"] or routing["active"] != routing["saved"] or
            routing["saved_revision"] != routing["active_revision"]):
        raise RuntimeError("unapplied changes in routing")
    return routing


def inspect(routing):
    rules = routing["active"]["rules"]
    names = [r["name"] for r in rules]
    if ANCHOR not in names or "yandex_services" not in names:
        raise RuntimeError("required base rules are absent")
    if names.index(ANCHOR) > names.index("yandex_services"):
        raise RuntimeError("unexpected base rule order")
    installed = []
    for rule in RULES:
        if rule["name"] in names:
            pos = names.index(rule["name"])
            if rules[pos] != rule:
                raise RuntimeError("preserving user edits to " + rule["name"])
            installed.append(rule)
    end = names.index(ANCHOR)
    if end < len(installed) or rules[end - len(installed):end] != installed:
        raise RuntimeError("unexpected Orion rule order")
    return installed


def preview(panel):
    # Compile with Go's real regex engine on the station, without running any actions.
    hits = 0
    dataset = cases(extended=True)
    for target, text in dataset:
        matches = [r for r in RULES if panel.call(
            "routing/preview", {"text": text, "rule": r})["matched"]]
        if len(matches) > 1 or (matches and matches[0]["route"] != target):
            raise RuntimeError("conflicting preview for: " + text)
        hits += bool(matches)
    print(f"Station preview passed: {hits}/{len(dataset)} match an Orion rule.")


def change(panel, routing, rule, add):
    expected = deepcopy(routing["active"])
    rules = expected["rules"]
    payload = {"expected_revision": routing["saved_revision"]}
    if add:
        anchor = next(i for i, old in enumerate(rules) if old["name"] == ANCHOR)
        rules.insert(anchor, rule)
        payload.update(action="upsert", rule=rule, before=ANCHOR)
    else:
        rules.remove(rule)
        payload.update(action="delete", name=rule["name"])
    result = panel.call("routing/rule", payload)
    latest = state(panel)
    if (result["status"] != "applied" or latest["active"] != expected or
            latest["active_revision"] != result["routing_revision"]):
        raise RuntimeError("unexpected routing state, inspect before continuing")
    print(payload["action"], rule["name"], latest["active_revision"], flush=True)
    return latest


def update(panel, install, snapshot):
    start = state(panel)
    installed = inspect(start)
    if install and installed != RULES[:len(installed)]:
        raise RuntimeError("incomplete profile, remove first")
    changes = RULES[len(installed):] if install else installed[::-1]
    if not changes:
        print("Already in requested state.")
        return
    if install:
        preview(panel)
    # Distinct filenames for every operation. This file may contain private prompts.
    with snapshot.open("x", encoding="utf-8") as out:
        json.dump(start, out, ensure_ascii=False, indent=2)
    latest = start
    done = []
    try:
        for rule in changes:
            latest = change(panel, latest, rule, install)
            done.append(rule)
    except Exception:
        # Never overwrite concurrent edits. The server verifies each expected_revision.
        if done and state(panel)["active_revision"] == latest["active_revision"]:
            for rule in reversed(done):
                latest = change(panel, latest, rule, not install)
        raise


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("host")
    parser.add_argument("action", choices=["preview", "install", "remove"])
    parser.add_argument("--snapshot", type=Path)
    args = parser.parse_args()
    client = Panel(args.host)
    if args.action == "preview":
        preview(client)
    else:
        if not args.snapshot:
            parser.error("--snapshot is required to save previous routing outside the repo")
        if args.snapshot.resolve().is_relative_to(Path(__file__).resolve().parents[2]):
            parser.error("keep snapshots outside the repository")
        update(client, args.action == "install", args.snapshot)

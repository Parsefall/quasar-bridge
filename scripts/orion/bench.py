"""Measure route decisions only. Never send a voice command or request an answer."""
import argparse
from collections import Counter
import csv
from http.client import HTTPConnection
from ipaddress import IPv4Address
import json
from math import ceil
from pathlib import Path
from statistics import median
import time

CASES = Path(__file__).with_name("cases.txt")
EXTRA = Path(__file__).with_name("extra.txt")


class Panel:
    def __init__(self, host, port=2704):
        ip = IPv4Address(host)
        if not (ip.is_loopback or ip.is_private) or ip.is_unspecified:
            raise ValueError("use a local station address")
        self.conn = HTTPConnection(str(ip), port, timeout=75)

    def call(self, endpoint, data=None):
        body = json.dumps(data, ensure_ascii=False).encode() if data is not None else None
        self.conn.request("GET" if body is None else "POST", "/diagnostics/api/" + endpoint,
                          body, {"Content-Type": "application/json"})
        response = self.conn.getresponse()
        raw = response.read()
        if response.status != 200:
            raise RuntimeError(f"{endpoint}: HTTP {response.status}")
        return json.loads(raw)


def cases(extended=False):
    files = [CASES, EXTRA] if extended else [CASES]
    pairs = [line.split(" ", 1) for file in files for line in file.read_text(encoding="utf-8").splitlines()
             if line and not line.startswith("#")]
    if len(set(text for _, text in pairs)) != len(pairs):
        raise ValueError("duplicate test phrase")
    return pairs


def summarize(rows):
    times = sorted(int(r["elapsed_ms"]) for r in rows if r["elapsed_ms"] != "")
    failures = [r for r in rows if r["source"] == "classifier_error" or
                r["route"] not in (r["expected"], "classify")]
    print(f'{len(rows)} samples, {len(failures)} mismatches/errors, '
          f'{sum(r["route"] == "classify" for r in rows)} unresolved')
    print(dict(Counter(r["source"] for r in rows)))
    if times:
        print(f'median {median(times):g} ms, p95 {times[ceil(.95 * len(times)) - 1]} ms, '
              f'total {sum(times)} ms')
    for r in failures:
        print(r["text"], "->", r["route"], r["source"], r["rule"])
    return len(failures)


def measure(panel, path, live, repeats=1, extended=False):
    status = panel.call("status")
    if status["home_assistant_enabled"] or status["mode"] != "hybrid":
        raise RuntimeError("expect hybrid mode without HA for this dataset")
    start = panel.call("routing")
    if start["pending"]:
        raise RuntimeError("unapplied changes")
    revision = start["active_revision"]
    rows = []
    with path.open("x", encoding="utf-8-sig", newline="") as out:
        writer = csv.DictWriter(out, fieldnames=["revision", "run", "text", "expected",
                                                  "route", "source", "rule", "elapsed_ms"])
        writer.writeheader()
        for i in range(repeats):
            for expected, text in cases(extended):
                data = {"text": text}
                if live:
                    result = panel.call("decide", data)
                else:
                    result = panel.call("route", data)["active"]
                    if result["route"] == "home":
                        result["route"] = "yandex"  # HA disabled in this profile
                row = dict(revision=revision, run=i + 1, text=text, expected=expected,
                           route=result["route"], source=result["source"],
                           rule=result.get("rule", ""), elapsed_ms=result.get("elapsed_ms", ""))
                writer.writerow(row)
                out.flush()
                rows.append(row)
                if len(rows) % 10 == 0:
                    print(f"{len(rows)} measured", flush=True)
                if len(rows) >= 3 and all(r["source"] == "classifier_error" for r in rows[-3:]):
                    raise RuntimeError("repeated classifier errors, stopped")
                time.sleep(.07)
    if panel.call("routing")["active_revision"] != revision:
        raise RuntimeError("routing changed during the test, discard results")
    return summarize(rows)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("host")
    parser.add_argument("output", type=Path)
    parser.add_argument("--live", action="store_true", help="allow classifier calls via /decide")
    parser.add_argument("--extended", action="store_true", help="include additional cases")
    parser.add_argument("--repeats", type=int, choices=range(1, 6), default=1)
    args = parser.parse_args()
    if args.output.resolve().is_relative_to(Path(__file__).resolve().parents[2]):
        parser.error("keep measurements outside the repository")
    errors = measure(Panel(args.host), args.output, args.live, args.repeats, args.extended)
    raise SystemExit(1 if errors else 0)

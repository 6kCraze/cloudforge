"""Recompute the published historical v0.6.0 summary without running a workload."""

import json
import math
import pathlib
import statistics
import sys
from datetime import datetime


ROOT = pathlib.Path(__file__).resolve().parent.parent / "benchmarks" / "v060"


def timestamp(value):
    if not value:
        return None
    return datetime.fromisoformat(value.replace("Z", "+00:00"))


def distribution(values):
    values = sorted(values)
    if not values:
        return None, None
    return statistics.median(values), values[math.ceil(0.95 * len(values)) - 1]


def report(name):
    directory = ROOT / name
    manifest = json.loads((directory / "run-manifest.json").read_text(encoding="utf-8"))
    fixtures = json.loads((directory / "fixtures.json").read_text(encoding="utf-8"))
    jobs = manifest["jobs"]
    if manifest["engine_commit"] != "c28942c02eae650466799ed840db98ebae552af3":
        raise ValueError(f"{name}: wrong release engine")
    if len(jobs) != manifest["expected_images"] or len(fixtures) != len(jobs):
        raise ValueError(f"{name}: fixture/job count mismatch")
    if len({j["id"] for j in jobs}) != len(jobs):
        raise ValueError(f"{name}: duplicate job ID")
    succeeded = [j for j in jobs if j["status"] == "succeeded"]
    if len(succeeded) != len(jobs) or not all(j["output_verified"] for j in succeeded):
        raise ValueError(f"{name}: incomplete or unverified output")
    elapsed = manifest["elapsed_ms"]
    if elapsed <= 0:
        raise ValueError(f"{name}: invalid timing window")
    latency = []
    waiting = []
    for j in jobs:
        created, started, completed = map(timestamp, (j["created_at"], j["started_at"], j["completed_at"]))
        if not created or not started or not completed or not created <= started <= completed:
            raise ValueError(f"{name}: invalid job timestamps")
        latency.append((completed - created).total_seconds() * 1000)
        waiting.append((started - created).total_seconds() * 1000)
    median, p95 = distribution(latency)
    wait_median, wait_p95 = distribution(waiting)
    return {
        "run": name,
        "jobs": len(jobs),
        "workers": manifest["requested_workers"],
        "successful_jobs_per_second": round(len(succeeded) / (elapsed / 1000), 6),
        "batch_ms": round(elapsed, 4),
        "job_latency_median_ms": round(median, 4),
        "job_latency_p95_ms": round(p95, 4),
        "preclaim_median_ms": round(wait_median, 4),
        "preclaim_p95_ms": round(wait_p95, 4),
        "failed": len(jobs) - len(succeeded),
        "retried_jobs": sum(j["attempt_count"] > 1 for j in jobs),
    }


def main():
    if sys.argv[1:]:
        raise SystemExit("No arguments needed; reads the four committed v0.6.0 evidence folders")
    for name in ("10x1", "10x2", "25x1", "25x2"):
        print(json.dumps(report(name), sort_keys=True))


if __name__ == "__main__":
    main()

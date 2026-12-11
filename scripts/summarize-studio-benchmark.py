"""Validate and summarize opt-in Studio measurements without starting services."""

import json
import pathlib
import statistics
import sys


def summary(values):
    ordered = sorted(values)
    return {"n": len(values), "median": statistics.median(ordered), "min": ordered[0], "max": ordered[-1], "cv": statistics.pstdev(values) / statistics.mean(values) if len(values) > 1 else None}


def p95(values):
    values = sorted(values)
    return values[(95 * len(values) + 99) // 100 - 1]


def main(directory):
    root = pathlib.Path(directory)
    manifest = json.loads((root / "manifest.json").read_text(encoding="utf-8-sig"))
    repetitions = manifest["repetitions_per_worker"]
    images = manifest["images"]
    if repetitions < 1 or repetitions > 3 or images not in (10, 25):
        raise ValueError("unsupported manifest")
    runs = {1: [], 2: []}
    fixture_hashes = None
    output_hashes = None
    for workers in runs:
        for n in range(1, repetitions + 1):
            item = json.loads((root / f"workers-{workers}-run-{n}.json").read_text(encoding="utf-8"))
            if item["profile"] != "studio-native-thumbnail-inprocess" or item["workers"] != workers or item["images"] != images:
                raise ValueError("profile or workload changed")
            if item["engine_commit"] != manifest["commit"] or item["source_dirty"] != manifest["source_dirty"]:
                raise ValueError("source identity changed during comparison")
            if len(item["jobs"]) != images or item["succeeded"] != images or item["failed"] or item["retried_jobs"]:
                raise ValueError("incomplete or retried run")
            if any(job["status"] != "succeeded" or job["attempt_count"] != 1 or not job["output_sha256"] for job in item["jobs"]):
                raise ValueError("unverified output or attempt")
            if fixture_hashes is None:
                fixture_hashes = item["fixture_sha256"]
            elif item["fixture_sha256"] != fixture_hashes:
                raise ValueError("fixture hash drift")
            hashes = [job["output_sha256"] for job in item["jobs"]]
            if output_hashes is None:
                output_hashes = hashes
            elif hashes != output_hashes:
                raise ValueError("output hash drift")
            runs[workers].append(item)
    output = {"profile": manifest["profile"], "commit": manifest["commit"], "source_dirty": manifest["source_dirty"], "images": images, "repetitions_per_worker": repetitions, "caveat": "In-process test harness; unlike the historical v0.6.0 separate-process benchmark. Per-service CPU and memory unavailable."}
    for workers, entries in runs.items():
        output[f"workers_{workers}"] = {
            "throughput_jobs_per_second": summary([entry["successful_jobs_per_second"] for entry in entries]),
            "batch_ms": summary([entry["elapsed_ms"] for entry in entries]),
            "job_latency_median_ms": summary([statistics.median(job["latency_ms"] for job in entry["jobs"]) for entry in entries]),
            "job_latency_p95_ms": summary([p95([job["latency_ms"] for job in entry["jobs"]]) for entry in entries]),
            "preclaim_wait_median_ms": summary([statistics.median(job["preclaim_ms"] for job in entry["jobs"]) for entry in entries]),
            "preclaim_wait_p95_ms": summary([p95([job["preclaim_ms"] for job in entry["jobs"]]) for entry in entries]),
            "worker_distribution": [{worker: sum(job["worker"] == worker for job in entry["jobs"]) for worker in sorted({job["worker"] for job in entry["jobs"]})} for entry in entries],
        }
    ratio = output["workers_2"]["throughput_jobs_per_second"]["median"] / output["workers_1"]["throughput_jobs_per_second"]["median"]
    output["observed_median_throughput_ratio"] = ratio
    output["predefined_comparison_gate_met"] = bool(not manifest["source_dirty"] and repetitions >= 3 and ratio >= 1.2 and all(v["throughput_jobs_per_second"]["cv"] <= 0.15 for v in (output["workers_1"], output["workers_2"])))
    print(json.dumps(output, indent=2, sort_keys=True))


if __name__ == "__main__":
    if len(sys.argv) != 2:
        raise SystemExit("usage: py -3 scripts/summarize-studio-benchmark.py <measurement-directory>")
    main(sys.argv[1])

# Benchmarks

Run on Linux with the Go version in [`go.mod`](../go.mod), Node 24+ and Python 3. Each end-to-end trial starts fresh SQLite storage, a TLS coordinator and two independent worker processes on the same host. All final sums are checked; failures abort instead of reporting incorrect workloads as successes.

```sh
go build -mod=readonly -o parallax-runtime .
python3 benchmarks/run.py --runtime ./parallax-runtime --out ./benchmark-report.json
```

Use repeatable scenarios with `--scenario`, `--repetitions`, `--jobs`, `--limit`, `--interval-ms` and `--poll-ms`. The default scenarios run three trials each.

| Scenario | Control |
| --- | --- |
| local | All jobs pinned to one worker; no relocation |
| manual | Move half the jobs at the first 20% progress sample |
| restart | Kill the source at the same progress threshold and restart jobs from immutable input on the other worker |
| round-robin | Initial placement alternates workers |
| capacity | Initial placement uses measured headroom and backlog |
| auto | Start on one worker and let the scheduler relocate jobs |
| drain | SIGTERM the source and wait for graceful evacuation |
| recovery | SIGKILL the source and wait for automatic heartbeat-based recovery |

The default `--limit 20000` means 200 bounded steps per job. Increase it if the workload completes before an intervention or before the scheduler gathers its required samples. The auto and capacity scenarios require suitable host headroom. The recovery scenario includes the 30-second heartbeat lease.

```sh
python3 benchmarks/run.py --runtime ./parallax-runtime --scenario auto --scenario drain --scenario recovery --repetitions 1
go test -mod=readonly -run '^$' -bench . -benchmem ./integration ./src/store
```

The Go microbenchmarks cover one Wasm step, destination restoration, JS/TS/Python interpreter startup and execution, a direct Wasm batch versus fresh checkpoint/restore instances, and durable SQLite/blob commits at 1 KiB, 64 KiB and 1 MiB. The direct and checkpointed Wasm batch microbenchmarks do not perform durable storage or network requests. The durable commit benchmark measures the storage API, including validation and fsync, not standalone disk throughput.

## Measures

The JSON report retains each repetition, completion latency samples, nearest-rank p50/p95/p99 latency, throughput, final owner distribution, wasted committed steps in the restart baseline, migration counts, initial resource observations, binary hash and environment parameters.

Preparing, ownership commit, activation dispatch and first destination commit use durable coordinator transition timestamps. Prepare-to-dispatch is a proxy for the safe-point pause; prepare-to-first-commit includes the first resumed step and checkpoint. It is not an instruction-level downtime measurement. Recovery additionally measures failure-to-first-destination-commit. Completion latency is observed at the configured polling resolution. Timestamp fields are recorded inside transactions, before their commit completes. The fixed batch guest has a 12-byte checkpoint; the harness does not yet instrument actual network bytes or per-phase transfer bandwidth.

## Local results

The following are preliminary local measurements, not a cross-host or production performance claim. Two placement repetitions and one lifecycle repetition used three processes on the same Linux amd64 host over loopback TLS. The placement trials used three jobs of 120 steps each, a 15 ms worker poll interval and 25 ms measurement polling. The lifecycle trials used two jobs with the same limits.

| Scenario | Median elapsed | Migrations per run |
| --- | ---: | ---: |
| Local | 7.09 s | 0 |
| Manual | 5.23 s | 1 |
| Restart | 8.86 s | 0 |
| Round-robin | 4.78 s | 0 |
| Capacity | 4.74 s | 0 |
| Automatic | 4.26 s | 2 |

The automatic case started with all jobs on one worker; round-robin and capacity started balanced. The restart baseline intentionally abandoned committed source progress. These limited measurements suggest redistribution helps this deliberately skewed workload, not that the policy is generally better than other schedulers. Polling delay is part of the elapsed time.

Drain completed both workloads in 4.50 s, with two migrations. Forced process termination recovered both in 34.80 s, including the heartbeat expiry. Both scenarios preserved the correct final computation.

The microbenchmarks measured roughly 0.063 ms per direct 10-step Wasm batch versus 0.834 ms with new checkpoint/restore instances; durable 1 KiB, 64 KiB and 1 MiB commits measured approximately 0.65 ms, 1.19 ms and 8.97 ms respectively. These are short 100 ms benchmark runs, not statistically robust estimates.

Raw reports: [placement](results/local-placement.json), [drain/recovery](results/local-lifecycle.json), [microbenchmarks](results/local-microbench.txt). The report identifies the measured binary rather than asserting every future build will have the same performance. Repeat on independent hosts, with different checkpoint sizes, guest costs, bandwidth, latency, packet loss and CPU pressure before making broader conclusions.

## Independent-host runs

Start with the [SSH harness setup](../README.md#cross-host-validation), including a coordinator on a third machine and two fresh worker IDs. Use a dedicated coordinator without automatic relocation during comparisons. Use the same build on all hosts and record hardware, storage, and network configuration alongside each report.

Add these options to the harness invocation for paired Wasm runs:

```sh
--coordinator-ssh user@coordinator \
--workload wasm --mode uninterrupted --mode handoff --repetitions 10 \
--measure-worker-links --network-profile 'unshaped; record measured RTT and bandwidth'
```

For scripts, select `javascript`, `typescript`, `python` and `python-bundle` with repeated `--workload` flags; packaged Python also needs `--python-version` (the exact target interpreter version). Use `--native-sandbox-image` or `--allow-native-guest` for the repository's trusted scripts. On separate runs, vary `--step-items` and `--checkpoint-padding` to change checkpoint frequency and size. These options do not change the compiled Wasm workload.

Repeat the same workload/placement matrix on dedicated test links shaped for bandwidth, delay and loss. Apply shaping on those test links outside the harness, then record actual settings and measured RTT in `--network-profile`. For a bounded destination disconnect, use `--partition-ms 1500` on a separate handoff run. The relay closes destination-to-coordinator connections and blocks new ones while the source reaches a durable safe point, then reopens the link after the requested preparation interval. Use a coordinator preparation timeout longer than that interval. The relay requires Python 3 on the remote worker and carries TLS through unchanged.

The report retains per-trial final correctness checks, machine fingerprints, runtime binary hashes, durable phase timestamps, and median, p95 and range with sample counts. It records deltas for the coordinator's commit attempts, total attempt time and logical checkpoint bytes; those counters cover the whole coordinator, so run trials without unrelated jobs. With `--measure-worker-links`, it also records relayed TLS payload bytes by worker and direction, including handshakes and background heartbeat traffic. It does not count lower-level packet overhead or retransmissions. Prepare-to-ownership includes destination restore plus protocol and storage delays; handoff observation time includes polling. Neither is an isolated interpreter restore benchmark.

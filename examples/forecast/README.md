# Forecast

**"When will it ship?" answered with odds instead of a guess.**

Give Forecast a plan with best, likely, and worst estimates for each task. It plays the project out a million times across your cluster and tells you how likely each finish date is.

```text
Simulation 1 finished on node-a
Simulation 2 finished on node-b
Simulation 3 finished on node-a
Simulation 4 finished on node-b

6 tasks, 1000000 simulated projects

  50% chance of finishing within 37 working days
  80% chance of finishing within 41 working days
  95% chance of finishing within 46 working days
```

## Run it

You also need the Go version from [`go.mod`](../../go.mod). [Start the example cluster](../README.md#start-a-local-cluster), then from the repository root:

```sh
go run ./examples/forecast
```

Use your own plan, or run more simulations:

```sh
go run ./examples/forecast -plan my-plan.json -jobs 8
```

Estimates are in working days:

```json
[
  {"name": "Design review", "best": 2, "likely": 3, "worst": 6},
  {"name": "Billing API", "best": 5, "likely": 8, "worst": 20}
]
```

## How it works

- [`main.go`](main.go) submits several jobs at once, lets the coordinator spread them over the workers, and merges the results using the [Go SDK](../../sdk/go/).
- [`simulate.js`](simulate.js) runs on the workers. Each job gets its own random seed and saves progress every 10,000 trials.

The guest is JavaScript because Parallax runs WebAssembly, JavaScript, TypeScript, and Python guests; Go is supported for clients. The model assumes that tasks happen one after another and that their durations are independent.

Run the tests with `go test ./examples/forecast` and `node --test examples/forecast/simulate.test.mjs`.

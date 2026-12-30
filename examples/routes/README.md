# Routes

**Shorter delivery rounds, without babysitting the solver.**

Routes takes a list of stops and searches for a short round trip from the depot. It uses simulated annealing, which can run for as long as you let it. On Parallax you can move that search to another machine partway through and get exactly the same answer.

```text
Planning 24 deliveries on node-a
Moving to node-b after checkpoint 3
Finished on node-b after 30 checkpoints

Original order   365.6 km
Optimised route  134.6 km (63% shorter)

Depot > Mill > Gardens > Hotel > Foundry > Museum > Station > Chapel > ... > Clinic > Depot
```

## Run it

[Start the example cluster](../README.md#start-a-local-cluster), then from the repository root:

```sh
cd examples/routes
npm install
node main.ts
```

Try your own stops, a longer search, or moving the job while it runs:

```sh
node main.ts my-stops.json --iterations 2000000
node main.ts --node node-a --move-to node-b
```

Stops are a JSON array with the depot first. Coordinates are in kilometres:

```json
[
  {"name": "Depot", "x": 15, "y": 15},
  {"name": "Harbour", "x": 3.2, "y": 21.7}
]
```

## How it works

- [`main.ts`](main.ts) deploys the guest, submits the stops, and prints the route using the [TypeScript SDK](../../sdk/typescript/).
- [`optimize.ts`](optimize.ts) runs on the worker, trying 20,000 changes per checkpoint. The checkpoint includes the random number generator, which is why moving the job doesn't change the result.

Distances are straight lines, not roads. The search finds good routes but doesn't prove they are the shortest.

Run the tests with `npm test`.

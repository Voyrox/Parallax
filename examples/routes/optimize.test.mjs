import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { distance, step } from './optimize.ts';

const stops = JSON.parse(readFileSync(new URL('stops.json', import.meta.url), 'utf8'));

function run(input) {
    let state = null;
    for (;;) {
        // Each step starts from serialised state, as it does after a migration.
        const out = JSON.parse(JSON.stringify(step(state, input)));
        if (out.done) return out.result;
        state = out.state;
    }
}

test('finds a shorter route that visits every stop once from the depot', () => {
    const input = { stops, iterations: 100_000, seed: 42 };
    const result = run(input);
    assert.equal(result.order[0], 0);
    assert.deepEqual([...result.order].sort((a, b) => a - b), stops.map((_, i) => i));
    assert.equal(result.distance, distance(stops, result.order));
    assert.ok(result.distance < result.before / 2, `${result.distance} vs ${result.before}`);
    assert.deepEqual(run(input), result);
});

test('solves a square and rejects routes that are too short', () => {
    const square = [[0, 0], [1, 1], [1, 0], [0, 1]].map(([x, y]) => ({ name: '', x, y }));
    assert.equal(run({ stops: square, iterations: 1000, seed: 1 }).distance, 4);
    assert.throws(() => step(null, { stops: square.slice(1), iterations: 1, seed: 1 }));
});

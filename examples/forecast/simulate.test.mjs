import { test } from 'node:test';
import assert from 'node:assert/strict';
import { step } from './simulate.js';

function run(input) {
    let state = null;
    for (;;) {
        // Each step starts from serialised state, as it does after a migration.
        const out = JSON.parse(JSON.stringify(step(state, input)));
        if (out.done) return out.result;
        state = out.state;
    }
}

test('counts every trial within the possible range', () => {
    const input = { tasks: [{ best: 1, likely: 2, worst: 6 }, { best: 2, likely: 2, worst: 2 }], trials: 25_000, seed: 1 };
    const days = run(input);
    assert.equal(Object.values(days).reduce((a, b) => a + b), 25_000);
    assert.ok(Object.keys(days).every(day => day >= 3 && day <= 8));
    const mean = Object.entries(days).reduce((sum, [day, count]) => sum + day * count, 0) / 25_000;
    assert.ok(Math.abs(mean - 5.5) < 0.1, `mean ${mean}`); // (1+2+6)/3 + 2, plus about half a day of rounding up.
    assert.deepEqual(run(input), days);
});

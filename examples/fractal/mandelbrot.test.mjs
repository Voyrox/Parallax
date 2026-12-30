import { test } from 'node:test';
import assert from 'node:assert/strict';
import { inflateSync } from 'node:zlib';
import { step } from './mandelbrot.js';
import { encode, palette } from './png.mjs';

const input = { width: 30, height: 20, centerX: -0.5, centerY: 0, span: 3, maxIterations: 100 };

function render() {
    let state = null;
    for (;;) {
        // Each step starts from serialised state, as it does after a migration.
        const out = JSON.parse(JSON.stringify(step(state, input)));
        if (out.done) return out.result.map(row => Buffer.from(row, 'base64'));
        state = out.state;
    }
}

test('renders every row across checkpoints', () => {
    const rows = render();
    assert.equal(rows.length, 20);
    assert.ok(rows.every(row => row.length === 30));
    assert.equal(rows[10][15], 0); // -0.5 + 0i is inside the set.
    assert.ok(rows[0][0] > 0);
    assert.throws(() => step(null, { ...input, width: 100_000 }));
});

test('encodes a palette PNG', () => {
    const rows = render();
    const png = encode(rows, palette);
    assert.equal(png.toString('latin1', 1, 4), 'PNG');
    assert.deepEqual([png.readUInt32BE(16), png.readUInt32BE(20)], [30, 20]);
    const at = png.indexOf('IDAT');
    assert.equal(inflateSync(png.subarray(at + 4, at + 4 + png.readUInt32BE(at - 4))).length, 20 * 31);
});

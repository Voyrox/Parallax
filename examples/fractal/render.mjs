import { readFile, writeFile } from 'node:fs/promises';
import { parseArgs } from 'node:util';
import { Parallax } from '@voyrox/parallax-sdk';
import { encode, palette } from './png.mjs';

const { values, positionals } = parseArgs({
    allowPositionals: true,
    options: { node: { type: 'string' }, 'move-to': { type: 'string' } },
});
const { PARALLAX_URL, PARALLAX_TOKEN } = process.env;
if (!PARALLAX_URL || !PARALLAX_TOKEN) throw new Error('Set PARALLAX_URL and PARALLAX_TOKEN; see examples/README.md');

const input = { width: 600, height: 400, centerX: -0.7453, centerY: 0.1127, span: 0.012, maxIterations: 1000 };
const parallax = await Parallax.connect({ origin: PARALLAX_URL, token: PARALLAX_TOKEN });
const module = await parallax.modules.deploy('fractal', 'javascript', await readFile(new URL('mandelbrot.js', import.meta.url)));
const job = await parallax.run(module.digest, input, { target: values.node });
console.log(`Rendering ${input.width}x${input.height} on ${job.owner}`);

if (values['move-to']) {
    while (!job.terminal && job.sequence < 10) {
        await new Promise(resolve => setTimeout(resolve, 100));
        await job.refresh();
    }
    const checkpoint = job.sequence;
    await job.migrate(values['move-to']);
    console.log(`Moving to ${values['move-to']} after checkpoint ${checkpoint}`);
}

const finished = await job.wait({ intervalMs: 250 });
const rows = finished.result().map(row => Buffer.from(row, 'base64'));
const file = positionals[0] ?? 'mandelbrot.png';
await writeFile(file, encode(rows, palette));
console.log(`Finished on ${finished.owner} after ${finished.sequence} checkpoints; saved ${file}`);

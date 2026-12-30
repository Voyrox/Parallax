import { readFile } from 'node:fs/promises';
import { parseArgs } from 'node:util';
import { Parallax } from '@voyrox/parallax-sdk';
import type { Result, Stop } from './optimize.ts';

const { values, positionals } = parseArgs({
    allowPositionals: true,
    options: { node: { type: 'string' }, 'move-to': { type: 'string' }, iterations: { type: 'string', default: '600000' } },
});
const { PARALLAX_URL, PARALLAX_TOKEN } = process.env;
if (!PARALLAX_URL || !PARALLAX_TOKEN) throw new Error('Set PARALLAX_URL and PARALLAX_TOKEN; see examples/README.md');

const file = positionals[0] ?? new URL('stops.json', import.meta.url);
const stops = JSON.parse(await readFile(file, 'utf8')) as Stop[];

const parallax = await Parallax.connect({ origin: PARALLAX_URL, token: PARALLAX_TOKEN });
const module = await parallax.modules.deploy('routes', 'typescript', await readFile(new URL('optimize.ts', import.meta.url)));
const job = await parallax.run(module.digest, { stops, iterations: Number(values.iterations), seed: 42 }, { target: values.node });
console.log(`Planning ${stops.length - 1} deliveries on ${job.owner}`);

if (values['move-to']) {
    while (!job.terminal && job.sequence < 3) {
        await new Promise(resolve => setTimeout(resolve, 100));
        await job.refresh();
    }
    const checkpoint = job.sequence;
    await job.migrate(values['move-to']);
    console.log(`Moving to ${values['move-to']} after checkpoint ${checkpoint}`);
}

const finished = await job.wait({ intervalMs: 250 });
const route = finished.result<Result>()!;
console.log(`Finished on ${finished.owner} after ${finished.sequence} checkpoints\n`);
console.log(`Original order   ${route.before.toFixed(1)} km`);
console.log(`Optimised route  ${route.distance.toFixed(1)} km (${Math.round((1 - route.distance / route.before) * 100)}% shorter)\n`);
console.log([...route.order, 0].map(i => stops[i].name).join(' > '));

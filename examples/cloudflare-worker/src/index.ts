import { APIError, Parallax, type Job } from '../../../sdk/typescript/client.ts';

type Env = {
    PARALLAX_URL: string;
    PARALLAX_TOKEN: string;
    GATEWAY_TOKEN: string;
    PARALLAX_MODULE: string;
};

const headers = {'Cache-Control': 'no-store'};
const json = (value: unknown, status = 200) => Response.json(value, {status, headers});

async function authorized(request: Request, token: string) {
    if (!token || token.length < 32) return false;
    const actual = request.headers.get('Authorization') || '';
    if (actual.length > 4096) return false;
    const encoder = new TextEncoder();
    const [a, b] = await Promise.all([
        crypto.subtle.digest('SHA-256', encoder.encode(actual)),
        crypto.subtle.digest('SHA-256', encoder.encode('Bearer ' + token)),
    ]);
    const left = new Uint8Array(a);
    const right = new Uint8Array(b);
    let mismatch = 0;
    for (let i = 0; i < left.length; i++) mismatch |= left[i] ^ right[i];
    return mismatch === 0;
}

async function input(request: Request) {
    const reader = request.body?.getReader();
    if (!reader) throw new Error('Missing body');
    const chunks: Uint8Array[] = [];
    let size = 0;
    try {
        for (;;) {
            const {done, value} = await reader.read();
            if (done) break;
            size += value.length;
            if (size > 4096) {
                await reader.cancel();
                throw new Error('Body too large');
            }
            chunks.push(value);
        }
    } finally {
        reader.releaseLock();
    }
    const bytes = new Uint8Array(size);
    let offset = 0;
    for (const chunk of chunks) {
        bytes.set(chunk, offset);
        offset += chunk.length;
    }
    const data = JSON.parse(new TextDecoder().decode(bytes));
    if (!data || !Number.isSafeInteger(data.limit) || data.limit < 1 || data.limit > 100000) {
        throw new Error('limit must be an integer between 1 and 100000');
    }
    return {limit: data.limit};
}

function view(job: Job) {
    return {
        id: job.id,
        status: job.status,
        owner: job.owner,
        generation: job.generation,
        sequence: job.sequence,
        ...(job.status === 'completed' ? {result: job.result()} : {}),
        ...(job.status === 'failed' ? {error: 'Workload failed'} : {}),
    };
}

export default {
    async fetch(request: Request, env: Env): Promise<Response> {
        if (!await authorized(request, env.GATEWAY_TOKEN)) return json({error: 'Unauthorized'}, 401);
        try {
            if (!/^[a-f0-9]{64}$/.test(env.PARALLAX_MODULE)) return json({error: "Parallax module digest not configured"}, 503);
            const client = await Parallax.connect({
                origin: env.PARALLAX_URL,
                token: env.PARALLAX_TOKEN,
            });
            const path = new URL(request.url).pathname;
            if (request.method === 'POST' && path === '/jobs') {
                let body;
                try { body = await input(request); }
                catch { return json({error: 'Invalid input'}, 400); }
                const job = await client.run(env.PARALLAX_MODULE, body);
                return json(view(job), 202);
            }
            const match = /^\/jobs\/([a-zA-Z0-9_-]{1,128})$/.exec(path);
            if (request.method === 'GET' && match) {
                const job = await client.jobs.get(match[1]);
                if (job.module !== env.PARALLAX_MODULE) return json({error: "Not found"}, 404);
                return json(view(job));
            }
            return json({error: 'Not found'}, 404);
        } catch (error) {
            if (error instanceof APIError && error.status === 404) return json({error: 'Not found'}, 404);
            return json({error: 'Parallax unavailable'}, 502);
        }
    },
};

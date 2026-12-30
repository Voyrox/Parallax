import {test} from 'node:test';
import assert from 'node:assert/strict';
import {Parallax, APIError, decodeResult, decodeResultBytes} from './client.ts';

test('connect validates origin and credentials', async () => {
    await assert.rejects(() => Parallax.connect({origin: 'http://runtime.example.com', token: 'secret'}));
    await assert.rejects(() => Parallax.connect({origin: 'https://runtime.example.com/path', token: 'secret'}));
    await assert.rejects(() => Parallax.connect({origin: 'https://runtime.example.com', token: ''}));
});

test('run migrates and waits through a job handle', async () => {
    const calls = [];
    let polls = 0;
    const client = await Parallax.connect({
        origin: 'https://runtime.example.com',
        token: 'secret',
        fetch: async (url, options) => {
            calls.push([url, options.method ?? 'GET', options.body]);
            if (url.endsWith('/v1/jobs') && options.method === 'POST') {
                return Response.json({id: 'job-1', module: 'batch-ts', owner: 'node-a', generation: 1, sequence: 0, status: 'running'});
            }
            if (url.endsWith('/v1/jobs/job-1/migrations')) {
                return Response.json({id: 'job-1', module: 'batch-ts', owner: 'node-a', generation: 1, sequence: 0, status: 'running', target: 'node-b'});
            }
            if (url.endsWith('/v1/jobs/job-1')) {
                polls++;
                if (polls < 2) return Response.json({id: 'job-1', module: 'batch-ts', owner: 'node-a', generation: 1, sequence: 3, status: 'running', target: 'node-b'});
                return Response.json({id: 'job-1', module: 'batch-ts', owner: 'node-b', generation: 2, sequence: 4, status: 'completed', result: Buffer.from(JSON.stringify(200010000)).toString('base64')});
            }
            throw new Error('unexpected ' + url);
        },
    });

    const updates = [];
    const job = await client.run('batch-ts', {limit: 20000}, {target: 'node-a'});
    job.on('update', snapshot => updates.push([snapshot.status, snapshot.owner, snapshot.generation]));

    await job.migrate('node-b');
    const completed = await job.wait({intervalMs: 1});

    assert.equal(completed.status, 'completed');
    assert.equal(completed.owner, 'node-b');
    assert.equal(completed.generation, 2);
    assert.equal(completed.result(), 200010000);
    assert.deepEqual(updates.at(-1), ['completed', 'node-b', 2]);

    const submit = JSON.parse(calls[0][2]);
    assert.deepEqual(JSON.parse(Buffer.from(submit.input, 'base64').toString()), {limit: 20000});
    assert.equal(submit.node, 'node-a');
    assert.equal(JSON.parse(calls[1][2]).target, 'node-b');
});

test('jobs.get exposes snapshot decoding and resource helpers', async () => {
    const calls = [];
    const client = await Parallax.connect({
        origin: 'https://runtime.example.com',
        token: 'secret',
        fetch: async (url, options) => {
            calls.push([url, options.method ?? 'GET']);
            if (url.endsWith('/v1/auth/me')) return Response.json({role: 'operator', sub: 'local'});
            if (url.endsWith('/v1/nodes')) return Response.json([{id: 'node-a', online: true, draining: false, last_seen: 'now'}]);
            if (url.endsWith('/v1/jobs/job-1')) return Response.json({id: 'job-1', module: 'batch-wasm', owner: 'node-a', generation: 1, sequence: 1, status: 'completed', result: Buffer.from([0, 255, 123]).toString('base64')});
            throw new Error('unexpected ' + url);
        },
    });

    const job = await client.jobs.get('job-1');
    assert.deepEqual([...job.resultBytes()], [0, 255, 123]);
    assert.equal((await client.whoami()).sub, 'local');
    assert.equal((await client.workers.list())[0].id, 'node-a');
    assert.deepEqual(calls.map(c => c[0]), [
        'https://runtime.example.com/v1/jobs/job-1',
        'https://runtime.example.com/v1/auth/me',
        'https://runtime.example.com/v1/nodes',
    ]);
});

test('submitBytes preserves binary payloads and decodeResult remains available', async () => {
    const bytes = Uint8Array.of(0, 255, 123, 128);
    const client = await Parallax.connect({
        origin: 'https://runtime.example.com',
        token: 'secret',
        fetch: async (url, options) => {
            assert.equal(url, 'https://runtime.example.com/v1/jobs');
            assert.equal(options.method, 'POST');
            const payload = JSON.parse(options.body);
            assert.deepEqual(Uint8Array.from(Buffer.from(payload.input, 'base64')), bytes);
            return Response.json({id: 'abc', module: 'batch-wasm', owner: 'node-a', generation: 1, sequence: 0, status: 'completed', result: payload.input});
        },
    });
    const job = await client.jobs.submitBytes('batch-wasm', bytes, {target: 'node-a'});
    assert.deepEqual([...decodeResultBytes(job)], [...bytes]);
    assert.equal(decodeResult({result: Buffer.from('125').toString('base64')}), 125);
});

test('concurrent requests exchange a refresh secret once and send only the access token to jobs', async () => {
    const calls = [];
    let rejectRenewal = false;
    let expiresIn = 60;
    const client = await Parallax.connect({
        origin: 'https://runtime.example.com',
        refreshToken: 'session',
        fetch: async (url, options) => {
            calls.push([new URL(url).pathname, options.headers.Authorization]);
            if (url.endsWith('/auth/renew')) {
                if (rejectRenewal) return new Response('', {status: 401});
                return Response.json({token: 'access', expires_at: Date.now() / 1000 + expiresIn});
            }
            return Response.json({id: 'abc', module: 'batch', owner: 'node-a', generation: 1, sequence: 0, status: 'running'});
        },
    });

    await Promise.all([client.jobs.get('a'), client.jobs.get('b')]);
    assert.deepEqual(calls, [
        ['/v1/auth/renew', 'Bearer session'],
        ['/v1/jobs/a', 'Bearer access'],
        ['/v1/jobs/b', 'Bearer access'],
    ]);

    calls.length = 0;
    expiresIn = 10;
    rejectRenewal = false;
    const refreshSoon = await Parallax.connect({
        origin: 'https://runtime.example.com',
        refreshToken: 'session',
        fetch: async (url, options) => {
            calls.push([new URL(url).pathname, options.headers.Authorization]);
            if (!url.endsWith('/auth/renew')) return Response.json({id: 'abc', module: 'batch', owner: 'node-a', generation: 1, sequence: 0, status: 'running'});
            if (rejectRenewal) return new Response('', {status: 401});
            return Response.json({token: 'access', expires_at: Date.now() / 1000 + expiresIn});
        },
    });
    await refreshSoon.jobs.get('a');
    rejectRenewal = true;
    await assert.rejects(refreshSoon.jobs.get('b'), error => error instanceof APIError && error.status === 401);
    assert.deepEqual(calls, [
        ['/v1/auth/renew', 'Bearer session'],
        ['/v1/jobs/a', 'Bearer access'],
        ['/v1/auth/renew', 'Bearer session'],
    ]);
});

test('compatibility aliases keep the original wire behavior', async () => {
    const client = new Parallax('https://runtime.example.com', 'secret', async (url, options) => {
        if (url.endsWith('/v1/jobs') && options.method === 'POST') {
            return Response.json({id: 'abc', module: 'batch', owner: 'node-a', generation: 1, sequence: 0, status: 'completed', result: Buffer.from('125').toString('base64')});
        }
        if (url.endsWith('/v1/nodes')) return Response.json([{id: 'node-a', online: true, draining: false, last_seen: 'now'}]);
        return Response.json({id: 'abc', module: 'batch', owner: 'node-a', generation: 1, sequence: 0, status: 'completed', result: Buffer.from('125').toString('base64')});
    });
    const submitted = await client.submit('batch', {limit: 1});
    assert.equal(submitted.id, 'abc');
    assert.equal(decodeResult(submitted), 125);
    assert.equal((await client.job('abc')).status, 'completed');
    assert.equal((await client.nodes())[0].id, 'node-a');
});

test('APIError exposes status and wait rejects failed jobs', async () => {
    const bad = await Parallax.connect({
        origin: 'https://runtime.example.com',
        token: 'secret',
        fetch: async () => new Response('', {status: 403}),
    });
    await assert.rejects(bad.jobs.get('abc'), error => error instanceof APIError && error.status === 403);

    let polls = 0;
    const failing = await Parallax.connect({
        origin: 'https://runtime.example.com',
        token: 'secret',
        fetch: async (url, options) => {
            if (url.endsWith('/v1/jobs') && options.method === 'POST') {
                return Response.json({id: 'job-1', module: 'batch', owner: 'node-a', generation: 1, sequence: 0, status: 'running'});
            }
            polls++;
            return Response.json({id: 'job-1', module: 'batch', owner: 'node-a', generation: 1, sequence: 1, status: 'failed', error: 'boom'});
        },
    });
    const job = await failing.run('batch', {limit: 1});
    const failed = await job.wait({intervalMs: 1});
    assert.equal(failed.status, 'failed');
    assert.equal(failed.error, 'boom');
    assert.ok(polls >= 1);
});

import {test} from 'node:test';
import assert from 'node:assert/strict';
import {Parallax, APIError, decodeResult, decodeResultBytes} from './client.ts';

test('SDK requests', async () => {
    const calls = [];
    const client = new Parallax('https://runtime.example.com', 'secret', async (url, options) => {
        calls.push([url, options]);
        return Response.json({id:'abc', status:'running'});
    });
    assert.throws(() => new Parallax('http://runtime.example.com', 'secret'));
    assert.throws(() => new Parallax('https://runtime.example.com/path', 'secret'));
    assert.throws(() => new Parallax('https://runtime.example.com', ''));
    await client.submit('batch', {word:'こんにちは'}, 'node-a');
    const [url, options] = calls[0];
    assert.equal(url,'https://runtime.example.com/v1/jobs');
    assert.equal(options.headers.Authorization,'Bearer secret');
    assert.equal(options.redirect,'error');
    const payload = JSON.parse(options.body);
    assert.deepEqual(JSON.parse(Buffer.from(payload.input,'base64').toString()),{word:'こんにちは'});
    assert.equal(payload.node,'node-a');
    await client.migrate('abc','node-b','request1');
    assert.equal(calls[1][0],'https://runtime.example.com/v1/jobs/abc/migrations');
    assert.equal(JSON.parse(calls[1][1].body).request_id,'request1');
    await client.migration('abc');
    await client.cancelMigration('abc');
    await client.recover('abc','node-b','request2');
    assert.equal(calls[2][0],'https://runtime.example.com/v1/jobs/abc/migration');
    assert.equal(calls[3][0],'https://runtime.example.com/v1/jobs/abc/migration/cancel');
    assert.equal(calls[4][0],'https://runtime.example.com/v1/jobs/abc/recover');
    await client.node('node-b');
    await client.drain('node-b');
    await client.resume('node-b');
    assert.equal(calls[5][0],'https://runtime.example.com/v1/nodes/node-b/status');
    assert.equal(calls[6][0],'https://runtime.example.com/v1/nodes/node-b/drain');
    assert.equal(calls[7][0],'https://runtime.example.com/v1/nodes/node-b/resume');
    await client.whoami();
    await client.nodes();
    assert.equal(calls[8][0], 'https://runtime.example.com/v1/auth/me');
    assert.equal(calls[8][1].method, 'GET');
    assert.equal(calls[9][0], 'https://runtime.example.com/v1/nodes');
    assert.equal(calls[9][1].method, 'GET');
    assert.equal(decodeResult({result:Buffer.from('125').toString('base64')}),125);
    const bad = new Parallax('https://runtime.example.com','secret',async()=>new Response('',{status:403}));
    await assert.rejects(bad.job('abc'), error => error instanceof APIError && error.status === 403);
});

test('Wasm input and result bytes are preserved without JSON encoding', async () => {
    const bytes = Uint8Array.of(0, 255, 123, 128);
    const client = new Parallax('https://runtime.example.com', 'secret', async (url, options) => {
        assert.equal(url, 'https://runtime.example.com/v1/jobs');
        assert.equal(options.method, 'POST');
        const payload = JSON.parse(options.body);
        assert.equal(payload.module, 'batch-wasm');
        assert.equal(payload.node, 'node-a');
        assert.deepEqual(Uint8Array.from(Buffer.from(payload.input, 'base64')), bytes);
        return Response.json({id: 'abc', status: 'completed', result: payload.input});
    });
    assert.deepEqual(decodeResultBytes(await client.submitBytes('batch-wasm', bytes, 'node-a')), bytes);
    assert.equal(decodeResultBytes({status: 'running'}), undefined);
});

test('concurrent requests exchange a refresh secret once and send only the access token to jobs', async () => {
    const calls = [];
    let rejectRenewal = false;
    let expiresIn = 60;
    const client = new Parallax('https://runtime.example.com', '', async (url, options) => {
        calls.push([new URL(url).pathname, options.headers.Authorization]);
        if (url.endsWith('/auth/renew')) {
            if (rejectRenewal) return new Response('', {status: 401});
            return Response.json({token: 'access', expires_at: Date.now() / 1000 + expiresIn});
        }
        return Response.json({id: 'abc', status: 'running'});
    }, {refreshToken: 'session'});
    await Promise.all([client.job('a'), client.job('b')]);
    assert.deepEqual(calls, [
        ['/v1/auth/renew', 'Bearer session'],
        ['/v1/jobs/a', 'Bearer access'],
        ['/v1/jobs/b', 'Bearer access'],
    ]);

    calls.length = 0;
    expiresIn = 10;
    const refreshSoon = new Parallax('https://runtime.example.com', '', async (url, options) => {
        calls.push([new URL(url).pathname, options.headers.Authorization]);
        if (!url.endsWith('/auth/renew')) return Response.json({id: 'abc'});
        if (rejectRenewal) return new Response('', {status: 401});
        return Response.json({token: 'access', expires_at: Date.now() / 1000 + expiresIn});
    }, {refreshToken: 'session'});
    await refreshSoon.job('a');
    rejectRenewal = true;
    await assert.rejects(refreshSoon.job('b'), error => error instanceof APIError && error.status === 401);
    assert.deepEqual(calls, [
        ['/v1/auth/renew', 'Bearer session'],
        ['/v1/jobs/a', 'Bearer access'],
        ['/v1/auth/renew', 'Bearer session'],
    ]);
});

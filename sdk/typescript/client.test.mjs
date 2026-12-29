import {test} from 'node:test';
import assert from 'node:assert/strict';
import {Parallax, APIError, decodeResult} from './client.ts';

test('fetch client submits JSON bytes with authentication and refuses insecure origins', async () => {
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
    await client.migrate('abc','node-b');
    assert.equal(calls[1][0],'https://runtime.example.com/v1/jobs/abc/migrations');
    assert.equal(decodeResult({result:Buffer.from('125').toString('base64')}),125);
    const bad = new Parallax('https://runtime.example.com','secret',async()=>new Response('',{status:403}));
    await assert.rejects(bad.job('abc'), error => error instanceof APIError && error.status === 403);
});

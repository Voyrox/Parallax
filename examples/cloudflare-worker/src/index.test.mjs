import {test} from 'node:test';
import assert from 'node:assert/strict';
import gateway from './index.ts';

test('gateway authenticates callers, restricts input, submits work and projects job output', async () => {
    const token = 'x'.repeat(48);
    const env = {PARALLAX_URL:'https://runtime.example.com',PARALLAX_TOKEN:'operator',GATEWAY_TOKEN:token,PARALLAX_MODULE:'a'.repeat(64)};
    const original = globalThis.fetch;
    const calls = [];
    globalThis.fetch = async (url, options) => {
        calls.push([url,options]);
        return Response.json({id:'abc',module:'a'.repeat(64),status:'completed',owner:'node-b',generation:2,sequence:20,result:'MjAwMTAwMA==',input:'private',state:'private'});
    };
    const req = (path, body, auth = token) => new Request('https://edge.example.com'+path, {
        method:body === undefined ? 'GET' : 'POST',
        headers:{Authorization:'Bearer '+auth},
        body:body === undefined ? undefined : JSON.stringify(body),
    });
    try {
        assert.equal((await gateway.fetch(req('/jobs',{limit:500},'wrong'),env)).status,401);
        assert.equal((await gateway.fetch(req('/jobs',{limit:100001}),env)).status,400);
        assert.equal(calls.length,0);
        const response = await gateway.fetch(req('/jobs',{limit:2000,module:'evil'}),env);
        assert.equal(response.status,202);
        assert.equal(JSON.parse(calls[0][1].body).module,'a'.repeat(64));
        const body = await response.json();
        assert.equal(body.result,2001000);
        assert.equal(body.input,undefined);
        assert.equal(body.state,undefined);
        assert.equal((await gateway.fetch(req('/jobs/abc'),env)).status,200);
        assert.equal((await gateway.fetch(req('/v1/nodes'),env)).status,404);
    } finally {
        globalThis.fetch = original;
    }
});

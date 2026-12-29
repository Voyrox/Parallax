import {test} from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp, stat, rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {coordinatorURL, saveProfile, readProfile, clearProfile, connection, configPath} from '../dist/config.js';

test('remote endpoints require HTTPS and saved tokens stay bound to their endpoint', async () => {
    const dir = await mkdtemp(join(tmpdir(), 'parallax-cli-'));
    process.env.XDG_CONFIG_HOME = dir;
    delete process.env.PARALLAX_URL;
    delete process.env.PARALLAX_TOKEN;
    try {
        assert.throws(() => coordinatorURL('http://example.com'));
        assert.throws(() => coordinatorURL('https://user:pass@example.com'));
        assert.equal(coordinatorURL('https://example.com/'), 'https://example.com');
        await saveProfile({url: 'https://example.com', token: 'secret'});
        assert.equal((await stat(configPath())).mode & 0o777, 0o600);
        assert.deepEqual(await readProfile(), {url:'https://example.com',token:'secret'});
        assert.equal((await connection('https://other.example.com')).token, '');
        assert.equal((await connection()).token, 'secret');
        await clearProfile();
        assert.equal(await readProfile(), undefined);
    } finally {
        await rm(dir,{recursive:true,force:true});
    }
});

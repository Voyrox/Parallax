import {test} from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp, stat, rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {coordinatorURL, saveProfile, readProfile, clearProfile, connection, configPath} from '../dist/config.js';

test('TLS and profiles', async () => {
    const dir = await mkdtemp(join(tmpdir(), 'parallax-cli-'));
    process.env.XDG_CONFIG_HOME = dir;
    delete process.env.PARALLAX_URL;
    delete process.env.PARALLAX_TOKEN;
    delete process.env.PARALLAX_REFRESH_TOKEN;
    try {
        assert.throws(() => coordinatorURL('http://example.com'));
        assert.throws(() => coordinatorURL('https://user:pass@example.com'));
        assert.equal(coordinatorURL('https://example.com/'), 'https://example.com');
        await saveProfile({url: 'https://example.com', token: 'secret'});
        if (process.platform !== 'win32') {
            // Windows uses ACLs; stat().mode does not report POSIX permissions there.
            assert.equal((await stat(configPath())).mode & 0o777, 0o600);
        }
        assert.deepEqual(await readProfile(), {url:'https://example.com',token:'secret'});
        assert.equal((await connection('https://other.example.com')).token, '');
        assert.equal((await connection()).token, 'secret');
        const refreshToken = '01'.repeat(32);
        await saveProfile({url: 'https://example.com', token: '', refreshToken});
        assert.deepEqual(await connection(), {url: 'https://example.com', token: '', refreshToken});
        assert.deepEqual(await connection('https://other.example.com'), {url: 'https://other.example.com', token: ''});
        await clearProfile();
        assert.equal(await readProfile(), undefined);
    } finally {
        await rm(dir,{recursive:true,force:true});
    }
});

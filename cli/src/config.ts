import { mkdir, readFile, writeFile, rename, unlink, chmod } from 'node:fs/promises';
import { homedir } from 'node:os';
import { join, dirname } from 'node:path';
import { randomUUID } from 'node:crypto';

export type Profile = { url: string; token: string };
export const configPath = () => join(process.env.XDG_CONFIG_HOME || join(homedir(), '.config'), 'parallax', 'config.json');

export function coordinatorURL(value: string) {
    const url = new URL(value);
    if (url.username || url.password || url.search || url.hash || url.pathname !== '/') throw new Error('Invalid coordinator URL');
    if (url.protocol !== 'https:' && !(url.protocol === 'http:' && ['localhost', '127.0.0.1', '[::1]'].includes(url.hostname))) throw new Error('Remote coordinator requires HTTPS');
    return url.origin;
}

export async function readProfile(): Promise<Profile | undefined> {
    try {
        const data = JSON.parse(await readFile(configPath(), 'utf8')) as Profile;
        if (typeof data.token !== 'string' || !data.token || typeof data.url !== 'string') throw new Error('Invalid login profile');
        return { url: coordinatorURL(data.url), token: data.token };
    } catch (error) {
        if ((error as NodeJS.ErrnoException).code === 'ENOENT') return undefined;
        throw error;
    }
}

export async function saveProfile(profile: Profile) {
    const path = configPath();
    await mkdir(dirname(path), { recursive: true, mode: 0o700 });
    const tmp = path + '.' + randomUUID();
    try {
        await writeFile(tmp, JSON.stringify(profile) + '\n', { flag: 'wx', mode: 0o600 });
        await rename(tmp, path);
        await chmod(path, 0o600);
    } finally {
        await unlink(tmp).catch(() => {});
    }
}

export async function clearProfile() {
    await unlink(configPath()).catch(error => { if (error.code !== 'ENOENT') throw error; });
}

export async function connection(override?: string) {
    const saved = await readProfile();
    const url = coordinatorURL(override || process.env.PARALLAX_URL || saved?.url || 'http://127.0.0.1:8080');
    const token = process.env.PARALLAX_TOKEN || (saved?.url === url ? saved.token : '');
    return { url, token };
}

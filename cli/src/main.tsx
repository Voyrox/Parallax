#!/usr/bin/env node
import React, { useEffect, useState } from 'react';
import { Box, Text, render, useApp, useStdout } from 'ink';
import { Alert, Badge, PasswordInput, Spinner, StatusMessage } from '@inkjs/ui';
import { spawn, execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { connection, coordinatorURL, saveProfile, clearProfile, type Profile } from './config.js';
import { Launcher, commandSections } from './launcher.js';
import { orange } from './theme.js';

const execute = promisify(execFile);
const runtime = process.env.PARALLAX_RUNTIME || 'parallax-runtime';
type Identity = { role: string; sub: string; jti?: string; exp?: number };
type Result = Record<string, unknown> | Record<string, unknown>[];

const env = (profile: Profile, login = false) => ({
    ...process.env, PARALLAX_URL: profile.url, PARALLAX_TOKEN: profile.token,
    PARALLAX_REFRESH_TOKEN: profile.refreshToken || '',
    PARALLAX_REFRESH_TOKEN_FILE: login ? '' : process.env.PARALLAX_REFRESH_TOKEN_FILE,
});

async function request(args: string[], profile: Profile, login = false, signal?: AbortSignal): Promise<Result> {
    try {
        const { stdout } = await execute(runtime, args, { env: env(profile, login), maxBuffer: 16 * 1024 * 1024, timeout: 20_000, signal });
        return JSON.parse(stdout);
    } catch (error) {
        const e = error as { stderr?: string; message?: string; code?: string };
        if (e.code === 'ENOENT') throw new Error('parallax-runtime not found; install the Go binary or set PARALLAX_RUNTIME');
        throw new Error(e.stderr?.trim() || e.message || 'Runtime command failed');
    }
}

function Header() {
    return <Box marginBottom={1}><Text bold color={orange}>PARALLAX</Text><Text dimColor>  distributed runtime</Text></Box>;
}

async function loadOverview(signal: AbortSignal) {
    const profile = await connection();
    if (signal.aborted || (!profile.token && !profile.refreshToken &&
        !process.env.PARALLAX_TOKEN_FILE && !process.env.PARALLAX_REFRESH_TOKEN_FILE && !process.env.PARALLAX_URL)) return;
    const nodes = await request(['nodes'], profile, false, signal);
    if (!Array.isArray(nodes)) throw new Error('Unexpected worker list');
    const online = nodes.filter(node => node.online === true);
    return {
        workers: online.length,
        assignments: online.reduce((count, node) => count + Number(node.running_jobs ?? 0), 0),
    };
}

function Help() {
    const { stdout } = useStdout();
    const columns = stdout.columns || 80;
    const commandWidth = Math.max(...commandSections.flatMap(({commands}) => commands.map(([command]) => command.length)));
    const stacked = columns < commandWidth + 28;

    return <Box flexDirection="column">
        <Header/>
        <Box flexDirection="column" gap={1}>
            {commandSections.map(({title, commands}) => <Box key={title} flexDirection="column">
                <Text bold>{title}</Text>
                {commands.map(([command, description]) => <Box
                    key={command}
                    paddingLeft={2}
                    flexDirection={stacked ? 'column' : 'row'}
                    columnGap={2}
                >
                    <Box width={stacked ? undefined : commandWidth} flexShrink={0}>
                        <Text color={orange}>{command}</Text>
                    </Box>
                    <Box paddingLeft={stacked ? 2 : 0} flexShrink={1}>
                        <Text>{description}</Text>
                    </Box>
                </Box>)}
            </Box>)}
        </Box>
        <Box marginTop={1} flexDirection="column">
            <Text dimColor>Use --json for machine-readable output.</Text>
            <Text dimColor>Set PARALLAX_RUNTIME to override the runtime path.</Text>
        </Box>
    </Box>;
}

function Display({command, data}: {command: string; data: Result}) {
    if (Array.isArray(data)) return <Box flexDirection="column" gap={1}>
        <Text bold>{data.length} workers</Text>
        {data.map(node => <Box key={String(node.id)} flexDirection="column"><Box gap={1}><Badge color={node.draining ? "yellow" : node.online ? "green" : "red"}>{String(node.id)}</Badge><Text>{node.draining ? "draining" : node.online ? "online" : "offline"}</Text><Text>{(node.languages as string[] | undefined)?.join(' · ') || 'wasm'}</Text></Box><Text dimColor>Last seen: {String(node.last_seen)}</Text><Text>Jobs: {Number(node.running_jobs || 0)} assigned · {Number(node.reserved_jobs || 0)} reserved</Text>{node.resources ? <Text dimColor>CPU: {Number((node.resources as Record<string, unknown>).cpu_percent).toFixed(1)}% · Available RAM: {(Number((node.resources as Record<string, unknown>).memory_available) / 1048576).toFixed(0)} MiB · {(node.resources as Record<string, unknown>).scope as string}</Text> : <Text dimColor>Telemetry unavailable</Text>}</Box>)}
    </Box>;
    if (command === 'whoami' || command === 'login') return <Box flexDirection="column"><StatusMessage variant="success">Connected</StatusMessage><Text>Identity: {String(data.sub)} ({String(data.role)})</Text>{data.jti ? <Text dimColor>Credential: {String(data.jti)}</Text> : null}</Box>;
    if (command === 'deploy') return <Box flexDirection="column"><StatusMessage variant="success">Deployed {String(data.name)}</StatusMessage><Text dimColor>{String(data.language)} · {String(data.digest)}</Text></Box>;
    if ('last_seen' in data) return <Box flexDirection="column" gap={1}><Badge color={data.draining ? "yellow" : data.online ? "green" : "red"}>{data.draining ? "Draining" : data.online ? "Online" : "Offline"}</Badge><Text bold>{String(data.id)}</Text><Text>{Number(data.running_jobs || 0)} assigned · {Number(data.reserved_jobs || 0)} reserved</Text><Text dimColor>Last seen: {String(data.last_seen)}</Text></Box>;
    if ('job_id' in data) return <Box flexDirection="column"><Badge color={orange}>{String(data.status)}</Badge><Text>{String(data.source)} → {String(data.destination)}</Text><Text>Migration: {String(data.id)}</Text><Text>Checkpoint: {String(data.sequence)} · Generation: {String(data.generation)}</Text>{data.error ? <Text color="red">{String(data.error)}</Text> : null}</Box>;
    if ('id' in data) {
        return <Box flexDirection="column" gap={1}><Box gap={1}><Badge color={data.status === 'failed' ? 'red' : orange}>{String(data.status)}</Badge><Text bold>{String(data.id)}</Text></Box>
            <Text>Owner: {String(data.owner)}{data.target ? ' → ' + String(data.target) : ''}</Text>
            <Text>Generation: {String(data.generation)}  ·  Checkpoints: {String(data.sequence)}</Text>
            {data.result ? <Text>Result (base64): {String(data.result)}</Text> : null}
            {data.error ? <Text color="red">{String(data.error)}</Text> : null}
        </Box>;
    }
    return <Text>{JSON.stringify(data, null, 2)}</Text>;
}

function Task({command, action}: {command: string; action: () => Promise<Result>}) {
    const [data, setData] = useState<Result>();
    const [error, setError] = useState('');
    const {exit} = useApp();
    useEffect(() => { action().then(setData, e => { setError(String(e.message || e)); process.exitCode = 1; }); }, []);
    useEffect(() => { if (data || error) exit(); }, [data, error]);
    return <Box flexDirection="column"><Header/>{error ? <Alert variant="error">{error}</Alert> : data ? <Display command={command} data={data}/> : <Spinner label={command + '…'}/>}</Box>;
}

async function login(url: string, token: string, refresh: boolean) {
    const secret = token.trim();
    if (!secret) throw new Error('Token required');
    if (refresh && !/^[a-f0-9]{64}$/i.test(secret)) throw new Error('Invalid session secret');
    const profile: Profile = refresh ? {url, token: '', refreshToken: secret} : {url, token: secret};
    const identity = await request(['whoami'], profile, true) as Identity;
    if (!['worker', 'operator'].includes(identity.role)) throw new Error('Coordinator authentication is not enabled');
    await saveProfile(profile);
    return identity;
}

function Login({url, refresh}: {url: string; refresh: boolean}) {
    const [token, setToken] = useState<string>();
    if (token !== undefined) return <Task command="login" action={() => login(url, token, refresh)}/>;
    return <Box flexDirection="column"><Header/><Text>Coordinator: {url}</Text><Text>Paste your {refresh ? 'session secret' : 'access token'}:</Text><PasswordInput onSubmit={setToken}/></Box>;
}

async function run() {
    const raw = process.argv.slice(2);
    const machine = raw.includes('--json');
    const args = raw.filter(arg => arg !== '--json');
    const command = args[0];
    if (!command && !machine && process.stdin.isTTY && process.stdout.isTTY) {
        await render(<Launcher loadOverview={loadOverview}/>).waitUntilExit();
        return;
    }
    if (!command || ['help', '--help', '-h'].includes(command)) { const view = render(<Help/>); view.unmount(); return; }
    if (command === 'version') {
        if (args.length !== 1) throw new Error('Usage: parallax version');
        const { stdout } = await execute(runtime, args);
        const version = stdout.trim();
        console.log(machine ? JSON.stringify({version}) : version);
        return;
    }
    if (['demo', 'coordinator', 'worker', 'token', 'cert', 'storage'].includes(command)) {
        let profile = {url: '', token: ''};
        if (command === 'worker') {
            const urlIndex = args.findIndex(x => x === '--url' || x === '-url');
            const urlFlag = args.find(x => /^--?url=/.test(x));
            const overrides = args.filter(x => /^--?url(?:=|$)/.test(x));
            if (overrides.length > 1 || (urlIndex >= 0 && !args[urlIndex + 1])) throw new Error('Provide one coordinator URL');
            profile = await connection(urlIndex >= 0 ? args[urlIndex + 1] : urlFlag?.split('=').slice(1).join('='));
        }
        await new Promise<void>((resolve, reject) => {
            const child = spawn(runtime, args, { stdio: 'inherit', env: command === 'worker' ? env(profile) : process.env });
            child.once('error', reject);
            const forward = (signal: NodeJS.Signals) => child.kill(signal);
            const interrupt = () => forward('SIGINT'); const terminate = () => forward('SIGTERM');
            process.on('SIGINT', interrupt); process.on('SIGTERM', terminate);
            child.once('exit', (code, signal) => {
                process.off('SIGINT', interrupt); process.off('SIGTERM', terminate);
                process.exitCode = code ?? (signal === 'SIGINT' ? 130 : 1);
                resolve();
            });
        });
        return;
    }
    if (command === 'login') {
        const refresh = args[2] === '--refresh';
        if (args.length !== (refresh ? 3 : 2)) throw new Error('Usage: parallax login URL [--refresh]');
        const url = coordinatorURL(args[1]);
        const key = refresh ? 'PARALLAX_REFRESH_TOKEN' : 'PARALLAX_TOKEN';
        const secret = process.env[key];
        if (secret) {
            const result = await login(url, secret, refresh);
            if (machine || !process.stdout.isTTY) console.log(JSON.stringify(result)); else { const view = render(<Display command="login" data={result}/>); view.unmount(); }
        } else {
            if (!process.stdin.isTTY || machine) throw new Error('Set ' + key + ' for non-interactive login');
            await render(<Login url={url} refresh={refresh}/>).waitUntilExit();
        }
        return;
    }
    if (command === 'logout') { await clearProfile(); console.log(machine ? '{"status":"logged out"}' : 'Logged out'); return; }
    if (!['whoami', 'deploy', 'run', 'inspect', 'migrate', 'recover', 'migration', 'cancel-migration', 'nodes', 'node', 'drain', 'resume'].includes(command)) throw new Error('Unknown command: ' + command);
    const action = async () => request(args, await connection());
    if (machine || !process.stdout.isTTY) console.log(JSON.stringify(await action(), null, 2));
    else await render(<Task command={command} action={action}/>).waitUntilExit();
}

run().catch(error => { console.error(error.message || error); process.exitCode = 1; });

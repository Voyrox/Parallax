#!/usr/bin/env node
import React, { useEffect, useState } from 'react';
import { Box, Text, render, useApp } from 'ink';
import { Alert, Badge, PasswordInput, Spinner, StatusMessage } from '@inkjs/ui';
import { spawn, execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { connection, coordinatorURL, saveProfile, clearProfile, type Profile } from './config.js';

const execute = promisify(execFile);
const runtime = process.env.PARALLAX_RUNTIME || 'parallax-runtime';
type Identity = { role: string; sub: string; jti?: string; exp?: number };
type Result = Record<string, unknown> | Record<string, unknown>[];

const env = (profile: Profile) => ({ ...process.env, PARALLAX_URL: profile.url, PARALLAX_TOKEN: profile.token });

async function request(args: string[], profile: Profile): Promise<Result> {
    try {
        const { stdout } = await execute(runtime, args, { env: env(profile), maxBuffer: 16 * 1024 * 1024, timeout: 20_000 });
        return JSON.parse(stdout);
    } catch (error) {
        const e = error as { stderr?: string; message?: string; code?: string };
        if (e.code === 'ENOENT') throw new Error('parallax-runtime not found; install the Go binary or set PARALLAX_RUNTIME');
        throw new Error(e.stderr?.trim() || e.message || 'Runtime command failed');
    }
}

function Header() {
    return <Box marginBottom={1}><Text bold color="cyan">PARALLAX</Text><Text dimColor>  distributed runtime</Text></Box>;
}

function Help() {
    return <Box flexDirection="column">
        <Header/>
        <Text bold>COMMANDS</Text>
        {[
            ['login URL', 'Connect to a coordinator using a token'],
            ['logout', 'Remove saved credentials'],
            ['whoami', 'Show connected identity'],
            ['deploy NAME FILE', 'Deploy a WebAssembly or script guest'],
            ['run MODULE INPUT [NODE]', 'Submit a workload'],
            ['inspect JOB_ID', 'Inspect progress and state'],
            ['migrate JOB_ID NODE', 'Request a checkpoint handoff'],
            ['recover JOB_ID NODE', 'Recover an expired worker job'],
            ['migration JOB_ID', 'Inspect durable migration state'],
            ['cancel-migration JOB_ID', 'Cancel an uncommitted migration'],
            ['nodes', 'List connected workers'],
            ['node NODE', 'Inspect a worker'],
            ['drain NODE', 'Evacuate a worker for maintenance'],
            ['resume NODE', 'Allow assignments to a drained worker'],
            ['coordinator [flags]', 'Start the control plane and optional scheduler'],
            ['worker [flags]', 'Connect a Go execution worker'],
            ['token [flags]', 'Issue a token on the coordinator host'],
            ['token list / revoke', 'Inspect or revoke credentials locally'],
            ['cert init / renew / status', 'Manage private coordinator TLS certificates'],
            ['storage gc / verify / backup / restore', 'Maintain, back up or restore storage offline'],
        ].map(([command, description]) => <Box key={command} gap={2}><Box width={31}><Text color="cyan">{command}</Text></Box><Text>{description}</Text></Box>)}
        <Box marginTop={1}><Text dimColor>Use --json for machine-readable results. Set PARALLAX_RUNTIME to locate the Go runtime.</Text></Box>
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
    if ('job_id' in data) return <Box flexDirection="column"><Badge color="cyan">{String(data.status)}</Badge><Text>{String(data.source)} → {String(data.destination)}</Text><Text>Migration: {String(data.id)}</Text><Text>Checkpoint: {String(data.sequence)} · Generation: {String(data.generation)}</Text>{data.error ? <Text color="red">{String(data.error)}</Text> : null}</Box>;
    if ('id' in data) {
        return <Box flexDirection="column" gap={1}><Box gap={1}><Badge color={data.status === 'failed' ? 'red' : 'cyan'}>{String(data.status)}</Badge><Text bold>{String(data.id)}</Text></Box>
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

async function login(url: string, token: string) {
    const profile = { url: coordinatorURL(url), token: token.trim() };
    if (!profile.token) throw new Error('Token required');
    const identity = await request(['whoami'], profile) as Identity;
    if (!['worker', 'operator'].includes(identity.role)) throw new Error('Coordinator authentication is not enabled');
    await saveProfile(profile);
    return identity;
}

function Login({url}: {url: string}) {
    const [token, setToken] = useState<string>();
    if (token !== undefined) return <Task command="login" action={() => login(url, token)}/>;
    return <Box flexDirection="column"><Header/><Text>Coordinator: {url}</Text><Text>Paste your access token:</Text><PasswordInput onSubmit={setToken}/></Box>;
}

async function run() {
    const raw = process.argv.slice(2);
    const machine = raw.includes('--json');
    const args = raw.filter(arg => arg !== '--json');
    const command = args[0];
    if (!command || ['help', '--help', '-h'].includes(command)) { const view = render(<Help/>); view.unmount(); return; }
    if (['coordinator', 'worker', 'token', 'cert', 'storage'].includes(command)) {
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
        if (args.length !== 2) throw new Error('Usage: parallax login URL');
        const url = coordinatorURL(args[1]);
        if (process.env.PARALLAX_TOKEN) {
            const result = await login(url, process.env.PARALLAX_TOKEN);
            if (machine || !process.stdout.isTTY) console.log(JSON.stringify(result)); else { const view = render(<Display command="login" data={result}/>); view.unmount(); }
        } else {
            if (!process.stdin.isTTY || machine) throw new Error('Set PARALLAX_TOKEN for non-interactive login');
            await render(<Login url={url}/>).waitUntilExit();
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

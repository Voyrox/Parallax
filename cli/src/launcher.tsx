import React, { useCallback, useEffect, useState } from 'react';
import { Box, Text, useApp, useInput, useStdout } from 'ink';
import { TextInput } from '@inkjs/ui';
import { orange, brightOrange } from './theme.js';

export const commandSections = [
    { title: 'Workers', commands: [
        ['nodes', 'List registered workers'],
        ['node NODE', 'Show worker status'],
        ['drain NODE', 'Evacuate a worker for maintenance'],
        ['resume NODE', 'Allow new assignments'],
    ] },
    { title: 'Workloads', commands: [
        ['deploy NAME FILE', 'Deploy a WebAssembly or script guest'],
        ['run MODULE INPUT [NODE]', 'Submit a job'],
        ['inspect JOB_ID', 'Show job progress and state'],
        ['migrate JOB_ID NODE [REQUEST_ID]', 'Request a checkpoint handoff'],
        ['migration JOB_ID', 'Show the latest migration status'],
        ['cancel-migration JOB_ID', 'Cancel an uncommitted migration'],
        ['recover JOB_ID NODE [REQUEST_ID]', 'Recover a job from an offline worker'],
    ] },
    { title: 'Admin', commands: [
        ['login URL [--refresh]', 'Connect with a token or session secret'],
        ['whoami', 'Show the connected identity'],
        ['logout', 'Remove saved credentials'],
        ['version', 'Show the installed runtime version'],
        ['demo', 'Kill workers mid-job and watch it survive'],
        ['coordinator [flags]', 'Start the coordinator'],
        ['worker [flags]', 'Start a worker'],
        ['token [flags]', 'Issue a token on the coordinator host'],
        ['token list|revoke|rotate', 'Manage credentials and signing keys'],
        ['cert init|renew|status', 'Manage private TLS certificates'],
        ['storage gc|verify|backup|restore', 'Maintain storage offline'],
    ] },
];

type Overview = { workers: number; assignments: number };

export function Launcher({loadOverview}: {
    loadOverview: (signal: AbortSignal) => Promise<Overview | undefined>;
}) {
    const { exit } = useApp();
    const { stdout } = useStdout();
    const [size, setSize] = useState(() => ({ columns: stdout.columns, rows: stdout.rows }));
    const width = Math.min(size.columns || 80, 78);
    const height = size.rows || 24;
    const compact = width < 63;
    const pageSize = Math.max(2, Math.min(7, height - 17));
    const [category, setCategory] = useState(0);
    const [query, setQuery] = useState('');
    const [offset, setOffset] = useState(0);
    const [overview, setOverview] = useState<Overview | 'loading' | 'unavailable'>();

    useEffect(() => {
        const resize = () => setSize({ columns: stdout.columns, rows: stdout.rows });
        stdout.on('resize', resize);
        return () => { stdout.off('resize', resize); };
    }, [stdout]);

    useEffect(() => {
        const controller = new AbortController();
        setOverview('loading');
        loadOverview(controller.signal).then(data => {
            if (!controller.signal.aborted) setOverview(data);
        }, () => {
            if (!controller.signal.aborted) setOverview('unavailable');
        });
        return () => controller.abort();
    }, [loadOverview]);

    const updateQuery = useCallback((value: string) => {
        setQuery(value);
        setOffset(0);
    }, []);

    const search = query.trim().toLowerCase();
    const section = commandSections[category];
    const matching = search
        ? commandSections.flatMap(({title, commands}) => commands.filter(([usage, description]) =>
            `${usage} ${description} ${title}`.toLowerCase().includes(search)))
        : section.commands;
    const maxOffset = Math.max(0, matching.length - pageSize);
    const start = Math.min(offset, maxOffset);

    useInput((_, key) => {
        if (key.escape) exit();
        if (key.tab && !search) {
            const step = key.shift ? -1 : 1;
            setCategory(index => (index + step + commandSections.length) % commandSections.length);
            setOffset(0);
        }
        if (key.upArrow) setOffset(Math.max(0, start - 1));
        if (key.downArrow) setOffset(Math.min(maxOffset, start + 1));
    });

    const connected = typeof overview === 'object';
    const workerSummary = connected ? `${overview.workers} online`
        : overview === 'loading' ? 'Checking status…'
        : overview === 'unavailable' ? 'Status unavailable' : 'No profile connected';
    const workloadSummary = connected ? `${overview.assignments} assigned` : 'Jobs & migrations';
    const summaries = [workerSummary, workloadSummary, 'Runtime & access'];

    return <Box alignItems="center" justifyContent="center" flexDirection="column" minHeight={height - 1}>
        <Box width={width} flexDirection="column">
            <Box alignItems="center" flexDirection="column" marginBottom={1}>
                <Text color={brightOrange} bold>PARALLAX</Text>
                <Text dimColor>Checkpoint. Migrate. Resume.</Text>
            </Box>
            <Box borderStyle="round" borderColor={orange} paddingX={1} gap={1}>
                <Text color={brightOrange}>⌕</Text>
                <Box flexGrow={1} minWidth={0} height={1} overflow="hidden">
                    <TextInput placeholder="Search commands…" onChange={updateQuery}/>
                </Box>
            </Box>
            <Box
                flexDirection={compact ? 'column' : 'row'}
                columnGap={1}
                borderStyle={compact ? 'round' : undefined}
                borderColor="gray"
            >
                {commandSections.map(({title}, index) => {
                    const active = !search && index === category;
                    return <Box key={title}
                        flexGrow={1} flexBasis={0} paddingX={1}
                        flexDirection={compact ? 'row' : 'column'}
                        justifyContent={compact ? 'space-between' : 'flex-start'}
                        borderStyle={compact ? undefined : 'round'}
                        borderColor={active ? orange : 'gray'}
                    >
                        <Text color={active ? brightOrange : undefined} bold>{active ? '› ' : '  '}{title}</Text>
                        <Text dimColor>{summaries[index]}</Text>
                    </Box>;
                })}
            </Box>
            <Box marginTop={1} paddingX={1} justifyContent="space-between">
                <Text bold>{search ? 'Search results' : `Commands / ${section.title}`}</Text>
                <Text dimColor>{maxOffset ? `${start + 1}–${Math.min(start + pageSize, matching.length)} of ${matching.length}` : `${matching.length} found`}</Text>
            </Box>
            <Box paddingX={1} flexDirection="column" minHeight={pageSize}>
                {matching.length === 0 && <Text dimColor>No matching commands.</Text>}
                {matching.slice(start, start + pageSize).map(([usage, description]) => <Box key={usage} gap={2}>
                    <Box width={compact ? undefined : 33} flexShrink={0}>
                        <Text color={orange} wrap="truncate-end">{usage}</Text>
                    </Box>
                    {!compact && <Box flexShrink={1}><Text dimColor wrap="truncate-end">{description}</Text></Box>}
                </Box>)}
            </Box>
            <Box marginTop={1} alignItems="center" flexDirection="column">
                <Text dimColor>{search ? '↑↓ scroll  ·  Esc exit' : 'Tab sections  ·  ↑↓ scroll  ·  Esc exit'}</Text>
            </Box>
        </Box>
    </Box>;
}

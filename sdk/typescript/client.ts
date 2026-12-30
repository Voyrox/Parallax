export type JobStatus = 'running' | 'completed' | 'failed';

export type JobJSON = {
    id: string;
    module: string;
    owner: string;
    generation: number;
    sequence: number;
    status: JobStatus;
    target?: string;
    input?: string;
    input_digest?: string;
    state?: string;
    state_digest?: string;
    result?: string;
    error?: string;
};

export type Migration = {
    id: string;
    job_id: string;
    request_id?: string;
    source: string;
    destination: string;
    generation: number;
    sequence: number;
    state_digest?: string;
    status: 'requested' | 'preparing' | 'committed' | 'activated' | 'completed' | 'aborted' | 'recovery_required';
    recovery: boolean;
    created_at: string;
    updated_at: string;
    deadline: string;
    preparing_at?: string;
    committed_at?: string;
    activated_at?: string;
    resumed_at?: string;
    error?: string;
};

export type Worker = {
    id: string;
    online: boolean;
    draining: boolean;
    manual_drain?: boolean;
    running_jobs?: number;
    reserved_jobs?: number;
    languages?: string[];
    resource_at?: string;
    resources?: {
        cpu_percent: number;
        memory_available: number;
        memory_total: number;
        scope: string;
    };
    last_seen: string;
};

export type Identity = {
    role: 'operator' | 'worker' | 'local';
    sub: string;
    jti?: string;
    exp?: number;
};

export type Module = {
    name: string;
    digest: string;
    language: string;
};

export type Language = 'wasm' | 'javascript' | 'typescript' | 'python';

export type ConnectOptions = {
    origin: string;
    token?: string;
    refreshToken?: string;
    fetch?: typeof fetch;
};

export type RunOptions = {
    target?: string;
};

export type WaitOptions = {
    intervalMs?: number;
    signal?: AbortSignal;
};

export type MigrationOptions = {
    requestId?: string;
};

export type JobEvent = 'update' | 'completed' | 'failed';

export class APIError extends Error {
    readonly status: number;

    constructor(status: number, message = 'Parallax API returned HTTP ' + status) {
        super(message);
        this.name = 'APIError';
        this.status = status;
    }
}

function encode(bytes: Uint8Array): string {
    let binary = '';
    const chunk = 8192;
    for (let i = 0; i < bytes.length; i += chunk) {
        binary += String.fromCharCode(...bytes.subarray(i, i + chunk));
    }
    return btoa(binary);
}

function decodeBase64(value: string): Uint8Array {
    return Uint8Array.from(atob(value), c => c.charCodeAt(0));
}

function sleep(ms: number, signal?: AbortSignal): Promise<void> {
    if (signal?.aborted) return Promise.reject(signal.reason ?? new DOMException('Aborted', 'AbortError'));
    return new Promise((resolve, reject) => {
        const timer = setTimeout(() => {
            signal?.removeEventListener('abort', onAbort);
            resolve();
        }, ms);
        const onAbort = () => {
            clearTimeout(timer);
            reject(signal?.reason ?? new DOMException('Aborted', 'AbortError'));
        };
        signal?.addEventListener('abort', onAbort, {once: true});
    });
}

function normalizeOrigin(origin: string): string {
    const parsed = new URL(origin);
    if (parsed.protocol !== 'https:' || parsed.username || parsed.password || parsed.pathname !== '/' || parsed.search || parsed.hash) {
        throw new Error('Parallax requires an HTTPS coordinator origin');
    }
    return parsed.origin;
}

export class JobSnapshot {
    readonly id: string;
    readonly module: string;
    readonly owner: string;
    readonly generation: number;
    readonly sequence: number;
    readonly status: JobStatus;
    readonly target?: string;
    readonly input?: string;
    readonly input_digest?: string;
    readonly state?: string;
    readonly state_digest?: string;
    private readonly encodedResult?: string;
    readonly error?: string;

    constructor(data: JobJSON) {
        this.id = data.id;
        this.module = data.module;
        this.owner = data.owner;
        this.generation = data.generation;
        this.sequence = data.sequence;
        this.status = data.status;
        this.target = data.target;
        this.input = data.input;
        this.input_digest = data.input_digest;
        this.state = data.state;
        this.state_digest = data.state_digest;
        this.encodedResult = data.result;
        this.error = data.error;
    }

    get terminal(): boolean {
        return this.status === 'completed' || this.status === 'failed';
    }

    /** Decodes the raw result bytes, including binary results from Wasm guests. */
    resultBytes(): Uint8Array | undefined {
        if (this.encodedResult === undefined) return undefined;
        return decodeBase64(this.encodedResult);
    }

    /** Decodes a JSON result. Use resultBytes() for binary Wasm results. */
    result<T = unknown>(): T | undefined {
        const bytes = this.resultBytes();
        return bytes === undefined ? undefined : JSON.parse(new TextDecoder().decode(bytes)) as T;
    }

    toJSON(): JobJSON {
        return {
            id: this.id,
            module: this.module,
            owner: this.owner,
            generation: this.generation,
            sequence: this.sequence,
            status: this.status,
            target: this.target,
            input: this.input,
            input_digest: this.input_digest,
            state: this.state,
            state_digest: this.state_digest,
            result: this.encodedResult,
            error: this.error,
        };
    }
}

type Listener = (snapshot: JobSnapshot) => void;

export class Job {
    private snapshot: JobSnapshot;
    private readonly listeners: Record<JobEvent, Set<Listener>> = {
        update: new Set(),
        completed: new Set(),
        failed: new Set(),
    };

    private readonly client: Parallax;

    constructor(client: Parallax, data: JobJSON) {
        this.client = client;
        this.snapshot = new JobSnapshot(data);
    }

    get id(): string { return this.snapshot.id; }
    get module(): string { return this.snapshot.module; }
    get owner(): string { return this.snapshot.owner; }
    get generation(): number { return this.snapshot.generation; }
    get sequence(): number { return this.snapshot.sequence; }
    get status(): JobStatus { return this.snapshot.status; }
    get target(): string | undefined { return this.snapshot.target; }
    get error(): string | undefined { return this.snapshot.error; }
    get terminal(): boolean { return this.snapshot.terminal; }

    toJSON(): JobJSON { return this.snapshot.toJSON(); }
    resultBytes(): Uint8Array | undefined { return this.snapshot.resultBytes(); }
    result<T = unknown>(): T | undefined { return this.snapshot.result<T>(); }

    private apply(data: JobJSON): JobSnapshot {
        const previous = this.snapshot;
        const next = new JobSnapshot(data);
        this.snapshot = next;
        if (JSON.stringify(previous.toJSON()) !== JSON.stringify(next.toJSON())) {
            for (const listener of this.listeners.update) listener(next);
        }
        if (next.status === 'completed' && previous.status !== 'completed') {
            for (const listener of this.listeners.completed) listener(next);
        }
        if (next.status === 'failed' && previous.status !== 'failed') {
            for (const listener of this.listeners.failed) listener(next);
        }
        return next;
    }

    on(event: JobEvent, listener: Listener): () => void {
        this.listeners[event].add(listener);
        return () => this.listeners[event].delete(listener);
    }

    async refresh(): Promise<JobSnapshot> {
        return this.apply(await this.client.jobs.getJSON(this.id));
    }

    async wait(options: WaitOptions = {}): Promise<JobSnapshot> {
        const intervalMs = options.intervalMs ?? 1000;
        if (!Number.isFinite(intervalMs) || intervalMs <= 0) throw new Error('wait interval must be a positive number');
        let snapshot = this.snapshot;
        while (!snapshot.terminal) {
            await sleep(intervalMs, options.signal);
            snapshot = await this.refresh();
        }
        return snapshot;
    }

    async migrate(target: string, options: MigrationOptions = {}): Promise<JobSnapshot> {
        return this.apply(await this.client.jobs.migrateJSON(this.id, target, options));
    }

    async recover(target: string, options: MigrationOptions = {}): Promise<JobSnapshot> {
        return this.apply(await this.client.jobs.recoverJSON(this.id, target, options));
    }

    async migration(): Promise<Migration> {
        return this.client.jobs.migration(this.id);
    }

    async cancelMigration(): Promise<Migration> {
        return this.client.jobs.cancelMigration(this.id);
    }
}

class Jobs {
    private readonly client: Parallax;

    constructor(client: Parallax) {
        this.client = client;
    }

    /** @internal */
    async getJSON(id: string): Promise<JobJSON> {
        return this.client.request<JobJSON>('GET', '/v1/jobs/' + encodeURIComponent(id));
    }

    /** @internal */
    async migrateJSON(id: string, target: string, options: MigrationOptions = {}): Promise<JobJSON> {
        return this.client.request<JobJSON>('POST', '/v1/jobs/' + encodeURIComponent(id) + '/migrations', {
            target,
            ...(options.requestId ? {request_id: options.requestId} : {}),
        });
    }

    /** @internal */
    async recoverJSON(id: string, target: string, options: MigrationOptions = {}): Promise<JobJSON> {
        return this.client.request<JobJSON>('POST', '/v1/jobs/' + encodeURIComponent(id) + '/recover', {
            target,
            ...(options.requestId ? {request_id: options.requestId} : {}),
        });
    }

    /** @internal */
    async submitBytesJSON(module: string, input: Uint8Array, options: RunOptions = {}): Promise<JobJSON> {
        return this.client.request<JobJSON>('POST', '/v1/jobs', {
            module,
            input: encode(input),
            ...(options.target ? {node: options.target} : {}),
        });
    }

    /** @internal */
    async submitJSON(module: string, input: unknown, options: RunOptions = {}): Promise<JobJSON> {
        const json = JSON.stringify(input);
        if (json === undefined) throw new Error('Input must be JSON serialisable');
        return this.submitBytesJSON(module, new TextEncoder().encode(json), options);
    }

    async submit(module: string, input: unknown, options: RunOptions = {}): Promise<Job> {
        return new Job(this.client, await this.submitJSON(module, input, options));
    }

    /** Submits raw guest input without JSON serialization. */
    async submitBytes(module: string, input: Uint8Array, options: RunOptions = {}): Promise<Job> {
        return new Job(this.client, await this.submitBytesJSON(module, input, options));
    }

    async get(id: string): Promise<Job> {
        return new Job(this.client, await this.getJSON(id));
    }

    async migration(id: string): Promise<Migration> {
        return this.client.request<Migration>('GET', '/v1/jobs/' + encodeURIComponent(id) + '/migration');
    }

    async cancelMigration(id: string): Promise<Migration> {
        return this.client.request<Migration>('POST', '/v1/jobs/' + encodeURIComponent(id) + '/migration/cancel');
    }
}

class Modules {
    private readonly client: Parallax;

    constructor(client: Parallax) {
        this.client = client;
    }

    async deploy(name: string, language: Language, source: string | Uint8Array): Promise<Module> {
        const code = typeof source === 'string' ? new TextEncoder().encode(source) : source;
        return this.client.request<Module>('POST', '/v1/modules', {name, language, code: encode(code)});
    }
}

class Workers {
    private readonly client: Parallax;

    constructor(client: Parallax) {
        this.client = client;
    }

    list(): Promise<Worker[]> {
        return this.client.request<Worker[]>('GET', '/v1/nodes');
    }

    get(id: string): Promise<Worker> {
        return this.client.request<Worker>('GET', '/v1/nodes/' + encodeURIComponent(id) + '/status');
    }

    drain(id: string): Promise<Worker> {
        return this.client.request<Worker>('POST', '/v1/nodes/' + encodeURIComponent(id) + '/drain');
    }

    resume(id: string): Promise<Worker> {
        return this.client.request<Worker>('POST', '/v1/nodes/' + encodeURIComponent(id) + '/resume');
    }
}

export class Parallax {
    private readonly url: string;
    private token: string;
    private readonly transport: typeof fetch;
    private readonly refreshToken?: string;
    private expiresAt = 0;
    private renewal?: Promise<void>;

    readonly jobs: Jobs;
    readonly modules: Modules;
    readonly workers: Workers;

    constructor(origin: string, token = '', transport: typeof fetch = (...args) => fetch(...args), options: {refreshToken?: string} = {}) {
        this.url = normalizeOrigin(origin);
        if (!token.trim() && !options.refreshToken) throw new Error('Parallax token required');
        this.token = token;
        this.transport = transport;
        this.refreshToken = options.refreshToken;
        this.jobs = new Jobs(this);
        this.modules = new Modules(this);
        this.workers = new Workers(this);
    }

    static async connect(options: ConnectOptions | string, token = ''): Promise<Parallax> {
        if (typeof options === 'string') return new Parallax(options, token);
        return new Parallax(options.origin, options.token ?? '', options.fetch ?? ((...args) => fetch(...args)), {refreshToken: options.refreshToken});
    }

    /** @internal */
    async request<T>(method: string, path: string, body?: unknown): Promise<T> {
        if (this.refreshToken && this.expiresAt <= Date.now() / 1000 + 15) {
            this.renewal ??= this.renew(this.refreshToken).finally(() => { this.renewal = undefined; });
            try {
                await this.renewal;
            } catch (error) {
                if (this.expiresAt <= Date.now() / 1000 || (error instanceof APIError && error.status < 500)) throw error;
            }
        }
        return this.send<T>(this.token, method, path, body);
    }

    private async renew(secret: string) {
        const access = await this.send<{token: string; expires_at: number}>(secret, 'POST', '/v1/auth/renew');
        if (!access.token || !Number.isFinite(access.expires_at) || access.expires_at <= Date.now() / 1000) {
            throw new Error('Invalid session renewal response');
        }
        this.token = access.token;
        this.expiresAt = access.expires_at;
    }

    private async send<T>(token: string, method: string, path: string, body?: unknown): Promise<T> {
        const response = await this.transport(this.url + path, {
            method,
            headers: {
                Authorization: 'Bearer ' + token,
                ...(body === undefined ? {} : {'Content-Type': 'application/json'}),
            },
            body: body === undefined ? undefined : JSON.stringify(body),
            redirect: 'error',
            cache: 'no-store',
        });
        if (!response.ok) throw new APIError(response.status);
        if (response.status === 204) return undefined as T;
        return await response.json() as T;
    }

    async run(module: string, input: unknown, options: RunOptions = {}): Promise<Job> {
        return this.jobs.submit(module, input, options);
    }

    whoami(): Promise<Identity> {
        return this.request<Identity>('GET', '/v1/auth/me');
    }

    // Compatibility aliases (deprecated; prefer connect()/run()/jobs/modules/workers).
    deploy(name: string, language: Language, source: string | Uint8Array) { return this.modules.deploy(name, language, source); }
    submit(module: string, input: unknown, node?: string) { return this.jobs.submitJSON(module, input, node ? {target: node} : {}); }
    submitBytes(module: string, input: Uint8Array, node?: string) { return this.jobs.submitBytesJSON(module, input, node ? {target: node} : {}); }
    async job(id: string): Promise<JobJSON> { return this.jobs.getJSON(id); }
    migrate(id: string, target: string, requestId?: string) { return this.jobs.migrateJSON(id, target, {requestId}); }
    recover(id: string, target: string, requestId?: string) { return this.jobs.recoverJSON(id, target, {requestId}); }
    migration(id: string) { return this.jobs.migration(id); }
    cancelMigration(id: string) { return this.jobs.cancelMigration(id); }
    nodes() { return this.workers.list(); }
    node(id: string) { return this.workers.get(id); }
    drain(id: string) { return this.workers.drain(id); }
    resume(id: string) { return this.workers.resume(id); }
}

/** Decodes the raw result bytes, including binary results from Wasm guests. */
export function decodeResultBytes(job: JobJSON | JobSnapshot | Job): Uint8Array | undefined {
    if (job instanceof Job || job instanceof JobSnapshot) return job.resultBytes();
    if (job.result === undefined) return undefined;
    return decodeBase64(job.result);
}

/** Decodes a JSON result from a script guest. */
export function decodeResult<T = unknown>(job: JobJSON | JobSnapshot | Job): T | undefined {
    const bytes = decodeResultBytes(job);
    return bytes === undefined ? undefined : JSON.parse(new TextDecoder().decode(bytes)) as T;
}

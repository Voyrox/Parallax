export type Job = {
    id: string;
    module: string;
    owner: string;
    generation: number;
    sequence: number;
    status: 'running' | 'completed' | 'failed';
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

export class APIError extends Error {
    readonly status: number;

    constructor(status: number) {
        super('Parallax API returned HTTP ' + status);
        this.status = status;
    }
}

function encode(bytes: Uint8Array) {
    let binary = '';
    const chunk = 8192;
    for (let i = 0; i < bytes.length; i += chunk) {
        binary += String.fromCharCode(...bytes.subarray(i, i + chunk));
    }
    return btoa(binary);
}

/** Decodes the raw result bytes, including binary results from Wasm guests. */
export function decodeResultBytes(job: Job): Uint8Array | undefined {
    if (job.result === undefined) return undefined;
    return Uint8Array.from(atob(job.result), c => c.charCodeAt(0));
}

/** Decodes a JSON result from a script guest. */
export function decodeResult<T = unknown>(job: Job): T | undefined {
    const bytes = decodeResultBytes(job);
    return bytes === undefined ? undefined : JSON.parse(new TextDecoder().decode(bytes)) as T;
}

export class Parallax {
    private readonly url: string;
    private token: string;
    private readonly transport: typeof fetch;
    private readonly refreshToken?: string;
    private expiresAt = 0;
    private renewal?: Promise<void>;

    constructor(url: string, token: string, transport: typeof fetch = (...args) => fetch(...args), options: {refreshToken?: string} = {}) {
        const parsed = new URL(url);
        if (parsed.protocol !== 'https:' || parsed.username || parsed.password || parsed.pathname !== '/' || parsed.search || parsed.hash) {
            throw new Error('Parallax requires an HTTPS coordinator origin');
        }
        if (!token.trim() && !options.refreshToken) throw new Error('Parallax token required');
        this.url = parsed.origin;
        this.token = token;
        this.transport = transport;
        this.refreshToken = options.refreshToken;
    }

    private async request<T>(method: string, path: string, body?: unknown): Promise<T> {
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
        return await response.json() as T;
    }

    deploy(name: string, language: Language, source: string | Uint8Array) {
        const code = typeof source === 'string' ? new TextEncoder().encode(source) : source;
        return this.request<Module>('POST', '/v1/modules', {name, language, code: encode(code)});
    }

    submit(module: string, input: unknown, node?: string) {
        const json = JSON.stringify(input);
        if (json === undefined) throw new Error('Input must be JSON serialisable');
        return this.submitBytes(module, new TextEncoder().encode(json), node);
    }

    /** Submits raw guest input without JSON serialization. */
    submitBytes(module: string, input: Uint8Array, node?: string) {
        return this.request<Job>('POST', '/v1/jobs', {
            module,
            input: encode(input),
            ...(node ? {node} : {}),
        });
    }

    job(id: string) {
        return this.request<Job>('GET', '/v1/jobs/' + encodeURIComponent(id));
    }

    migrate(id: string, target: string, requestId?: string) {
        return this.request<Job>('POST', '/v1/jobs/' + encodeURIComponent(id) + '/migrations', {target, ...(requestId ? {request_id: requestId} : {})});
    }

    recover(id: string, target: string, requestId?: string) {
        return this.request<Job>('POST', '/v1/jobs/' + encodeURIComponent(id) + '/recover', {target, ...(requestId ? {request_id: requestId} : {})});
    }

    migration(id: string) {
        return this.request<Migration>('GET', '/v1/jobs/' + encodeURIComponent(id) + '/migration');
    }

    /** Returns the identity associated with the current credentials. */
    whoami() {
        return this.request<Identity>('GET', '/v1/auth/me');
    }

    /** Lists registered workers and their current status. */
    nodes() {
        return this.request<Worker[]>('GET', '/v1/nodes');
    }

    node(id: string) {
        return this.request<Worker>('GET', '/v1/nodes/' + encodeURIComponent(id) + '/status');
    }

    drain(id: string) {
        return this.request<Worker>('POST', '/v1/nodes/' + encodeURIComponent(id) + '/drain');
    }

    resume(id: string) {
        return this.request<Worker>('POST', '/v1/nodes/' + encodeURIComponent(id) + '/resume');
    }

    cancelMigration(id: string) {
        return this.request<Migration>('POST', '/v1/jobs/' + encodeURIComponent(id) + '/migration/cancel');
    }
}

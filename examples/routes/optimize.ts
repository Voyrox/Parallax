// Parallax guest: improve a delivery route with simulated annealing.
// The checkpoint holds the random generator too, so a migrated job follows
// exactly the same search as one that never moved.
export type Stop = { name: string; x: number; y: number };
export type Input = { stops: Stop[]; iterations: number; seed: number };
export type Result = { order: number[]; distance: number; before: number };
type State = { iteration: number; random: number; order: number[]; best: number[]; bestDistance: number };

const ITERATIONS_PER_STEP = 20_000;

export function distance(stops: Stop[], order: number[]) {
    let total = 0;
    for (let i = 0; i < order.length; i++) total += leg(stops, order[i], order[(i + 1) % order.length]);
    return total;
}

function leg(stops: Stop[], a: number, b: number) {
    const dx = stops[a].x - stops[b].x;
    const dy = stops[a].y - stops[b].y;
    return Math.sqrt(dx * dx + dy * dy);
}

export function step(state: State | null, input: Input) {
    const { stops, iterations, seed } = input;
    if (stops.length < 4) throw new Error('a route needs a depot and at least three stops');
    const start = stops.map((_, i) => i);
    const s: State = state ?? { iteration: 0, random: seed >>> 0, order: start, best: start, bestDistance: distance(stops, start) };

    const random = () => { // mulberry32
        s.random = (s.random + 0x6d2b79f5) >>> 0;
        let t = s.random;
        t = Math.imul(t ^ (t >>> 15), t | 1);
        t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
        return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
    };

    const n = stops.length;
    const order = [...s.order];
    let current = distance(stops, order);
    const end = Math.min(s.iteration + ITERATIONS_PER_STEP, iterations);
    for (; s.iteration < end; s.iteration++) {
        const temperature = 20 * Math.pow(0.0005, s.iteration / iterations);
        // Reverse a section of the route; index 0 is the depot and never moves.
        let i = 1 + Math.floor(random() * (n - 1));
        let j = 1 + Math.floor(random() * (n - 1));
        if (i > j) [i, j] = [j, i];
        const after = order[(j + 1) % n];
        const change = leg(stops, order[i - 1], order[j]) + leg(stops, order[i], after)
            - leg(stops, order[i - 1], order[i]) - leg(stops, order[j], after);
        if (change < 0 || random() < Math.exp(-change / temperature)) {
            for (; i < j; i++, j--) [order[i], order[j]] = [order[j], order[i]];
            current += change;
            if (current < s.bestDistance - 1e-9) {
                s.best = [...order];
                s.bestDistance = current;
            }
        }
    }
    s.order = order;
    const result: Result = { order: s.best, distance: distance(stops, s.best), before: distance(stops, start) };
    return { state: s, done: s.iteration >= iterations, result };
}

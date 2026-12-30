// Parallax guest: play a project plan out thousands of times and count how
// many working days each run took.
const TRIALS_PER_STEP = 10_000;

export function step(state, input) {
    const next = state ?? { trials: 0, random: input.seed >>> 0, days: {} };
    const random = () => { // mulberry32
        next.random = (next.random + 0x6d2b79f5) >>> 0;
        let t = next.random;
        t = Math.imul(t ^ (t >>> 15), t | 1);
        t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
        return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
    };
    const end = Math.min(next.trials + TRIALS_PER_STEP, input.trials);
    for (; next.trials < end; next.trials++) {
        let total = 0;
        for (const { best, likely, worst } of input.tasks) total += triangular(random(), best, likely, worst);
        const day = Math.ceil(total);
        next.days[day] = (next.days[day] ?? 0) + 1;
    }
    return { state: next, done: next.trials === input.trials, result: next.days };
}

// Inverse CDF of a triangular distribution over three-point estimates.
function triangular(u, best, likely, worst) {
    if (worst === best) return best;
    const split = (likely - best) / (worst - best);
    return u < split
        ? best + Math.sqrt(u * (worst - best) * (likely - best))
        : worst - Math.sqrt((1 - u) * (worst - best) * (worst - likely));
}

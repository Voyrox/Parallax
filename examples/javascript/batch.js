export function step(state, input) {
    const next = state ?? { cursor: 0, sum: 0 };
    const end = Math.min(next.cursor + 100, input.limit);
    while (next.cursor < end) {
        next.cursor++;
        next.sum += next.cursor;
    }
    return { state: next, done: next.cursor === input.limit, result: next.sum };
}

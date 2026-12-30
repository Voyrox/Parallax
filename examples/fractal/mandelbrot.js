// Parallax guest: render the Mandelbrot set a few rows per checkpoint.
// The result is one byte per pixel: 0 inside the set, otherwise 1-255.
const ROWS_PER_STEP = 8;

export function step(state, input) {
    const { width, height, centerX, centerY, span, maxIterations } = input;
    if (!(width > 0 && height > 0 && width * height <= 250_000)) throw new Error('choose an image of up to 250,000 pixels');
    const next = state ?? { row: 0, rows: [] };
    const end = Math.min(next.row + ROWS_PER_STEP, height);
    for (; next.row < end; next.row++) {
        const pixels = Buffer.alloc(width);
        const ci = centerY + (next.row / height - 0.5) * span * (height / width);
        for (let x = 0; x < width; x++) pixels[x] = shade(centerX + (x / width - 0.5) * span, ci, maxIterations);
        next.rows.push(pixels.toString('base64'));
    }
    const done = next.row === height;
    return { state: done ? { row: next.row } : next, done, result: done ? next.rows : null };
}

function shade(cr, ci, maxIterations) {
    let zr = 0, zi = 0;
    for (let i = 0; i < maxIterations; i++) {
        const zr2 = zr * zr, zi2 = zi * zi;
        if (zr2 + zi2 > 4) return 1 + Math.floor(254 * Math.sqrt(i / maxIterations));
        zi = 2 * zr * zi + ci;
        zr = zr2 - zi2 + cr;
    }
    return 0;
}

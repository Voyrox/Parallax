import { crc32, deflateSync } from 'node:zlib';

function chunk(type, data) {
    const body = Buffer.concat([Buffer.from(type), data]);
    const out = Buffer.alloc(body.length + 8);
    out.writeUInt32BE(data.length);
    body.copy(out, 4);
    out.writeUInt32BE(crc32(body), body.length + 4);
    return out;
}

/** Encodes rows of palette indexes as an 8-bit PNG. The palette holds 256 RGB colours. */
export function encode(rows, palette) {
    const header = Buffer.alloc(13);
    header.writeUInt32BE(rows[0].length, 0);
    header.writeUInt32BE(rows.length, 4);
    header.set([8, 3, 0, 0, 0], 8);
    return Buffer.concat([
        Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
        chunk('IHDR', header),
        chunk('PLTE', Buffer.from(palette.flat())),
        chunk('IDAT', deflateSync(Buffer.concat(rows.flatMap(row => [Buffer.from([0]), row])), { level: 9 })),
        chunk('IEND', Buffer.alloc(0)),
    ]);
}

/** Black for the set itself, then deep blue through orange to white. */
export const palette = Array.from({ length: 256 }, (_, i) => {
    const t = i / 255;
    const wave = (offset, scale) => Math.round(255 * Math.min(1, Math.max(0, scale * (t - offset))));
    return i === 0 ? [0, 0, 0] : [wave(0.12, 2.2), wave(0.25, 1.7), Math.max(wave(0.55, 2.4), Math.round(150 * Math.sin(Math.PI * Math.min(1, t * 2.2))))];
});

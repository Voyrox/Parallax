# Fractal

**Render the Mandelbrot set on whichever machine is free.**

![A spiral-filled region of the Mandelbrot set in blue and orange](preview.png)

Fractal renders an image eight rows at a time and saves a real PNG. Every finished row is in the checkpoint, so the picture can be started on one worker and completed on another.

```text
Rendering 600x400 on node-a
Moving to node-b after checkpoint 10
Finished on node-b after 50 checkpoints; saved mandelbrot.png
```

## Run it

[Start the example cluster](../README.md#start-a-local-cluster), then from the repository root:

```sh
cd examples/fractal
npm install
node render.mjs
```

Choose the output file, or move the job while it renders:

```sh
node render.mjs spiral.png
node render.mjs --node node-a --move-to node-b
```

To explore, change `centerX`, `centerY`, and `span` in [`render.mjs`](render.mjs). A smaller `span` zooms in.

## How it works

- [`render.mjs`](render.mjs) deploys the guest, submits the view, and colours the result using the [JavaScript SDK](../../sdk/typescript/).
- [`mandelbrot.js`](mandelbrot.js) runs on the worker and returns one byte per pixel.
- [`png.mjs`](png.mjs) writes the PNG with Node's built-in `zlib`.

Images are limited to 250,000 pixels because a checkpoint can hold at most 1 MiB. For a larger picture, submit one job per tile.

Run the tests with `npm test`.

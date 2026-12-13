import assert from "node:assert/strict";
import { test } from "node:test";
import { armPixelSample, summarizeLatency } from "./acceptance/input-latency.mjs";

function fixture() {
  let now = 10, pixel = [0, 255, 255, 255], tick, expire, input;
  const host = {
    performance: { now: () => now },
    document: { querySelector: () => ({ getContext: () => ({ getImageData: () => ({ data: pixel }) }) }) },
    addEventListener: (_, callback) => { input = callback; },
    removeEventListener: () => { input = null; },
    requestAnimationFrame: callback => { tick = callback; },
    cancelAnimationFrame: () => { tick = null; },
    setTimeout: callback => { expire = callback; },
    clearTimeout: () => { expire = null; },
  };
  armPixelSample({ type: "keydown", before: 0x00ffff, expected: 0xffff00 }, host);
  return {
    start: () => input({ code: "Space" }),
    draw(rgb) { now += 10; pixel = rgb; tick(); },
    expire: () => expire(),
    done: () => host.pixelSample,
  };
}

test("latency waits for the exact opaque response after the input", async () => {
  const run = fixture();
  run.start();
  run.draw([0, 255, 255, 255]);
  run.draw([0, 0, 0, 255]);
  run.draw([255, 255, 0, 0]);
  run.draw([255, 255, 0, 255]);
  assert.deepEqual(await run.done(), { ms: 40, frames: 4 });
});

test("a missing or unchanged response fails the latency trial", async () => {
  for (const pressed of [true, false]) {
    const run = fixture();
    if (pressed) run.start();
    run.expire();
    assert.match((await run.done()).error, /timeout/);
  }
});

test("latency percentiles use the nearest rank and retain sample order", () => {
  const ms = Array.from({ length: 20 }, (_, i) => 20 - i);
  assert.deepEqual(summarizeLatency(ms), { count: 20, p50: 10, p95: 19, max: 20 });
  assert.equal(ms[0], 20);
});

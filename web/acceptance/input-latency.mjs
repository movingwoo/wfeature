// Playwright serializes this function into the page. Both timestamps use
// the page clock. No input or readback instrumentation ships to players.
export function armPixelSample({ type, before, expected }, host = window) {
  const ctx = host.document.querySelector("#canvas").getContext("2d");
  const pixel = () => {
    const [r, g, b, a] = ctx.getImageData(40, 40, 1, 1).data;
    return a === 255 ? (r << 16) | (g << 8) | b : -1;
  };
  if (before === expected || pixel() !== before) throw new Error("unexpected initial canvas pixel");
  host.pixelSample = new Promise(resolve => {
    let start, request, frames = 0;
    const finish = result => {
      host.clearTimeout(timer);
      host.cancelAnimationFrame(request);
      host.removeEventListener(type, input, true);
      resolve(result);
    };
    const sample = () => {
      frames++;
      if (pixel() === expected) finish({ ms: host.performance.now() - start, frames });
      else request = host.requestAnimationFrame(sample);
    };
    const input = event => {
      if (type.startsWith("key") && (event.code !== "Space" || event.repeat)) return;
      if (type === "pointerdown" && !event.target.closest('[data-key="5"]')) return;
      start = host.performance.now();
      host.removeEventListener(type, input, true);
      if (pixel() !== before) return finish({ error: "canvas changed before input" });
      request = host.requestAnimationFrame(sample);
    };
    const timer = host.setTimeout(() => finish({ error: start === undefined ? "input timeout" : "pixel timeout" }), 3000);
    host.addEventListener(type, input, true);
  });
}

export function summarizeLatency(ms) {
  const sorted = [...ms].sort((a, b) => a - b);
  const rank = fraction => sorted[Math.ceil(fraction * ms.length) - 1];
  return { count: ms.length, p50: rank(0.5), p95: rank(0.95), max: sorted.at(-1) };
}

// The authored Canvas MIDlet fills the screen yellow on press and cyan
// on release. Wait for each edge so a later press cannot satisfy an earlier
// sample. Repeated keys paint magenta and do not qualify.
export async function measureInputLatency(page, pointer, initial) {
  const samples = [];
  if (pointer) {
    const key = page.locator('button[data-key="5"]:visible').first();
    await key.hover();
    const box = await key.boundingBox();
    await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  }
  let before = initial;
  for (let i = 0; i < 20; i++) {
    for (const edge of ["down", "up"]) {
      const type = (pointer ? "pointer" : "key") + edge;
      const expected = edge === "down" ? 0xffff00 : 0x00ffff;
      await page.evaluate(armPixelSample, { type, before, expected });
      if (pointer) await page.mouse[edge]();
      else await page.keyboard[edge]("Space");
      const result = await page.evaluate(() => window.pixelSample);
      if (result.error) throw new Error(`${type} ${i + 1} failed with ${result.error}`);
      samples.push({ edge, ...result });
      before = expected;
    }
  }
  const stats = edge => summarizeLatency(samples.filter(sample => sample.edge === edge).map(sample => sample.ms));
  return { viewport: page.viewportSize(), press: stats("down"), release: stats("up"), samples };
}

// Opt-in live check of one session's sound: the real server, the real page and
// a running AudioContext, rather than the offline renders beside this file.
// No authored fixture makes sound without a test calling it, so a local archive
// that plays on its own is required; it is copied into a scratch library and
// removed again, and nothing names it.
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { copyFileSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import net from "node:net";
import { extname, join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

const [binary, engineName = "chromium"] = process.argv.slice(2);
const archive = process.env.WFEATURE_AUDIO_ARCHIVE;
// A longer run that keeps pressing keys after the three confirms is how a
// title is held in play long enough to show its sustained sound load.
const seconds = Number(process.env.WFEATURE_AUDIO_SECONDS || 12);
const mash = process.env.WFEATURE_AUDIO_KEYS === "mash";
// A page opened over plain HTTP on the network has no AudioWorklet; hiding it
// here exercises the ScriptProcessor the page falls back to.
const noWorklet = process.env.WFEATURE_AUDIO_NO_WORKLET === "1";
// "35/250" keeps the page's thread busy for 35 ms every 250 ms, the way a slow
// phone is busy drawing, to see whether the speaker still gets every buffer.
const [busyMilliseconds = 0, busyPeriod = 0] = (process.env.WFEATURE_AUDIO_BUSY || "").split("/").map(Number);
// Chromium only: slow the page's thread down by this factor, as a phone would.
const throttle = Number(process.env.WFEATURE_AUDIO_THROTTLE || 0);
// "12000/250" stops the page's thread once, 12 s after load for 250 ms, the way
// a Wi-Fi spike or a long frame delays one batch, to see the delay it leaves.
const [stallAt = 0, stallMilliseconds = 0] = (process.env.WFEATURE_AUDIO_STALL || "").split("/").map(Number);
if (!binary || !archive || !process.env.PLAYWRIGHT_MODULE) {
  throw new Error("Usage: WFEATURE_AUDIO_ARCHIVE=/path/to/archive PLAYWRIGHT_MODULE=/path/to/playwright/index.mjs node web/acceptance/audio-live.mjs DEBUG_SERVER [chromium|webkit]");
}
const { [engineName]: engine } = await import(pathToFileURL(resolve(process.env.PLAYWRIGHT_MODULE)));
assert.ok(engine && ["chromium", "webkit"].includes(engineName), "unsupported browser engine");
const run = `audio-live-${engineName}-${Date.now()}`;
const output = resolve("var/acceptance", run);
const games = resolve("var/games", `.${run}`), ext = resolve("var/ext", run), saves = resolve("var/savedata", run);
for (const directory of [output, join(games, "library"), ext, saves]) mkdirSync(directory, { recursive: true });
const game = `probe${extname(archive).toLowerCase()}`;
copyFileSync(archive, join(games, "library", game));

const listener = net.createServer();
await new Promise(done => listener.listen(0, "127.0.0.1", done));
const port = listener.address().port;
await new Promise(done => listener.close(done));
const origin = `http://127.0.0.1:${port}`;
const server = spawn(resolve(binary), ["-addr", `127.0.0.1:${port}`, "-games", games, "-ext", ext,
  "-saves", join(saves, "ktf"), "-logs", join(output, "logs"), "-web", join(output, "no-external-web"), "-open=false"]);
let logs = "", browser;
server.stdout.on("data", data => { logs += data; });
server.stderr.on("data", data => { logs += data; });
const pause = ms => new Promise(done => setTimeout(done, ms));
const result = { engine: engineName, checks: [], errors: [] };
const check = name => { result.checks.push(name); console.log(`PASS ${engineName}: ${name}`); };
try {
  for (let i = 0; ; i++) {
    try { if ((await fetch(`${origin}/api/status`)).ok) break; } catch {}
    if (i === 100 || server.exitCode !== null) throw new Error("server did not start");
    await pause(50);
  }
  // Chromium otherwise keeps a context created before a gesture suspended;
  // the click that starts the game is the gesture WebKit needs.
  browser = await engine.launch({ headless: true,
    args: engineName === "chromium" ? ["--autoplay-policy=no-user-gesture-required"] : [] });
  const context = await browser.newContext({ viewport: { width: 1280, height: 1000 } });
  await context.addInitScript(({ hide, busy, period, stallAt, stall }) => {
    if (hide) {
      Object.defineProperty(BaseAudioContext.prototype, "audioWorklet", { configurable: true, get: () => undefined });
    }
    if (stall > 0) {
      setTimeout(() => {
        const end = performance.now() + stall;
        while (performance.now() < end) { /* one long stall */ }
      }, stallAt);
    }
    if (busy > 0 && period > 0) {
      setInterval(() => {
        const end = performance.now() + busy;
        while (performance.now() < end) { /* busy, as a slow frame */ }
      }, period);
    }
    const probe = window.audioProbe = { sockets: [], sent: {}, soundPackets: 0, soundBytes: 0, errors: [],
      contexts: [], starts: 0, scheduledStarts: 0, lateStarts: 0, minimumLead: null, maximumLead: null,
      live: 0, maximumLive: 0, peak: 0, clippedReads: 0, meters: [],
      modules: [], processors: [], fmNotes: 0, fmOwnVoiceNotes: 0, fmVoices: 0, fmLateNotes: 0, fmMinimumLead: null, fmMaximumLead: null,
      waves: 0, waveVelocities: 0, hostModes: [], timedCommands: 0, renderLate: 0, renderLateMaximum: 0,
      callbacks: 0, lateCallbacks: 0, noteLeads: [] };
    // A ScriptProcessor buffer handed over after its playback began is a
    // dropout, whichever thread rendered it.
    const handler = window.ScriptProcessorNode && Object.getOwnPropertyDescriptor(ScriptProcessorNode.prototype, "onaudioprocess");
    if (handler?.set) {
      Object.defineProperty(ScriptProcessorNode.prototype, "onaudioprocess", {
        configurable: true,
        get() { return handler.get.call(this); },
        set(listener) {
          handler.set.call(this, typeof listener !== "function" ? listener : event => {
            listener(event);
            probe.callbacks++;
            if (this.context.currentTime > event.playbackTime) probe.lateCallbacks++;
          });
        },
      });
    }
    const createScriptProcessor = BaseAudioContext.prototype.createScriptProcessor;
    if (createScriptProcessor) {
      BaseAudioContext.prototype.createScriptProcessor = function (...args) {
        probe.processors.push(args);
        return createScriptProcessor.apply(this, args);
      };
    }
    // The FM synthesizer runs in a worklet where it can: record the module.
    if (window.AudioWorklet) {
      const addModule = AudioWorklet.prototype.addModule;
      AudioWorklet.prototype.addModule = function (url, ...rest) {
        const entry = { url: String(url), loaded: false };
        probe.modules.push(entry);
        return addModule.call(this, url, ...rest).then(value => { entry.loaded = true; return value; });
      };
    }
    const NativeSocket = window.WebSocket;
    window.WebSocket = class extends NativeSocket {
      constructor(...args) {
        super(...args);
        probe.sockets.push(this);
        this.addEventListener("message", event => {
          if (typeof event.data === "string") {
            try {
              const message = JSON.parse(event.data);
              if (message.kind === "error") probe.errors.push(message);
            } catch {}
            return;
          }
          // "WFA2": a binary sound batch; see audio-stream.js.
          const view = new DataView(event.data);
          if (view.byteLength >= 4 && view.getUint32(0) === 0x57464132) {
            probe.soundPackets++;
            probe.soundBytes += view.byteLength;
          }
        });
      }
      send(data) {
        try {
          const kind = JSON.parse(data).kind;
          probe.sent[kind] = (probe.sent[kind] ?? 0) + 1;
        } catch {}
        return super.send(data);
      }
    };
    for (const name of ["AudioContext", "webkitAudioContext"]) {
      const Native = window[name];
      if (!Native) continue;
      window[name] = class extends Native {
        constructor(...args) {
          super(...args);
          probe.contexts.push(this);
          // Everything the page connects to the speakers is also summed here,
          // so the meter reads the mix the listener hears before the device.
          this.meter = this.createAnalyser();
          this.meter.fftSize = 32768;
          probe.meters.push(this.meter);
        }
      };
    }
    const connect = AudioNode.prototype.connect;
    AudioNode.prototype.connect = function (target, ...rest) {
      const result = connect.call(this, target, ...rest);
      if (target === this.context.destination && this.context.meter && this !== this.context.meter) {
        connect.call(this, this.context.meter);
      }
      return result;
    };
    const frame = new Float32Array(32768);
    setInterval(() => {
      for (const meter of probe.meters) {
        meter.getFloatTimeDomainData(frame);
        let over = false;
        for (const sample of frame) {
          const level = Math.abs(sample);
          if (level > probe.peak) probe.peak = level;
          over ||= level > 1;
        }
        // Reads overlap, so a read is counted rather than its samples.
        if (over) probe.clippedReads++;
      }
    }, 250);
    // How far ahead of the render clock each source is started. Zero means
    // "now"; a negative lead beyond the page's 5 ms tolerance is a late start.
    for (const Node of [window.OscillatorNode, window.AudioBufferSourceNode]) {
      const start = Node.prototype.start;
      Node.prototype.start = function (when = 0, ...rest) {
        probe.starts++;
        probe.live++;
        probe.maximumLive = Math.max(probe.maximumLive, probe.live);
        this.addEventListener("ended", () => { probe.live--; }, { once: true });
        if (when > 0) {
          const lead = when - this.context.currentTime;
          probe.scheduledStarts++;
          if (lead < -0.005) probe.lateStarts++;
          probe.minimumLead = probe.minimumLead === null ? lead : Math.min(probe.minimumLead, lead);
          probe.maximumLead = probe.maximumLead === null ? lead : Math.max(probe.maximumLead, lead);
        }
        return start.call(this, when, ...rest);
      };
    }
  }, { hide: noWorklet, busy: busyMilliseconds, period: busyPeriod, stallAt, stall: stallMilliseconds });
  const page = await context.newPage();
  page.on("pageerror", error => result.errors.push(error.message));
  if (throttle > 1 && engineName === "chromium") {
    await (await context.newCDPSession(page)).send("Emulation.setCPUThrottlingRate", { rate: throttle });
  }
  await page.goto(origin);
  // The page's own PageAudio is the module this import returns. Wrapping its
  // window check records, for the first batches and every refusal, when the
  // batch was examined on the page clock, the render clock and the batch's
  // own presentation times: a late page and a jumping server look different.
  await page.evaluate(async () => {
    const { PageAudio } = await import("/audio.js");
    // Every command reaches the synthesizer through its host's post, in a
    // worklet or a ScriptProcessor alike: count the notes and voices there,
    // with each note's lead.
    const { FMHost } = await import("/fm-host.js");
    const post = FMHost.prototype.post;
    FMHost.prototype.post = function (command) {
      if (!audioProbe.hostModes.includes(this.mode)) audioProbe.hostModes.push(this.mode);
      // A timed command for a time the synthesizer has already rendered takes
      // effect late: its note starts that far into it. On the page's thread
      // that is the end of the last buffer; a worklet renders at the clock.
      if (["on", "off", "cut", "bend", "depth"].includes(command?.op) && Number.isFinite(command.at) && this.mode !== "pending") {
        audioProbe.timedCommands++;
        const late = (this.synth ? this.synth.time : this.context.currentTime) - command.at;
        if (late > 1e-6) {
          audioProbe.renderLate++;
          audioProbe.renderLateMaximum = Math.max(audioProbe.renderLateMaximum, late);
        }
      }
      if (command?.op === "define") audioProbe.fmVoices++;
      if (command?.op === "on") {
        audioProbe.fmNotes++;
        if (command.slot) audioProbe.fmOwnVoiceNotes++;
        if (command.at > 0) {
          const lead = command.at - this.context.currentTime;
          if (audioProbe.noteLeads.length < 20000) audioProbe.noteLeads.push([performance.now(), lead]);
          if (lead < -0.005) audioProbe.fmLateNotes++;
          audioProbe.fmMinimumLead = audioProbe.fmMinimumLead === null ? lead : Math.min(audioProbe.fmMinimumLead, lead);
          audioProbe.fmMaximumLead = audioProbe.fmMaximumLead === null ? lead : Math.max(audioProbe.fmMaximumLead, lead);
        }
      }
      return post.call(this, command);
    };
    // Waves, and how many arrived with their stream note's velocity; every
    // argument is passed on.
    const playWave = PageAudio.prototype.playWave;
    PageAudio.prototype.playWave = function (...args) {
      audioProbe.waves++;
      if (args[7] > 0) audioProbe.waveVelocities++;
      return playWave.apply(this, args);
    };
    // The debug log view keeps only its last lines, and a long run pushes the
    // first timing reports out of it, so every report is copied as it lands.
    audioProbe.timingLines = [];
    const view = document.querySelector("#log-view");
    const marker = "audio playout timing: ";
    const collect = row => {
      const line = row.textContent || "";
      if (line.includes(marker)) audioProbe.timingLines.push(line.slice(line.indexOf(marker) + marker.length));
    };
    view?.querySelectorAll(".log-line").forEach(collect);
    new MutationObserver(records => {
      for (const record of records) record.addedNodes.forEach(node => { if (node.nodeType === 1) collect(node); });
    }).observe(view, { childList: true });
    const recordTiming = PageAudio.prototype.recordTiming;
    audioProbe.batches = [];
    // A late batch holding only its frontier is reported with its reason and
    // a flag saying the anchor moved instead; every argument is passed on.
    PageAudio.prototype.recordTiming = function (events, anchor, current, fresh, refused, ...rest) {
      const reanchored = rest[0] === true;
      if (audioProbe.batches.length < 160 || refused) {
        audioProbe.batches.push({ page: performance.now() / 1000, current, fresh,
          refused: reanchored ? null : refused, reanchored,
          anchorAudio: anchor.audio, anchorPresentation: anchor.presentation,
          first: events[0]?.at, clock: events.at(-1)?.at, events: events.length - 1 });
      }
      return recordTiming.call(this, events, anchor, current, fresh, refused, ...rest);
    };
  });
  await page.locator("#game-select").selectOption(`games/library/${game}`);
  await page.locator("#game-start").click();
  await page.waitForFunction(() => !document.querySelector("#restart").classList.contains("hidden"));
  // The same three confirm presses as the real-scene probe, two seconds apart,
  // so a title waiting on a key reaches whatever plays next.
  for (const at of [2000, 3000, 3000]) {
    await pause(at);
    await page.keyboard.down("Space");
    await pause(120);
    await page.keyboard.up("Space");
  }
  const keys = ["Space", "ArrowUp", "Space", "ArrowRight", "Digit5", "ArrowDown", "Space", "ArrowLeft"];
  for (let at = 8000, index = 0; at < (seconds - 4) * 1000 && mash; at += 400, index++) {
    await page.keyboard.down(keys[index % keys.length]);
    await pause(120);
    await page.keyboard.up(keys[index % keys.length]);
    await pause(280);
  }
  await pause(Math.max(4000, mash ? 4000 : (seconds - 8) * 1000));
  const observed = await page.evaluate(() => ({
    url: audioProbe.sockets.at(-1)?.url,
    sent: audioProbe.sent,
    soundPackets: audioProbe.soundPackets,
    soundBytes: audioProbe.soundBytes,
    errors: audioProbe.errors,
    contexts: audioProbe.contexts.map(context => ({ state: context.state, time: context.currentTime,
      sampleRate: context.sampleRate, baseLatency: context.baseLatency ?? null })),
    starts: audioProbe.starts,
    modules: audioProbe.modules,
    processors: audioProbe.processors,
    fmNotes: audioProbe.fmNotes,
    fmOwnVoiceNotes: audioProbe.fmOwnVoiceNotes,
    waves: audioProbe.waves,
    waveVelocities: audioProbe.waveVelocities,
    hostModes: audioProbe.hostModes,
    timedCommands: audioProbe.timedCommands,
    renderLate: audioProbe.renderLate,
    renderLateMaximum: audioProbe.renderLateMaximum,
    callbacks: audioProbe.callbacks,
    lateCallbacks: audioProbe.lateCallbacks,
    noteLeads: audioProbe.noteLeads,
    fmVoices: audioProbe.fmVoices,
    fmLateNotes: audioProbe.fmLateNotes,
    fmMinimumLead: audioProbe.fmMinimumLead,
    fmMaximumLead: audioProbe.fmMaximumLead,
    scheduledStarts: audioProbe.scheduledStarts,
    lateStarts: audioProbe.lateStarts,
    minimumLead: audioProbe.minimumLead,
    maximumLead: audioProbe.maximumLead,
    batches: audioProbe.batches,
    maximumLive: audioProbe.maximumLive,
    peak: audioProbe.peak,
    clippedReads: audioProbe.clippedReads,
    timing: audioProbe.timingLines.map(line => JSON.parse(line)),
  }));
  result.observed = { ...observed, timing: undefined, batches: undefined, noteLeads: undefined, timingReports: observed.timing.length };
  result.noteLeads = observed.noteLeads;
  if (stallMilliseconds > 0) {
    // How far ahead notes were placed before the stall, in the ten seconds
    // after it, and from twelve seconds after it to the end.
    const median = list => list.length ? [...list].sort((a, b) => a - b)[list.length >> 1] : NaN;
    const span = (from, to) => observed.noteLeads.filter(([at]) => at >= from && at < to).map(([, lead]) => lead);
    const [before, after, later] = [span(0, stallAt), span(stallAt, stallAt + 10000), span(stallAt + 12000, Infinity)];
    console.log(`${engineName}: note lead before the stall ${median(before).toFixed(3)} s (${before.length}), ` +
      `in the 10 s after ${median(after).toFixed(3)} s (${after.length}), from 12 s after ${median(later).toFixed(3)} s (${later.length})`);
    // How the lead came back: its median in each second from the stall on.
    const seconds = [];
    for (let from = stallAt; from < stallAt + 12000; from += 1000) seconds.push(median(span(from, from + 1000)));
    console.log(`${engineName}: note lead in each second from the stall ${seconds.map(lead => Number.isNaN(lead) ? "-" : lead.toFixed(3)).join(" ")}`);
  }
  result.reports = observed.timing;
  result.batches = observed.batches;

  const query = new URL(observed.url).searchParams;
  for (const [key, value] of [["protocol", "2"], ["sound", "resume"], ["timing", "1"], ["pcm", "1"], ["phase", "1"], ["voice", "1"], ["wavevelocity", "1"], ["compactvoice", "1"]]) {
    assert.equal(query.get(key), value, `${key} in ${observed.url}`);
  }
  check("the page negotiated protocol 2 with resumable, timed, routed, phased, voiced and wave-velocity sound");

  assert.ok(observed.soundPackets > 0, "no binary sound batch arrived");
  assert.equal(observed.contexts.length > 0 && observed.contexts.at(-1).state, "running", JSON.stringify(observed.contexts));
  assert.ok(observed.contexts.at(-1).time > 1, "the render clock did not advance");
  check(`${observed.soundPackets} sound batches reached a running AudioContext`);

  if (noWorklet) {
    assert.deepEqual(observed.processors.map(args => args[2]), [32], JSON.stringify(observed.processors));
    assert.ok(observed.peak > 0, "the page's ScriptProcessor rendered nothing");
    check("without a worklet the FM synthesizer renders in a ScriptProcessor");
    // Reported, not asserted: how often the speaker got a buffer late, and
    // how many commands came after the synthesizer had rendered their time.
    console.log(`${engineName}: ${observed.lateCallbacks} of ${observed.callbacks} ScriptProcessor buffers handed over late; ` +
      `${observed.renderLate} of ${observed.timedCommands} timed commands after the render frontier (at most ${(observed.renderLateMaximum * 1000).toFixed(1)} ms)`);
  } else {
    assert.ok(observed.modules.some(module => module.loaded && /fm-synth\.js$/.test(module.url)), JSON.stringify(observed.modules));
    check("the FM synthesizer runs in an AudioWorklet");
  }
  assert.ok(observed.scheduledStarts + observed.fmNotes > 0, `no source or note was scheduled (${observed.starts} immediate starts)`);
  assert.equal(observed.lateStarts, 0, `late source starts, minimum lead ${observed.minimumLead}`);
  assert.equal(observed.fmLateNotes, 0, `late synthesizer notes, minimum lead ${observed.fmMinimumLead}`);
  if (observed.scheduledStarts) {
    check(`${observed.scheduledStarts} sources started ahead of the render clock (lead ${observed.minimumLead.toFixed(3)}–${observed.maximumLead.toFixed(3)} s)`);
  }
  if (observed.fmNotes) {
    check(`${observed.fmNotes} notes (${observed.fmOwnVoiceNotes} on ${observed.fmVoices} of the score's own voices) posted ahead of the render clock (lead ${observed.fmMinimumLead.toFixed(3)}–${observed.fmMaximumLead.toFixed(3)} s)`);
    assert.ok(observed.peak > 0, "notes were posted but the mix stayed silent");
  }
  if (observed.waves) check(`${observed.waves} waves played, ${observed.waveVelocities} with their stream note's velocity`);
  // Reported, not asserted: how many sources were ever alive at once, and how
  // loud the mix got before the device, at the page's default sliders.
  console.log(`${engineName}: at most ${observed.maximumLive} sources alive at once; mix peak ${observed.peak.toFixed(3)}, ${observed.clippedReads} meter reads over full scale`);

  // Fold every report into totals. A report covers the batches since the one
  // before it, so the sum is the whole run.
  const totals = { batches: 0, admitted: 0, reanchored: 0, refused: { late: 0, future: 0, range: 0 }, events: 0, not_late: 0,
    late_le_5ms: 0, late_le_20ms: 0, late_le_100ms: 0, late_gt_100ms: 0, max_event_late_ms: 0, anchor_earlier_ms: 0, anchor_later_ms: 0 };
  for (const report of observed.timing) {
    for (const group of [report.anchored, report.continuing]) {
      for (const key of ["batches", "admitted", "reanchored", "events", "not_late", "late_le_5ms", "late_le_20ms", "late_le_100ms", "late_gt_100ms", "anchor_earlier_ms", "anchor_later_ms"]) {
        totals[key] += group[key] ?? 0;
      }
      for (const reason of ["late", "future", "range"]) totals.refused[reason] += group.refused[reason];
      totals.max_event_late_ms = Math.max(totals.max_event_late_ms, group.max_event_late_ms);
    }
  }
  result.timing = totals;
  assert.ok(observed.timing.length > 0, "the debug page reported no playout timing");
  assert.ok(totals.admitted > 0 && totals.events > 0, JSON.stringify(totals));
  check(`debug timing: ${totals.admitted}/${totals.batches} batches admitted, ${totals.reanchored} re-anchored, ` +
    `${totals.events} events, ${totals.late_gt_100ms} over 100 ms late, anchor moved ${totals.anchor_earlier_ms.toFixed(1)} ms earlier and ${totals.anchor_later_ms.toFixed(1)} ms later, recovery requests ${observed.sent.audioResume ?? 0}`);

  assert.deepEqual(observed.errors, []);
  assert.deepEqual(result.errors, []);
  result.passed = true;
} catch (error) {
  result.failure = error.stack;
  throw error;
} finally {
  await browser?.close();
  if (server.exitCode === null) {
    await new Promise(done => { server.once("exit", done); server.kill("SIGTERM"); });
  }
  writeFileSync(join(output, "server.log"), logs);
  writeFileSync(join(output, "result.json"), JSON.stringify(result, null, 2));
  for (const directory of [games, ext, saves]) rmSync(directory, { recursive: true, force: true });
  console.log(`Live audio report: ${output}`);
}

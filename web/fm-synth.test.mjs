import assert from "node:assert/strict";
import { test } from "node:test";

import { FMSynth, FM_LANES, decodeVoice, fallbackVoice } from "./fm-synth.js";

const RATE = 48000;
const BLOCK = 128;

// operator lays out one operator in the canonical encoding's seventeen bytes.
const operator = ({ multiple = 1, detune = 0, totalLevel = 0, attack = 15, decay = 0, sustainRate = 0, release = 7,
  sustainLevel = 0, keyScaleLevel = 0, keyScaleRate = 0, wave = 0, feedback = 0, tremolo = 0, tremoloDepth = 0,
  vibrato = 0, vibratoDepth = 0, ignoreKeyOff = 0 } = {}) =>
  [multiple, detune, totalLevel, attack, decay, sustainRate, release, sustainLevel, keyScaleLevel, keyScaleRate,
    wave, feedback, tremolo, tremoloDepth, vibrato, vibratoDepth, ignoreKeyOff];
const encode = (algorithm, operators, { lfo = 0, basicOctave = 1 } = {}) =>
  Uint8Array.from([1, algorithm, lfo, basicOctave, ...operators.flat()]);
// A plain sine: two parallel operators, the second at the quietest level
// with the same envelope, so it ends when the first does.
const sine = (carrier = {}) => encode(1, [operator(carrier), operator({ ...carrier, totalLevel: 63 })]);

const lanes = () => Array.from({ length: FM_LANES }, () => new Float32Array(BLOCK));
const render = (synth, seconds, from = 0, lane = 0) => {
  const output = [];
  const buffers = lanes();
  const blocks = Math.round(seconds * RATE / BLOCK);
  for (let block = 0; block < blocks; block++) {
    synth.render(buffers, BLOCK, from + block * BLOCK / RATE);
    output.push(...buffers[lane]);
  }
  return Float32Array.from(output);
};
const crossings = samples => {
  let count = 0;
  for (let index = 1; index < samples.length; index++) if (samples[index - 1] < 0 !== samples[index] < 0) count++;
  return count;
};
const peak = samples => samples.reduce((max, value) => Math.max(max, Math.abs(value)), 0);
const synth = () => {
  const result = new FMSynth(RATE);
  result.ended = [];
  result.onEnded = id => result.ended.push(id);
  return result;
};
const define = (target, data, slot = 1, sound = 5) => target.handle({ op: "define", sound, slot, data });
const on = (target, fields = {}) => target.handle({ op: "on", id: 1, at: 0, lane: 0, sound: 5, slot: 1, pitch: 69, velocity: 127, ...fields });

test("the canonical voice encoding is read and anything out of range refused", () => {
  const two = encode(0, [operator({ multiple: 2, totalLevel: 20, wave: 16 }), operator({ release: 4 })], { lfo: 3, basicOctave: 0 });
  const voice = decodeVoice(two);
  assert.equal(voice.algorithm, 0);
  assert.equal(voice.lfo, 3);
  assert.equal(voice.basicOctave, 0);
  assert.equal(voice.operators.length, 2);
  assert.equal(voice.operators[0].multiple, 2);
  assert.equal(voice.operators[0].wave, 16);
  assert.equal(voice.operators[1].release, 4);
  assert.equal(decodeVoice(encode(5, [operator(), operator(), operator(), operator()])).operators.length, 4);
  for (let position = 0; position < two.length; position++) {
    const bad = Uint8Array.from(two);
    bad[position] = 255;
    assert.equal(decodeVoice(bad), null, `byte ${position} out of range was read`);
  }
  assert.equal(decodeVoice(two.slice(0, -1)), null);
  assert.equal(decodeVoice(Uint8Array.from([...two, 0])), null);
  assert.equal(decodeVoice(encode(2, [operator(), operator()])), null, "a four-operator algorithm needs four operators");
  assert.equal(decodeVoice(null), null);
});

test("a sine voice sounds its pitch at its level and the lane it was given", () => {
  const target = synth();
  define(target, sine());
  on(target, { lane: 3 });
  const samples = render(target, 1, 0, 3);
  assert.ok(Math.abs(crossings(samples) - 880) <= 2, `crossings ${crossings(samples)}`);
  assert.ok(Math.abs(peak(samples) - 0.25) < 0.01, `peak ${peak(samples)}`);
  const other = render(synth(), 0.01, 0, 0);
  assert.equal(peak(other), 0);
});

test("basic octave, multiple and lane bend move the pitch", () => {
  for (const [voice, ratio, expected] of [
    [encode(1, [operator(), operator({ totalLevel: 63 })], { basicOctave: 0 }), 1, 1760],
    [sine({ multiple: 2 }), 1, 1760],
    [sine({ multiple: 0 }), 1, 440],
    [sine(), 2, 1760],
  ]) {
    const target = synth();
    define(target, voice);
    target.handle({ op: "lane", lane: 0, ratio, depth: 0 });
    on(target);
    const count = crossings(render(target, 1));
    assert.ok(Math.abs(count - expected) <= 3, `${count} crossings, want ${expected}`);
  }
});

test("all sixteen multiplier codes sound their assigned ratio at both output rates", () => {
  const ratios = [0.5, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 10, 12, 12, 15, 15];
  for (const rate of [44100, 48000]) {
    for (const [multiple, ratio] of ratios.entries()) {
      const target = new FMSynth(rate);
      define(target, sine({ multiple }));
      on(target, { pitch: 45 }); // 110 Hz
      const output = new Float32Array(rate);
      target.render([output], rate, 0);
      const count = crossings(output);
      assert.ok(Math.abs(count - 220 * ratio) <= 2, `rate ${rate}, code ${multiple}, ${count} crossings`);
    }
  }
});

// Isolate one operator and sample the second cycle, after the initial gain
// ramp. At 375 Hz a cycle is exactly one 128-frame block. Phase advances
// before the sample, so index 7 is the first sixteenth of the cycle.
const cycle = wave => {
  const target = synth();
  define(target, encode(1, [operator({ wave }), operator({ attack: 0 })]));
  target.handle({ op: "lane", lane: 0, ratio: 375 / 440 });
  on(target);
  return render(target, 2 * BLOCK / RATE).slice(BLOCK).map(value => value * 4);
};

test("the fixed FM waveforms follow the lobes, ramps and gaps in the waveform chart", () => {
  // Eight probes per cycle, at odd sixteenths. The two faster lobes
  // need an extra probe near the origin to distinguish their curvatures.
  const a = Math.sin(Math.PI / 8), b = Math.cos(Math.PI / 8), c = Math.SQRT1_2;
  const shapes = [
    [a, b, b, a, -a, -b, -b, -a],
    [a, b, b, a, 0, 0, 0, 0],
    [a, b, b, a, a, b, b, a],
    [a, b, 0, 0, a, b, 0, 0],
    [c, c, -c, -c, 0, 0, 0, 0],
    [c, c, c, c, 0, 0, 0, 0],
    [1, 1, 1, 1, -1, -1, -1, -1],
    [1 / 2, 1 / 8, 1 / 32, 1 / 128, -1 / 128, -1 / 32, -1 / 8, -1 / 2],
    [c, 1, 1, c, -c, -1, -1, -c],
    [c, 1, 1, c, 0, 0, 0, 0],
    [c, 1, 1, c, c, 1, 1, c],
    [c, 1, 0, 0, c, 1, 0, 0],
    [1, 1, -1, -1, 0, 0, 0, 0],
    [1, 1, 1, 1, 0, 0, 0, 0],
    [1, 1, 1, 1, 0, 0, 0, 0],
    null,
    [0.25, 0.75, 0.75, 0.25, -0.25, -0.75, -0.75, -0.25],
    [0.25, 0.75, 0.75, 0.25, 0, 0, 0, 0],
    [0.25, 0.75, 0.75, 0.25, 0.25, 0.75, 0.75, 0.25],
    [0.25, 0.75, 0, 0, 0.25, 0.75, 0, 0],
    [0.5, 0.5, -0.5, -0.5, 0, 0, 0, 0],
    [0.5, 0.5, 0.5, 0.5, 0, 0, 0, 0],
    [1, 1, 0, 0, 1, 1, 0, 0],
    null,
    [0.125, 0.375, 0.625, 0.875, -0.875, -0.625, -0.375, -0.125],
    [0.125, 0.375, 0.625, 0.875, 0, 0, 0, 0],
    [0.125, 0.375, 0.625, 0.875, 0.125, 0.375, 0.625, 0.875],
    [0.25, 0.75, 0, 0, 0.25, 0.75, 0, 0],
    [0.25, 0.75, -0.75, -0.25, 0, 0, 0, 0],
    [0.25, 0.75, 0.25, 0.75, 0, 0, 0, 0],
    [1, 1, 0, 0, 0, 0, 0, 0],
  ];
  for (const [wave, expected] of shapes.entries()) {
    if (!expected) continue;
    const samples = cycle(wave);
    assert.ok(samples.every(value => Math.abs(value) <= 1), `wave ${wave}`);
    for (const [index, value] of expected.entries()) {
      const actual = samples[7 + index * 16];
      assert.ok(Math.abs(actual - value) < 1e-6, `wave ${wave}, probe ${index}: ${actual} vs ${value}`);
    }
  }
  assert.ok(Math.abs(cycle(13)[3] - c) < 1e-6);
  assert.equal(cycle(14)[3], 1);
});

test("the three user waveform slots without sample data fall back to wave 7", () => {
  for (const wave of [15, 23, 31]) assert.deepEqual(cycle(wave), cycle(7));
});

test("a modulator moving phase by four cycles in either direction preserves the waveform", () => {
  for (const wave of [3, 8, 13, 16, 19, 22, 24, 27, 30]) {
    const target = synth();
    define(target, encode(0, [operator({ wave: 6 }), operator({ wave })]));
    target.handle({ op: "lane", lane: 0, ratio: 375 / 440 });
    on(target);
    const samples = render(target, 2 * BLOCK / RATE).slice(BLOCK).map(value => value * 4);
    assert.deepEqual(samples, cycle(wave), `wave ${wave}`);
  }
});

test("whole-cycle modulation preserves fractional phases at both output rates", () => {
  // Middle C advances by a nonintegral number of table entries. The
  // negative half of a full-level square moves the carrier back four cycles.
  for (const rate of [44100, 48000]) {
    const play = attack => {
      const target = new FMSynth(rate);
      define(target, encode(0, [operator({ wave: 6, attack }), operator({ wave: 22 })]));
      on(target, { pitch: 60 });
      const lane = new Float32Array(rate);
      target.render([lane], lane.length, 0);
      return lane.subarray(BLOCK);
    };
    const plain = play(0), modulated = play(15);
    assert.ok(peak(plain) > 0);
    assert.equal(modulated.findIndex((value, i) => value !== plain[i]), -1, `rate ${rate}`);
  }
});

test("whole-cycle feedback matches the path without feedback at middle C", () => {
  // At feedback 7 a full-level square shifts its phase by the sum
  // of its two previous samples, always a whole number of cycles.
  const play = feedback => {
    const target = synth();
    define(target, encode(1, [operator({ wave: 6, feedback }), operator({ attack: 0 })]));
    on(target, { pitch: 60 });
    const samples = new Float32Array(RATE);
    target.render([samples], samples.length, 0);
    return samples.subarray(BLOCK);
  };
  const plain = play(0), fedBack = play(7);
  assert.ok(peak(plain) > 0);
  assert.equal(fedBack.findIndex((value, i) => value !== plain[i]), -1);
});

test("algorithm 3 sums both modulator outputs before driving the carrier", () => {
  const target = synth();
  const pulse = operator({ wave: 6, totalLevel: 34 });
  define(target, encode(3, [pulse, operator({ attack: 0 }), pulse, operator()]));
  target.handle({ op: "lane", lane: 0, ratio: 375 / 440 });
  on(target);
  const samples = render(target, 2 * BLOCK / RATE);
  // Exactly at the cycle boundary both pulses are positive and the
  // carrier phase is zero. Allow one step of the sine table.
  const cycles = 4 * 2 * 10 ** (-34 * 0.75 / 20);
  assert.ok(Math.abs(samples.at(-1) * 4 - Math.sin(2 * Math.PI * cycles)) < 2 * Math.PI / 4096);
});

test("total level and octave scaling add to the envelope without rounding down the attenuation", () => {
  for (const [keyScaleLevel, db] of [0, 3, 1.5, 6].entries()) {
    const target = synth();
    define(target, sine({ totalLevel: 5, keyScaleLevel, decay: 6, sustainLevel: 2 }));
    on(target, { pitch: 60 });
    render(target, BLOCK / RATE);
    const [carrier] = target.voices.find(voice => voice.active).operators;
    const level = 10 ** (-(5 * 0.75 + db + carrier.attenuation) / 20);
    assert.ok(Math.abs(carrier.gain - level) < 0.00001, `scaling ${keyScaleLevel}, gain ${carrier.gain} vs ${level}`);
  }
});

test("a zero sustain level starts sustain decay even if the decay rate is zero on resume", () => {
  for (const age of [0, 0.25]) {
    const target = synth();
    define(target, sine({ decay: 0, sustainLevel: 0, sustainRate: 10 }));
    on(target, { age });
    const samples = render(target, age ? BLOCK / RATE : 0.25);
    assert.deepEqual(target.ended, [1]);
    assert.equal(peak(samples.subarray(-BLOCK)), 0);
  }
});

test("a stationary decay holds above a lower sustain level, and a stationary sustain holds at it", () => {
  for (const [decay, sustainRate, expectedDb] of [[0, 10, 0], [10, 0, 6]]) {
    const target = synth();
    define(target, sine({ decay, sustainLevel: 2, sustainRate }));
    on(target, { age: 1 });
    render(target, BLOCK / RATE);
    const [carrier] = target.voices.find(voice => voice.active).operators;
    assert.equal(carrier.attenuation, expectedDb);
  }
});

test("crossing attack and decay within a control period preserves the remaining sustain time", () => {
  const patch = sine({ attack: 13, decay: 13, sustainLevel: 1, sustainRate: 10 });
  const age = 8 * BLOCK / RATE;
  const attenuation = resumed => {
    const target = synth();
    define(target, patch);
    on(target, { age: resumed ? age : 0 });
    render(target, (resumed ? 0 : age) + BLOCK / RATE);
    return target.voices.find(voice => voice.active).operators[0].attenuation;
  };
  assert.ok(Math.abs(attenuation(false) - attenuation(true)) < 1e-8);
});

test("a held voice sustains, releases at key-off and reports its end once", () => {
  const target = synth();
  define(target, sine({ release: 10 }));
  on(target);
  target.handle({ op: "off", id: 1, at: 0.5 });
  const held = render(target, 0.5);
  assert.ok(peak(held.subarray(held.length - 4800)) > 0.24, "a sustained voice holds its level");
  const released = render(target, 1, 0.5);
  assert.ok(peak(released.subarray(0, 480)) > 0.1, "the release starts from the held level");
  assert.ok(peak(released.subarray(released.length - 4800)) === 0, "the release reaches silence");
  assert.deepEqual(target.ended, [1]);
});

test("a percussive voice decays without a key-off and ends by itself", () => {
  const target = synth();
  define(target, sine({ decay: 9, sustainLevel: 4, sustainRate: 9 }));
  on(target);
  const samples = render(target, 2);
  assert.ok(peak(samples.subarray(0, 480)) > 0.2);
  assert.equal(peak(samples.subarray(samples.length - 4800)), 0);
  assert.deepEqual(target.ended, [1]);
});

test("an aged note continues its envelopes where rendering them would have left them", () => {
  for (const voice of [
    encode(0, [operator({ attack: 9, decay: 6, sustainLevel: 5, sustainRate: 3, totalLevel: 20 }), operator({ attack: 8, decay: 4, sustainLevel: 3 })]),
    encode(4, [operator({ attack: 7 }), operator({ attack: 12, decay: 7, sustainLevel: 2 }), operator({ decay: 3, sustainRate: 2, sustainLevel: 6 }), operator({ attack: 10, decay: 5, sustainLevel: 4 })]),
  ]) {
    const rendered = synth(), aged = synth();
    define(rendered, voice);
    define(aged, voice);
    on(rendered);
    render(rendered, 0.3);
    on(aged, { age: 0.3, at: 0.3 });
    render(aged, BLOCK / RATE, 0.3);
    render(rendered, BLOCK / RATE, 0.3);
    const count = decodeVoice(voice).operators.length;
    for (let index = 0; index < count; index++) {
      const left = rendered.voices.find(voice => voice.active).operators[index];
      const right = aged.voices.find(voice => voice.active).operators[index];
      assert.equal(left.stage, right.stage, `operator ${index} stage`);
      assert.ok(Math.abs(left.attenuation - right.attenuation) < 0.1, `operator ${index}: ${left.attenuation} vs ${right.attenuation}`);
    }
  }
});

test("a cut fades to silence and a cut before the start cancels the note", () => {
  const target = synth();
  define(target, sine());
  on(target);
  target.handle({ op: "cut", id: 1, at: 0.1, fade: 0.01 });
  const samples = render(target, 0.2);
  assert.ok(peak(samples.subarray(4800 - 480, 4800)) > 0.2);
  assert.equal(peak(samples.subarray(4800 + 500)), 0);
  assert.deepEqual(target.ended, [1]);

  const cancelled = synth();
  define(cancelled, sine());
  on(cancelled, { at: 0.2 });
  cancelled.handle({ op: "cut", id: 1, at: 0.1 });
  assert.deepEqual(cancelled.ended, [1], "the page learns the note will never sound");
  assert.equal(peak(render(cancelled, 0.4)), 0);
});

test("a released lane silences its voices and forgets what was queued for it", () => {
  const target = synth();
  define(target, sine());
  on(target, { id: 1, lane: 2 });
  on(target, { id: 2, lane: 2, at: 0.5 });
  on(target, { id: 3, lane: 4 });
  render(target, 0.1, 0, 2);
  target.handle({ op: "release", lane: 2 });
  assert.deepEqual(target.ended.sort(), [1, 2]);
  assert.equal(peak(render(target, 0.6, 0.1, 2)), 0);
  assert.ok(peak(render(target, 0.1, 0.7, 4)) > 0.2, "another lane plays on");
});

test("a note resolves its voice when posted, so a later forget cannot change it", () => {
  const target = synth();
  define(target, sine({ multiple: 2 }));
  on(target, { at: 0.1 });
  target.handle({ op: "forget", sound: 5 });
  const count = crossings(render(target, 1.1).subarray(4800));
  assert.ok(Math.abs(count - 1760) <= 3, `${count} crossings: the defined voice should still play`);
  on(target, { id: 2, at: 1.1, program: 0 });
  assert.equal(target.queue.at(-1).patch, fallbackVoice(0), "after the forget the stand-in plays");
});

test("feedback, modulation and every algorithm render finite, bounded sound", () => {
  for (let algorithm = 0; algorithm < 8; algorithm++) {
    const count = algorithm < 2 ? 2 : 4;
    const operators = Array.from({ length: count }, (_, index) => operator({ multiple: index + 1, feedback: 7, wave: index * 3, totalLevel: index === 0 ? 0 : 10 }));
    const target = synth();
    define(target, encode(algorithm, operators));
    on(target);
    const samples = render(target, 0.2);
    assert.ok(samples.every(Number.isFinite), `algorithm ${algorithm} produced a non-finite sample`);
    assert.ok(peak(samples) > 0.01 && peak(samples) <= 0.25 * count + 1e-6, `algorithm ${algorithm} peak ${peak(samples)}`);
  }
});

test("modulation brightens a carrier without moving its pitch", () => {
  const plain = synth(), modulated = synth();
  define(plain, encode(0, [operator({ totalLevel: 63 }), operator()]));
  define(modulated, encode(0, [operator({ totalLevel: 12, multiple: 1 }), operator()]));
  on(plain);
  on(modulated);
  const left = render(plain, 0.5), right = render(modulated, 0.5);
  assert.ok(Math.abs(crossings(left) - 440) <= 2);
  const energy = samples => samples.reduce((sum, value, index) => index ? sum + (value - samples[index - 1]) ** 2 : sum, 0);
  assert.ok(energy(right) > energy(left) * 2, "a modulated carrier has more high-frequency energy");
});

test("stand-in voices exist for every program and drum key and they sound", () => {
  for (let program = 0; program < 128; program++) {
    const voice = fallbackVoice(program);
    assert.ok(voice && voice.operators.length === (voice.algorithm < 2 ? 2 : 4), `program ${program}`);
  }
  for (let key = 0; key < 128; key++) assert.ok(fallbackVoice(0, key).drum, `drum key ${key}`);
  for (const [program, drumKey] of [[0, undefined], [40, undefined], [120, undefined], [0, 36], [0, 38], [0, 42], [0, 49]]) {
    const target = synth();
    target.handle({ op: "on", id: 1, at: 0, lane: 0, sound: 5, slot: 0, pitch: drumKey ?? 60, velocity: 100, program, drumKey });
    const samples = render(target, 0.3);
    assert.ok(samples.every(Number.isFinite));
    assert.ok(peak(samples) > 0.01, `program ${program} drum ${drumKey} is silent`);
  }
});

test("the voice pool steals the quietest voice and reports it ended", () => {
  const target = synth();
  define(target, sine());
  for (let id = 1; id <= 64; id++) on(target, { id, pitch: 40 + (id % 40) });
  render(target, BLOCK / RATE);
  target.handle({ op: "off", id: 7, at: BLOCK / RATE });
  render(target, 0.2, BLOCK / RATE);
  on(target, { id: 65, at: 0.3 });
  render(target, BLOCK / RATE, 0.3);
  assert.ok(target.ended.includes(7), "the released voice is the one stolen");
  assert.equal(target.voices.filter(voice => voice.active).length, 64);
});

test("percussion keeps its pitch while a lane bends", () => {
  const target = synth();
  define(target, sine());
  target.handle({ op: "on", id: 1, at: 0, lane: 0, sound: 5, slot: 1, pitch: 69, velocity: 127, drumKey: 69 });
  target.handle({ op: "bend", lane: 0, at: 0, ratio: 2 });
  assert.ok(Math.abs(crossings(render(target, 1)) - 880) <= 2);
});

test("an operator stepping more than a cycle a sample keeps its phase within one cycle", () => {
  const target = synth();
  // Pitch 108 with a fifteen-times operator is about 63 kHz.
  define(target, encode(1, [operator({ multiple: 15 }), operator({ totalLevel: 63 })]));
  on(target, { pitch: 108 });
  const samples = render(target, 0.05);
  assert.ok(samples.every(Number.isFinite));
  const [operator0] = target.voices.find(voice => voice.active).operators;
  assert.ok(operator0.step > 1, `step ${operator0.step}`);
  assert.ok(operator0.phase >= 0 && operator0.phase < 1, `phase ${operator0.phase}`);
});

test("velocity scales a voice by the square root of its fraction", () => {
  for (const velocity of [127, 64, 16]) {
    const target = synth();
    define(target, sine());
    on(target, { velocity });
    const level = peak(render(target, 0.2));
    const want = 0.25 * Math.sqrt(velocity / 127);
    assert.ok(Math.abs(level - want) < 0.005, `velocity ${velocity}: peak ${level}, want ${want}`);
  }
});

// Attack 3 at this pitch is effective rate 14: half a second to full.
const ATTACK_SECONDS = 5.652 / 2 ** (14 / 4);
const amplitude = operator => 10 ** (-operator.attenuation / 20);

test("an attack raises the amplitude in a straight line over its rate's time", () => {
  const target = synth();
  define(target, sine({ attack: 3 }));
  on(target);
  let elapsed = 0;
  for (const fraction of [0.25, 0.5, 0.75]) {
    const until = fraction * ATTACK_SECONDS;
    render(target, until - elapsed, elapsed);
    elapsed = Math.round(until * RATE / BLOCK) * BLOCK / RATE;
    const [carrier] = target.voices.find(voice => voice.active).operators;
    assert.equal(carrier.stage, 1, `attack still running at ${fraction}`);
    const want = elapsed / ATTACK_SECONDS;
    assert.ok(Math.abs(amplitude(carrier) - want) < 0.01, `at ${fraction}: amplitude ${amplitude(carrier)}, want ${want}`);
  }
  render(target, ATTACK_SECONDS, elapsed);
  const [carrier] = target.voices.find(voice => voice.active).operators;
  assert.equal(carrier.attenuation, 0, "the attack ends at full level");
});

test("a note resumed during its attack continues the same straight line", () => {
  const rendered = synth(), aged = synth();
  define(rendered, sine({ attack: 3 }));
  define(aged, sine({ attack: 3 }));
  on(rendered);
  render(rendered, 0.2);
  on(aged, { age: 0.2, at: 0.2 });
  render(aged, BLOCK / RATE, 0.2);
  render(rendered, BLOCK / RATE, 0.2);
  const [left] = rendered.voices.find(voice => voice.active).operators;
  const [right] = aged.voices.find(voice => voice.active).operators;
  assert.equal(left.stage, 1);
  assert.equal(right.stage, 1);
  assert.ok(Math.abs(amplitude(left) - amplitude(right)) < 0.002, `${amplitude(left)} vs ${amplitude(right)}`);
});

const drumHit = (target, drumKey, fields = {}) => on(target, { slot: 0, drumKey, pitch: drumKey, ...fields });

test("closing a stand-in hi-hat damps only the open hat on its own lane", () => {
  for (const key of [42, 44]) {
    const target = synth();
    drumHit(target, 46);
    drumHit(target, 46, { id: 2, lane: 1 });
    drumHit(target, key, { id: 3, at: 0.04 });
    render(target, 0.048);
    assert.ok(target.ended.includes(1));
    assert.ok(!target.ended.includes(2));
  }
});

test("stand-in hats have bright attacks and distinct closed, pedal and open tails", () => {
  const tails = [42, 44, 46].map(key => {
    const target = synth();
    drumHit(target, key);
    const samples = render(target, 0.4);
    assert.deepEqual(target.ended, [1]);
    // Successive differences emphasize the top of the band. Unfiltered
    // white noise gives a difference-to-signal energy ratio of about two.
    const attack = samples.subarray(0, 480);
    const power = attack.reduce((sum, value) => sum + value ** 2, 0);
    const brightness = attack.reduce((sum, value, i) => i ? sum + (value - attack[i - 1]) ** 2 : sum, 0);
    assert.ok(brightness > 2.15 * power);
    return samples.findLastIndex(value => Math.abs(value) > 0.0001);
  });
  assert.ok(tails[0] < tails[1] && tails[1] < tails[2]);
});

test("stand-in kicks settle to a low fundamental after the beater strike", () => {
  for (const key of [35, 36]) {
    const target = synth();
    drumHit(target, key);
    const samples = render(target, 0.5);
    assert.ok(crossings(samples.subarray(0, 720)) >= 4);
    const body = samples.subarray(1440, 6240);
    assert.ok(Math.abs(crossings(body) - 13) <= 2);
    assert.deepEqual(target.ended, [1]);
  }
});

test("an extended key can select a different drum in each owner without borrowing a sample", () => {
  const target = synth();
  for (const [id, key] of [36, 38, 45, 42, 46, 51, 49].entries()) {
    define(target, Uint8Array.of(3, id), 1, id);
    drumHit(target, 13, { sound: id, slot: 1, id });
    assert.deepEqual(target.queue.at(-1).patch, { ...fallbackVoice(0, key), pitch: key });
  }
  for (const bad of [7, 15, 16, 128, 255]) assert.equal(decodeVoice([3, bad]), null);
  assert.equal(decodeVoice([3, 0, 1]), null);
});

test("an XOF closed hat chokes the same lane's XOF open hat", () => {
  const target = synth();
  define(target, Uint8Array.of(3, 8 | 4), 1);
  define(target, Uint8Array.of(3, 8 | 3), 2);
  drumHit(target, 13, { slot: 1 });
  drumHit(target, 13, { slot: 1, lane: 1, id: 2 });
  drumHit(target, 14, { slot: 2, at: 0.04, id: 3 });
  render(target, 0.048);
  assert.ok(target.ended.includes(1));
  assert.ok(!target.ended.includes(2));
});

// At 24 kHz each input frame occupies two samples of the 48 kHz output.
const sampleVoice = (data, { rate = 24000, end = data.length * 2, loop = end, flags = 8, release = 15 } = {}) =>
  Uint8Array.from([2, rate >> 8, rate, 0, flags, release << 4, 0xf0, 0, 0, loop >> 8, loop, end >> 8, end, ...data]);

test("sampled voices decode low nibbles first, respect bounds and share the decoded frames", () => {
  const data = sampleVoice([0x01, 0x8f, 0x77, 0x77], { end: 6 });
  const patch = decodeVoice(data);
  assert.deepEqual([...patch.samples], [46, 61, -175, -213, 298, 1523]);
  for (const bad of [data.slice(0, 15), sampleVoice([1], { rate: 0 }), sampleVoice([1], { rate: 48001 }),
    sampleVoice([1], { end: 3 }), sampleVoice([1], { loop: 3 }), sampleVoice([1], { end: 0 }),
    sampleVoice(new Uint8Array(8193))]) assert.equal(decodeVoice(bad), null);
  const target = synth();
  define(target, data);
  on(target);
  on(target, { id: 2 });
  assert.equal(target.queue[0].patch.samples, target.queue[1].patch.samples);
});

test("a sampled drum plays at its declared rate, ignores early release when flagged and ends once", () => {
  for (const key of [18, 70]) {
    const target = synth();
    define(target, sampleVoice(new Array(64).fill(0x17), { end: 100 }));
    drumHit(target, key, { slot: 1 });
    target.handle({ op: "off", id: 1, at: 0.0005 });
    const out = render(target, 2 * BLOCK / RATE);
    assert.ok(out[198] > 0.24);
    assert.equal(peak(out.subarray(200)), 0);
    assert.deepEqual(target.ended, [1]);
  }
});

test("a sampled one-shot resumes by age without restarting an expired hit", () => {
  const target = synth();
  define(target, sampleVoice(new Array(64).fill(0x17)));
  on(target, { pitch: 60, age: 128 / RATE });
  on(target, { pitch: 60, age: 10, id: 2 });
  const out = render(target, 2 * BLOCK / RATE);
  assert.ok(out[126] > 0.24);
  assert.equal(peak(out.subarray(128)), 0);
  assert.deepEqual(target.ended.sort(), [1, 2]);
});

test("sampled instruments play the attack once, interpolate across the loop and release", () => {
  const target = synth();
  define(target, sampleVoice([0x71, 0x47, 0xdb, 0x2d, 0x77], { loop: 3, end: 8 }));
  on(target, { pitch: 60 });
  target.handle({ op: "off", id: 1, at: 0.05 });
  const out = render(target, 0.1);
  const samples = target.patches.get("5:1").samples;
  for (let i = 10; i < 2000; i++) {
    const position = 3 + ((i / 2 - 3) % 5);
    const a = Math.floor(position), b = a === 7 ? 3 : a + 1;
    const value = samples[a] + (samples[b] - samples[a]) * (position - a);
    assert.equal(out[i], value / 131072, `frame ${i}`);
  }
  assert.equal(peak(out.subarray(-BLOCK)), 0);
  assert.deepEqual(target.ended, [1]);
});

test("sample pitch, live bend and a long resume all wrap within the same loop", () => {
  const patch = sampleVoice([0x71, 0x43, 0xb9, 0xfa, 0x79], { loop: 3, end: 10 });
  const play = (pitch, age = 0, bend = false) => {
    const target = synth();
    define(target, patch);
    on(target, { pitch, age });
    if (bend) target.handle({ op: "bend", at: BLOCK / RATE, lane: 0, ratio: 2 });
    return render(target, 3 * BLOCK / RATE);
  };
  const up = play(72), bent = play(60, 0, true);
  assert.deepEqual(bent.subarray(BLOCK), up.subarray(BLOCK / 2, BLOCK * 2.5));
  assert.deepEqual(play(72, 7 * 3600).subarray(BLOCK), up.subarray(BLOCK));
  assert.ok(peak(up.subarray(BLOCK)) > 0);
});

test("one-frame tails, drums and cancelled samples never loop forever", () => {
  for (const [loop, drum, cut] of [[7, false, false], [0, true, false], [1, false, true]]) {
    const target = synth();
    define(target, sampleVoice([0x17, 0x77, 0x77, 0xff], { loop }));
    on(target, { pitch: 60, drumKey: drum ? 60 : undefined });
    if (cut) target.handle({ op: "cut", at: 0.001, fade: 0.002, id: 1 });
    const out = render(target, 0.03);
    assert.deepEqual(target.ended, [1]);
    assert.equal(peak(out.subarray(-BLOCK)), 0);
  }
});

const programNote = (program, velocity = 127) => {
  const target = synth();
  on(target, { slot: 0, pitch: 60, program, velocity });
  return render(target, 0.25);
};

test("stand-in programs distinguish plucked, sustained and struck notes within each family", () => {
  for (const group of [[0, 1, 4], [10, 11, 12, 13], [24, 25, 26, 27, 29, 30], [32, 33, 38],
    [48, 49, 52], [56, 57, 58], [80, 81, 87]]) {
    const patches = group.map(program => fallbackVoice(program));
    assert.equal(new Set(patches).size, group.length);
    for (const program of group) {
      const out = programNote(program);
      assert.ok(peak(out) > 0.02 && peak(out) < 0.4 && out.every(Number.isFinite), `program ${program}`);
    }
  }
  assert.ok(peak(programNote(13).subarray(-BLOCK)) < peak(programNote(11).subarray(-BLOCK)) / 4);
  assert.ok(peak(programNote(49).subarray(0, 512)) < peak(programNote(48).subarray(0, 512)) / 2);
});

test("stand-in square and saw leads keep distinct waveforms at the note pitch", () => {
  const square = programNote(80).subarray(4800), saw = programNote(81).subarray(4800);
  for (const out of [square, saw]) assert.ok(Math.abs(crossings(out) - 2 * 261.63 * out.length / RATE) < 2);
  const nearZero = out => {
    const threshold = peak(out) * 0.3;
    return out.filter(value => Math.abs(value) < threshold).length;
  };
  assert.ok(nearZero(square) < 0.05 * square.length);
  assert.ok(nearZero(saw) > 0.2 * saw.length);
});

test("soft strikes attenuate the overtones of the stand-in piano and steel guitar", () => {
  const brightness = samples => {
    let delta = 0, power = 0;
    for (let i = 1; i < 960; i++) {
      delta += (samples[i] - samples[i - 1]) ** 2;
      power += samples[i] ** 2;
    }
    return delta / power;
  };
  for (const program of [0, 25]) {
    assert.ok(brightness(programNote(program)) > brightness(programNote(program, 32)) * 1.5);
  }
});

test("an unsupported sample replacement leaves earlier notes alone and later notes use the kit", () => {
  const target = synth();
  define(target, sampleVoice([0x78, 0x45]));
  drumHit(target, 38, { slot: 1 });
  define(target, sampleVoice([0x78], { end: 20 }));
  drumHit(target, 38, { id: 2, slot: 1 });
  assert.ok(target.queue[0].patch.samples instanceof Int16Array);
  assert.equal(target.queue[1].patch, fallbackVoice(0, 38));
});

test("All Notes Off releases a kick before its natural tail ends", () => {
  const kick = release => {
    const target = synth();
    drumHit(target, 35);
    if (release) target.handle({ op: "off", id: 1, at: 0.025 });
    return render(target, 0.35).subarray(0.30 * RATE);
  };
  assert.ok(peak(kick(false)) > 0.00005);
  assert.equal(peak(kick(true)), 0);
});

// Measure one frequency over an integral number of cycles after the gain ramp.
const toneLevel = (samples, cyclesPerFrame) => {
  let real = 0, imaginary = 0;
  for (let i = 0; i < samples.length; i++) {
    const angle = 2 * Math.PI * cyclesPerFrame * i;
    real += samples[i] * Math.cos(angle);
    imaginary += samples[i] * Math.sin(angle);
  }
  return 2 * Math.hypot(real, imaginary) / samples.length;
};

test("downsampling rejects folded sample tones while retaining the passband", () => {
  for (const rate of [44100, 48000]) {
    const play = frequency => {
      const target = new FMSynth(rate);
      define(target, sampleVoice(new Uint8Array(128), { rate, loop: 0 }));
      // Isolate the resampler from ADPCM quantization.
      const { samples } = target.patches.get("5:1");
      for (let i = 0; i < samples.length; i++) samples[i] = Math.round(16384 * Math.sin(2 * Math.PI * i * frequency));
      on(target, { pitch: 72 });
      const out = new Float32Array(2048);
      target.render([out], out.length, 0);
      return out.subarray(BLOCK);
    };
    const low = toneLevel(play(1 / 16), 1 / 8);
    const folded = toneLevel(play(3 / 8), 1 / 4);
    assert.ok(Math.abs(low - 0.125) < 0.002, `passband ${low}`);
    assert.ok(folded < low / 100, `folded tone ${folded} at ${rate}`);
  }
});

test("a downsampled loop wraps filter taps without replaying the attack", () => {
  const play = (age, split) => {
    const target = synth();
    define(target, sampleVoice(new Uint8Array(12), { rate: RATE, loop: 19 }));
    const { samples } = target.patches.get("5:1");
    samples.fill(-16384);
    samples.fill(16384, 19);
    on(target, { pitch: 72, age });
    const out = new Float32Array(256);
    target.render([out], split, 0);
    target.render([out.subarray(split)], out.length - split, split / RATE);
    return out;
  };
  const samples = play(0, 53);
  assert.deepEqual(samples, play(0, BLOCK));
  assert.ok(samples[8] < 0);
  for (const frame of play(60, 47).subarray(BLOCK)) assert.ok(Math.abs(frame - 0.125) < 1e-6);
  for (const frame of samples.subarray(BLOCK)) assert.ok(Math.abs(frame - 0.125) < 1e-6);
});

test("a live bend enters the sample low-pass path and leaves it at unity", () => {
  const target = synth();
  define(target, sampleVoice(new Uint8Array(32), { rate: RATE, loop: 0 }));
  const { samples } = target.patches.get("5:1");
  for (let i = 0; i < samples.length; i++) samples[i] = i % 2 ? 16384 : -16384;
  on(target, { pitch: 60 });
  target.handle({ op: "bend", at: BLOCK / RATE, lane: 0, ratio: 2 });
  target.handle({ op: "bend", at: 2 * BLOCK / RATE, lane: 0, ratio: 1 });
  const out = render(target, 3 * BLOCK / RATE);
  assert.equal(out[100], -0.125);
  assert.ok(peak(out.subarray(BLOCK, 2 * BLOCK)) < 0.001);
  assert.deepEqual(out.subarray(32, BLOCK), out.subarray(2 * BLOCK + 32));
});

const romDrum = (selector, { rate = 12000, flags = 8, level = 4, attack = 15, decay = 0, sustain = 0, release = 15 } = {}) =>
  Uint8Array.of(4, rate >> 8, rate, 0, flags, release << 4 | decay, attack << 4 | sustain, level << 2, 0, selector);

test("ROM drum definitions validate the register layout and retain old selectors", () => {
  for (let selector = 0; selector < 7; selector++) {
    const patch = decodeVoice(romDrum(selector));
    assert.equal(patch.pitch, decodeVoice([3, selector]).pitch);
    assert.ok(!patch.samples);
  }
  for (const bad of [romDrum(7), romDrum(0, { rate: 0 }), romDrum(0, { rate: 48001 }),
    romDrum(1, { attack: 0 }), romDrum(1).subarray(0, 9), [...romDrum(1), 0]]) assert.equal(decodeVoice(bad), null);
});

test("the ROM kick follows file tuning, level, envelope and key-off", () => {
  const play = (options, gate = false, age = 0) => {
    const target = synth();
    define(target, romDrum(0, options));
    drumHit(target, 17, { slot: 1, age });
    if (gate) target.handle({ op: "off", id: 1, at: 0.04 });
    return render(target, 0.2);
  };
  const base = play({}), higher = play({ rate: 18000 });
  const body = a => a.subarray(2400, 7200);
  assert.ok(Math.abs(crossings(body(higher)) - crossings(body(base)) * 1.5) <= 2);
  const quiet = play({ level: 12 });
  assert.ok(Math.abs(peak(body(quiet)) / peak(body(base)) - 10 ** (-6 / 20)) < 1e-5);
  assert.deepEqual(play({}, true), base);
  assert.equal(peak(play({ flags: 0 }, true).subarray(4800)), 0);
  assert.ok(peak(play({ attack: 6 }).subarray(0, BLOCK)) < peak(base.subarray(0, BLOCK)) / 20);
  assert.equal(peak(play({ flags: 0xf8 }).subarray(4800)), 0);
  assert.equal(peak(play({ flags: 0xf8 }, false, 0.1)), 0);
});

test("a register-controlled hat damps only its own lane even when the MIDI key differs", () => {
  const target = synth();
  define(target, romDrum(4, { rate: 15500 }), 1);
  define(target, romDrum(3, { rate: 15000 }), 2);
  drumHit(target, 42, { slot: 1 });
  drumHit(target, 42, { id: 2, lane: 1, slot: 1 });
  drumHit(target, 17, { id: 3, at: 0.04, slot: 2 });
  render(target, 0.048);
  assert.ok(target.ended.includes(1));
  assert.ok(!target.ended.includes(2));
});

test("high FM sidebands are filtered before returning to the output rate", () => {
  for (const rate of [44100, 48000]) {
    const target = new FMSynth(rate);
    // At 48 kHz the 12 kHz carrier and 18 kHz modulator produce a
    // 6 kHz sideband and a 30 kHz one that would fold back to 18 kHz.
    define(target, encode(0, [operator({ multiple: 15, totalLevel: 42 }), operator({ multiple: 10 })]));
    target.handle({ op: "lane", lane: 0, ratio: rate / (40 * 440) });
    on(target);
    const out = new Float32Array(4096);
    target.render([out], out.length, 0);
    const body = out.subarray(256);
    const low = toneLevel(body, 5 / 40), folded = toneLevel(body, 15 / 40);
    assert.ok(low > 0.06 && low < 0.09, `sideband level ${low}`);
    assert.ok(folded < low / 10, `folded sideband ${folded} at ${rate}`);
    assert.ok(toneLevel(body, 10 / 40) > 0.20);
  }
});

test("oversampled FM preserves output timing across calls, bends and a cut", () => {
  const play = split => {
    const target = synth();
    define(target, encode(1, [operator({ multiple: 15 }), operator()]));
    on(target);
    target.handle({ op: "bend", lane: 0, ratio: 2000 / 440, at: 64 / RATE });
    target.handle({ op: "cut", id: 1, at: 960 / RATE, fade: 32 / RATE });
    const out = new Float32Array(1024);
    target.render([out], split, 0);
    target.render([out.subarray(split)], out.length - split, split / RATE);
    assert.deepEqual(target.ended, [1]);
    return out;
  };
  const out = play(1024);
  assert.deepEqual(play(163), out);
  assert.ok(peak(out.subarray(976, 989)) > 0);
  assert.equal(peak(out.subarray(992)), 0);
  const body = out.subarray(192, 960);
  assert.ok(Math.abs(toneLevel(body, 1 / 24) - 0.25) < 0.003);
  assert.ok(toneLevel(body, 3 / 8) < 0.025);
});

test("oversampling selects high harmonics and strong modulation and resets on reuse", () => {
  const target = synth();
  const play = (data, pitch) => {
    define(target, data);
    on(target, { pitch, at: target.time });
    render(target, BLOCK / RATE, target.time);
    const oversampled = target.findVoice(1).oversample;
    target.handle({ op: "cut", id: 1, at: target.time, fade: 0 });
    render(target, BLOCK / RATE, target.time);
    return oversampled;
  };
  assert.ok(play(sine({ multiple: 8, wave: 6 }), 69));
  assert.ok(!play(sine({ multiple: 8 }), 69));
  assert.ok(play(encode(0, [operator({ multiple: 3 }), operator()]), 69));
  assert.ok(!play(encode(0, [operator({ multiple: 3, totalLevel: 42 }), operator()]), 69));
  assert.ok(!play(sine({ wave: 6 }), 60));
});

test("XOF lets a fading sample loop finish but a stationary loop still releases", () => {
  const play = ({ flags = 0xba, decay = 11, level = 3, gate = true, age = 0, all = false } = {}) => {
    const target = synth();
    const data = sampleVoice([0x77, 0x77, 0x77, 0x77], { rate: RATE, loop: 0, flags });
    data[5] |= decay;
    data[6] |= level;
    define(target, data);
    on(target, { pitch: 60, age });
    if (gate) target.handle({ op: "off", at: 0.002, id: 1, allNotesOff: all });
    const out = render(target, 0.08);
    assert.deepEqual(target.ended, [1]);
    assert.equal(peak(out.subarray(-BLOCK)), 0);
    return out;
  };
  const held = play({ gate: false });
  assert.ok(peak(held.subarray(320, 480)) > 0.001);
  assert.equal(peak(play({ flags: 0xb2 }).subarray(320)), 0);
  assert.equal(peak(play({ all: true }).subarray(320)), 0);
  assert.equal(peak(play({ decay: 0 }).subarray(320)), 0);
  assert.equal(peak(play({ age: 1 })), 0);
  assert.deepEqual(play(), held);
  assert.deepEqual(play({ decay: 0, level: 0 }), play({ decay: 0, level: 0, gate: false }));
});

// FM synthesis for the page's MIDI half.
//
// The music these games play was written for Yamaha's MA chips, which are FM
// synthesizers, and almost every score carries its instruments as FM voices of
// its own. The server reads those into operator parameters (Go's smaf.Voice,
// in its canonical encoding); this file plays them, and plays its own small set
// of FM stand-ins for the programs and drum keys a file leaves to the chip's
// built-in bank.
// A score's sampled instruments share these lanes and the same note budget.
//
// One synthesizer renders every note into one of FM_LANES mono outputs, one per
// sound channel the page has open. The page keeps routing each lane through
// that channel's volume, pan and sound gain, as it did for oscillators. The
// same class runs in an AudioWorklet where the page is a secure context, and in
// a ScriptProcessor where it is not (a plain-HTTP page on the network): the
// sound is the same either way, only the thread differs.
//
// The operator model is the FM family's: phase modulation, envelopes linear in
// decibels, rates that double every four steps, a total level of 0.75 dB per
// step and feedback from the average of an operator's last two outputs. The
// constants below say where a value is the family's convention and where it is
// a choice; nothing here has been compared against a handset by ear.

export const FM_LANES = 32;
// Notes the page sounds are bounded by its own voice budget. Release tails
// outlive that budget, so the synthesizer holds more and steals the quietest.
const MAX_SYNTH_VOICES = 64;
const SINE_SIZE = 4096;
const SINE_MASK = SINE_SIZE - 1;
const SINE = new Float32Array(SINE_SIZE);
for (let index = 0; index < SINE_SIZE; index++) SINE[index] = Math.sin(2 * Math.PI * index / SINE_SIZE);
// Attenuation to gain, in sixteenths of a decibel.
const GAIN_STEPS = 16;
const SILENT_DB = 96;
const GAIN = new Float32Array(SILENT_DB * GAIN_STEPS + 2);
for (let index = 0; index < GAIN.length; index++) GAIN[index] = index >= SILENT_DB * GAIN_STEPS ? 0 : 10 ** (-index / GAIN_STEPS / 20);
// The MA multiplier is a register code. The last six codes select three
// pairs of identical ratios (MA-5 Authoring Tool manual, pp. 62–64).
const MULTIPLES = [0.5, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 10, 12, 12, 15, 15];
const DETUNE_CENTS = [0, 1.5, 3, 4.5, 0, -1.5, -3, -4.5];
// Peak phase deviation, in cycles, of a full-level modulator and of each
// feedback setting: the FM family's 4π for feedback 7, halving per step.
const MODULATION_CYCLES = 4;
const FEEDBACK_CYCLES = [0, 1 / 32, 1 / 16, 1 / 8, 1 / 4, 1 / 2, 1, 2];
const KEY_SCALE_DB_PER_OCTAVE = [0, 3, 1.5, 6];
const LFO_HZ = [1.8, 4, 5.9, 7];
const VIBRATO_CENTS = [3.4, 6.7, 13.5, 26.8];
const TREMOLO_DB = [1.3, 2.8, 5.8, 11.8];
const BASIC_OCTAVE_SEMITONES = [12, 0, -12, -24];
// A channel's modulation controller adds this much vibrato at full depth.
const MODULATION_WHEEL_CENTS = 50;
const OUTPUT_LEVEL = 0.25;
// The stand-in drums use noise, which no file voice can name.
const WAVE_NOISE = 32, WAVE_BRIGHT_NOISE = 33;
const CARRIERS = [[1], [0, 1], [0, 1, 2, 3], [3], [3], [1, 3], [0, 3], [0, 2, 3], [0]];
// Envelopes, LFOs and pitch modulation move this many samples at a time, the
// gain ramping linearly between; only phase and waveform run every sample.
const CONTROL_SAMPLES = 8;
// At twice the output rate the low-pass cutoff is a quarter cycle per
// sample. The 33-tap Blackman-windowed sinc has zero even taps except
// the centre. Store just one side and normalise for unity gain at DC.
const halfBand = new Float64Array(8);
let halfSum = 0;
for (let i = 0; i < halfBand.length; i++) {
  const n = 2 * i + 1, angle = Math.PI * n / 16;
  const window = 0.42 + 0.5 * Math.cos(angle) + 0.08 * Math.cos(2 * angle);
  halfBand[i] = Math.sin(Math.PI * n / 2) * window / (Math.PI * n);
  halfSum += halfBand[i];
}
for (let i = 0; i < halfBand.length; i++) halfBand[i] *= 0.25 / halfSum;
// A voice whose every carrier is this far below full scale, envelope and
// total level together, is over: about -92 dBFS at the page's output level.
// Rendering a long release tail below it costs as much as an audible note.
const AUDIBLE_DB = 80;

const ATTACK = 1, DECAY = 2, SUSTAIN = 3, RELEASE = 4, OFF = 0;

// Rates are 0..15 register values, 0 never moving. Key scaling adds up to a
// quarter of the key code, or all of it with the operator's flag set, giving
// an effective rate of 0..63 whose time halves every four steps.
const effectiveRate = (rate, keyScale, keyCode) => rate === 0 ? 0 : Math.min(63, rate * 4 + (keyScale ? keyCode : keyCode >> 2));
const decaySeconds = rate => 78.56 / 2 ** (rate / 4); // 96 dB
const attackSeconds = rate => 5.652 / 2 ** (rate / 4);
// The attack raises an operator's amplitude in a straight line from silence
// to full over its rate's time; attackDb is that amplitude as attenuation.
const attackDb = level => level > 0 ? Math.min(SILENT_DB, -20 * Math.log10(level)) : SILENT_DB;
const keyCodeOf = pitch => Math.max(0, Math.min(15, Math.floor((pitch - 12) / 6)));

// waveAt answers one operator waveform at a phase in cycles. The format
// specification does not draw the MA-3 waves beyond the FM family's 0–7.
// The MA-5 Authoring Tool manual, section 4.18.2, shows 29 fixed shapes.
// These are analytic approximations of its drawings. Modulation can take
// phase negative or past one, so runOperator wraps it at lookup time.
const waveAt = (wave, phase) => {
  // Wave 7, the family's "derived square", has an exponential fall and
  // its point reflection in the second half of the cycle.
  if (wave === 7) return phase < 0.5 ? 2 ** (-16 * phase) : -(2 ** (-16 * (1 - phase)));
  if (wave === 6) return phase < 0.5 ? 1 : -1;
  if (wave === 14) return phase < 0.5 ? 1 : 0;
  if (wave === 22) return phase % 0.5 < 0.25 ? 1 : 0;
  if (wave === 30) return phase < 0.25 ? 1 : 0;

  const variant = wave & 7;
  if (variant === 1 && phase >= 0.5) return 0;
  if (variant === 3 && phase % 0.5 >= 0.25) return 0;
  if (variant === 4 || variant === 5) {
    if (phase >= 0.5) return 0;
    phase *= 2;
  }
  const positive = variant === 2 || variant === 3 || variant === 5;
  if (wave >= 24) {
    // Both lobes of a unipolar saw rise. The quarter ramps reach full scale.
    if (variant === 3) return (phase * 4) % 1;
    if (positive) return (phase * 2) % 1;
    return phase < 0.5 ? phase * 2 : phase * 2 - 2;
  }
  const quarter = 1 - Math.abs((phase % 0.5) * 4 - 1);
  let level;
  if (wave >= 16) level = quarter;
  else if (wave >= 8) level = SINE[Math.min(quarter * SINE_SIZE / 2, SINE_SIZE / 4)];
  else level = SINE[quarter * SINE_SIZE / 4];
  return positive || phase < 0.5 ? level : -level;
};

// Prepare a waveform only when a note selects it. All operators use the
// same phase counter. A right shift selects a coarser table for the new
// shapes and a pulse needs only two or four entries. The mask wraps both
// signed modulation and shapes that repeat after half a cycle.
const WAVES = [];
WAVES[0] = { samples: SINE, shift: 0 };
WAVES[WAVE_NOISE] = { samples: new Float32Array(0), shift: 0 };
WAVES[WAVE_BRIGHT_NOISE] = { samples: new Float32Array(0), shift: 0 };
const prepareWave = wave => {
  if (WAVES[wave]) return;
  // The three user slots share wave 7 until their sample data is supported.
  if (wave === 15 || wave === 23 || wave === 31) {
    prepareWave(7);
    WAVES[wave] = WAVES[7];
    return;
  }
  let size = wave < 8 ? SINE_SIZE : 1024;
  if (wave === 6 || wave === 14) size = 2;
  if (wave === 22 || wave === 30) size = 4;
  const repeats = (wave & 7) === 2 || (wave & 7) === 3 || wave === 22;
  const samples = new Float32Array(repeats ? size / 2 : size);
  for (let index = 0; index < samples.length; index++) samples[index] = waveAt(wave, index / size);
  WAVES[wave] = { samples, shift: Math.log2(SINE_SIZE / size) };
};

// decodeVoice reads the canonical encoding the server sends: a version byte,
// algorithm, LFO and basic octave, then seventeen bytes per operator. Anything
// out of range is refused, so a voice that would misbehave never plays.
// That FM layout is version 1. Versions 2 and 3 select a compressed sample
// and a substitute drum respectively. Version 4 adds registers to that drum.
export const decodeVoice = data => {
  if (data?.[0] === 2) return decodeSampleVoice(data);
  if (data?.[0] === 4) return decodeROMVoice(data);
  if (data?.length === 2 && data[0] === 3) return ROM_DRUMS[data[1]] ?? null;
  if (!data || data.length < 4 || data[0] !== 1 || data[1] > 7 || data[2] > 3 || data[3] > 3) return null;
  const algorithm = data[1];
  const count = algorithm < 2 ? 2 : 4;
  if (data.length !== 4 + count * 17) return null;
  const limits = [15, 7, 63, 15, 15, 15, 15, 15, 3, 1, 31, 7, 1, 3, 1, 3, 1];
  const operators = [];
  for (let index = 0; index < count; index++) {
    const field = data.subarray ? data.subarray(4 + index * 17, 4 + (index + 1) * 17) : data.slice(4 + index * 17, 4 + (index + 1) * 17);
    for (let position = 0; position < 17; position++) if (field[position] > limits[position]) return null;
    operators.push({
      multiple: field[0], detune: field[1], totalLevel: field[2], attack: field[3], decay: field[4],
      sustainRate: field[5], release: field[6], sustainLevel: field[7], keyScaleLevel: field[8], keyScaleRate: field[9] === 1,
      wave: field[10], feedback: field[11], tremolo: field[12] === 1, tremoloDepth: field[13], vibrato: field[14] === 1,
      vibratoDepth: field[15], ignoreKeyOff: field[16] === 1,
    });
  }
  return { algorithm, lfo: data[2], basicOctave: data[3], operators };
};

// Stand-in voices for what a file leaves to the chip's own bank. Built here,
// in the same terms as a file's voices, and only ever an approximation: one
// voice per General MIDI family and one per drum group.
// Individual programs can override their family default.
const op = (multiple, totalLevel, attack, decay, sustainLevel, sustainRate, release, extra = {}) => ({
  multiple, detune: 0, totalLevel, attack, decay, sustainRate, release, sustainLevel, keyScaleLevel: 0,
  keyScaleRate: false, wave: 0, feedback: 0, tremolo: false, tremoloDepth: 0, vibrato: false, vibratoDepth: 0,
  ignoreKeyOff: false, ...extra,
});
const voice = (algorithm, operators, extra = {}) => ({ algorithm, lfo: 2, basicOctave: 1, operators, ...extra });
const vibrato = { vibrato: true, vibratoDepth: 1 };

const validSampleRegisters = (data, rate) => rate > 0 && rate <= 48000 && data[3] < 4 && (data[6] >> 4) !== 0;
const sampleOperator = data => op(1, data[7] >> 2, data[6] >> 4, data[5] & 15, data[6] & 15, data[4] >> 4, data[5] >> 4, {
  keyScaleLevel: data[7] & 3, keyScaleRate: !!(data[4] & 1), ignoreKeyOff: !!(data[4] & 8),
  tremolo: !!(data[8] & 16), tremoloDepth: (data[8] >> 5) & 3,
  vibrato: !!(data[8] & 1), vibratoDepth: (data[8] >> 1) & 3,
});

// Compressed mono ADPCM-B in a voice slot. Match smaf.DecodeADPCM:
// low nibble first, rounding each contribution to the difference separately.
// All notes using a patch read the same signed 16-bit frames.
const ADPCM_SCALE = [230, 230, 230, 230, 307, 409, 512, 614];
const SAMPLE_HEADER = 13;
const sampleHeader = data => {
  if (data.length <= SAMPLE_HEADER || data.length > SAMPLE_HEADER + 8192) return null;
  const rate = data[1] << 8 | data[2];
  const loop = data[9] << 8 | data[10], end = data[11] << 8 | data[12];
  if (!validSampleRegisters(data, rate) ||
      loop > end || !end || end > 2 * (data.length - SAMPLE_HEADER)) return null;
  return { rate, loop, end };
};

// PageAudio needs the loop's SUS bit when deciding which keys to hold.
// Validate just the header here, leaving ADPCM decoding to the renderer.
export const sampleIgnoresPedal = data => {
  if (data?.[0] !== 2 || data[4] & 2) return false;
  const header = sampleHeader(data);
  return !!header && header.end - header.loop > 2;
};

const decodeSampleVoice = data => {
  const header = sampleHeader(data);
  if (!header) return null;
  const { rate, loop, end } = header;
  const samples = new Int16Array(end);
  let step = 127, level = 0;
  for (let i = 0; i < end; i++) {
    const nibble = (data[SAMPLE_HEADER + (i >> 1)] >> (4 * (i & 1))) & 15;
    let delta = step >> 3;
    if (nibble & 1) delta += step >> 2;
    if (nibble & 2) delta += step >> 1;
    if (nibble & 4) delta += step;
    level = Math.max(-32768, Math.min(32767, level + (nibble & 8 ? -delta : delta)));
    step = Math.max(127, Math.min(24576, (ADPCM_SCALE[nibble & 7] * step) >> 8));
    samples[i] = level;
  }
  // A single carrier uses the existing envelope, modulation and gain path.
  const carrier = sampleOperator(data);
  return voice(8, [carrier], { rate, samples, loop, lfo: data[3] });
};

// A pitched sample can advance more than one source frame per output
// frame. Precompute Blackman-windowed sinc filters outside the audio
// callback. The tap count bounds the work even for extreme pitch bends.
const TAPS = 32, PHASES = 64, BANDS = 16;
const lowPass = new Float32Array((BANDS + 1) * (PHASES + 1) * TAPS);
const bandSize = (PHASES + 1) * TAPS;
for (let phase = 0; phase <= PHASES; phase++) {
  for (let band = 0; band <= BANDS; band++) {
    const start = band * bandSize + phase * TAPS;
    let sum = 0;
    for (let i = 0; i < TAPS; i++) {
      const x = i - (TAPS / 2 - 1) - phase / PHASES;
      const angle = 2 * Math.PI * x / TAPS;
      const window = 0.42 + 0.5 * Math.cos(angle) + 0.08 * Math.cos(2 * angle);
      const a = Math.PI * x * 0.94 * band / BANDS;
      const weight = window * (a === 0 ? 1 : Math.sin(a) / a);
      lowPass[start + i] = weight;
      sum += weight;
    }
    for (let i = 0; i < TAPS; i++) lowPass[start + i] /= sum;
  }
}

const filteredSample = (voice, index, fraction, step) => {
  const { samples, loop } = voice.patch;
  const period = samples.length - loop;
  const width = BANDS / step;
  const band = Math.min(BANDS - 1, Math.floor(width));
  const mix = width - band;
  const start = band * bandSize + Math.round(fraction * PHASES) * TAPS;
  let value = 0;
  for (let i = 0; i < TAPS; i++) {
    let frame = index + i - (TAPS / 2 - 1);
    // Tap history includes the attack during the first pass only.
    if (frame >= samples.length || (voice.wrapped && frame < loop)) {
      if (!voice.looping) continue;
      frame = loop + ((frame - loop) % period + period) % period;
    }
    if (frame < 0) continue;
    const a = lowPass[start + i];
    value += samples[frame] * (a + mix * (lowPass[start + bandSize + i] - a));
  }
  return value;
};

const FAMILY_VOICES = [
  voice(0, [op(1, 30, 15, 5, 6, 3, 6, { feedback: 3, keyScaleRate: true }), op(1, 0, 15, 3, 9, 2, 6, { keyScaleRate: true })]), // piano
  voice(0, [op(4, 32, 15, 7, 15, 5, 6), op(1, 0, 15, 4, 12, 3, 6)]), // chromatic percussion
  voice(1, [op(1, 2, 14, 0, 0, 0, 8, { feedback: 2 }), op(2, 10, 14, 0, 0, 0, 8)]), // organ
  voice(0, [op(1, 26, 15, 7, 15, 6, 7, { feedback: 4 }), op(1, 0, 15, 4, 10, 4, 7)]), // guitar
  voice(0, [op(1, 20, 15, 6, 15, 5, 7, { feedback: 5 }), op(1, 0, 15, 3, 6, 3, 8)]), // bass
  voice(0, [op(1, 28, 7, 0, 0, 0, 6, { feedback: 6 }), op(1, 0, 7, 0, 0, 0, 6, vibrato)]), // strings
  voice(0, [op(1, 30, 6, 0, 0, 0, 6, { feedback: 5 }), op(1, 0, 6, 0, 0, 0, 6, vibrato)]), // ensemble
  voice(0, [op(1, 20, 10, 2, 3, 0, 7, { feedback: 6 }), op(1, 0, 11, 0, 0, 0, 7, vibrato)]), // brass
  voice(0, [op(2, 24, 12, 2, 3, 0, 7, { feedback: 2 }), op(1, 0, 12, 0, 0, 0, 7, vibrato)]), // reed
  voice(0, [op(1, 40, 10, 2, 4, 0, 7), op(1, 0, 10, 0, 0, 0, 7, vibrato)]), // pipe
  voice(0, [op(1, 18, 15, 0, 0, 0, 8, { feedback: 7 }), op(1, 0, 15, 0, 0, 0, 8)]), // synth lead
  voice(0, [op(2, 34, 5, 0, 0, 0, 5, { tremolo: true, tremoloDepth: 1 }), op(1, 0, 5, 0, 0, 0, 5, vibrato)]), // synth pad
  voice(0, [op(3, 30, 8, 3, 6, 0, 6, { feedback: 3 }), op(1, 0, 8, 0, 0, 0, 6)]), // synth effects
  voice(0, [op(3, 28, 15, 6, 15, 5, 7, { feedback: 2 }), op(1, 0, 15, 4, 10, 4, 7)]), // ethnic
  voice(0, [op(5, 26, 15, 8, 15, 7, 7), op(1, 0, 15, 6, 15, 6, 7)]), // percussive
  voice(0, [op(1, 10, 12, 0, 0, 0, 6, { feedback: 7, wave: WAVE_NOISE }), op(1, 0, 12, 0, 0, 0, 6)]), // sound effects
];

// Program-specific alternatives keep the same two-operator budget. For
// struck and plucked sounds the hammer or pick excites fewer overtones on a
// soft attack. The carrier still follows the ordinary velocity curve.
const struck = (modulator, carrier) => voice(0, [modulator, carrier], { touch: true });
const strings = (attack, brightness) => voice(0, [
  op(1, brightness, attack, 3, 2, 0, 7, { feedback: 6, keyScaleLevel: 2 }),
  op(1, 1, attack, 0, 0, 0, 7, vibrato),
]);
const lead = wave => voice(1, [
  op(1, wave === 6 ? 6 : 1, 14, 0, 0, 0, 9, { wave }),
  op(1, 18, 15, 9, 15, 9, 9),
]);
const PROGRAM_VOICES = {
  0: struck(op(1, 29, 15, 6, 5, 3, 7, { feedback: 3, keyScaleLevel: 2 }), op(1, 0, 15, 3, 8, 2, 7, { keyScaleRate: true })), // acoustic piano
  1: struck(op(3, 30, 15, 6, 6, 3, 7, { keyScaleLevel: 1 }), op(1, 0, 15, 3, 9, 2, 7, { keyScaleRate: true })), // bright piano
  4: struck(op(7, 32, 15, 7, 9, 4, 7, { keyScaleLevel: 1 }), op(1, 0, 15, 4, 6, 2, 7)), // electric piano
  5: struck(op(2, 30, 15, 6, 6, 3, 7), op(1, 1, 15, 4, 7, 2, 7, { tremolo: true })), // chorused piano
  10: struck(op(6, 35, 15, 6, 9, 5, 6), op(1, 1, 15, 5, 6, 3, 6)), // music box
  11: voice(0, [op(4, 39, 15, 6, 8, 5, 7), op(1, 1, 15, 4, 8, 2, 6, { tremolo: true, tremoloDepth: 2 })]), // vibraphone
  12: struck(op(4, 26, 15, 9, 15, 8, 9), op(1, 0, 15, 6, 12, 5, 8)), // marimba
  13: struck(op(3, 24, 15, 10, 15, 9, 9), op(1, 0, 15, 7, 15, 7, 9)), // xylophone
  24: struck(op(2, 32, 15, 8, 9, 5, 8), op(1, 0, 15, 4, 7, 3, 7)), // nylon guitar
  25: struck(op(3, 25, 15, 7, 6, 4, 8, { feedback: 3, keyScaleLevel: 1 }), op(1, 1, 15, 4, 6, 3, 7)), // steel guitar
  26: struck(op(1, 32, 15, 6, 4, 4, 8), op(1, 1, 14, 4, 9, 3, 8, { wave: 16 })), // jazz guitar
  27: struck(op(2, 28, 15, 7, 4, 3, 7, { feedback: 2 }), op(1, 1, 15, 4, 5, 2, 7)), // clean guitar
  29: voice(0, [op(1, 27, 14, 5, 2, 1, 8, { feedback: 5 }), op(1, 2, 15, 3, 4, 2, 8, { wave: 8 })]), // overdrive
  30: voice(0, [op(2, 30, 15, 5, 1, 1, 8, { feedback: 5 }), op(1, 3, 15, 3, 3, 1, 8, { wave: 24 })]), // distortion
  33: struck(op(2, 27, 15, 7, 5, 4, 8, { feedback: 3 }), op(1, 0, 15, 4, 5, 3, 9)), // finger bass
  38: voice(0, [op(1, 28, 15, 6, 3, 2, 9, { feedback: 5 }), op(1, 0, 15, 4, 2, 1, 9, { wave: 16 })]), // synth bass
  46: struck(op(2, 33, 15, 7, 6, 4, 6), op(1, 0, 15, 4, 9, 3, 6, { keyScaleRate: true })), // harp
  48: strings(8, 30),
  49: strings(5, 34),
  52: voice(1, [op(1, 3, 6, 0, 0, 0, 6, vibrato), op(2, 15, 5, 0, 0, 0, 6, { detune: 6, wave: 16 })]), // choir
  57: voice(0, [op(1, 27, 9, 4, 2, 0, 8, { feedback: 5 }), op(1, 1, 10, 0, 0, 0, 8, vibrato)]), // trombone
  58: voice(0, [op(1, 32, 9, 4, 3, 0, 7, { feedback: 4 }), op(1, 0, 9, 0, 0, 0, 8, { wave: 16 })]), // tuba
  74: voice(0, [op(2, 38, 12, 7, 5, 0, 8), op(1, 0, 9, 0, 0, 0, 8, vibrato)]), // recorder
  80: lead(6), // square
  81: lead(24), // saw
  87: voice(1, [op(0, 6, 15, 0, 0, 0, 9), op(1, 5, 15, 0, 0, 0, 9, { wave: 24 })]), // bass and lead
  105: struck(op(3, 25, 15, 8, 10, 6, 8, { feedback: 4 }), op(1, 0, 15, 6, 10, 5, 8)), // banjo
};

const drum = (algorithm, operators, octave = 1) => voice(algorithm, operators, { basicOctave: octave, drum: true });
// A brief modulator gives the beater a sharp strike. Its pitch fluctuation
// dies well before the drum head. Hats pair high-passed noise with a short
// metallic partial. The pedal leaves more ring than the closed stick hit.
const hat = (level, decay, partial) => drum(1, [
  op(1, level, 15, decay, 15, decay, decay, { wave: WAVE_BRIGHT_NOISE }),
  op(partial, level + 7, 15, decay + 1, 15, 12, 12, { wave: 7 }),
], 0);
const DRUM_VOICES = {
  kick: drum(0, [op(3, 15, 15, 11, 15, 11, 11), op(1, 1, 15, 7, 12, 8, 9)]),
  snare: drum(1, [op(1, 5, 15, 9, 15, 9, 9, { wave: WAVE_NOISE }), op(2, 7, 15, 10, 15, 10, 10, { wave: 16 })]),
  electricSnare: drum(1, [op(1, 6, 15, 9, 15, 9, 9, { wave: WAVE_BRIGHT_NOISE }), op(3, 8, 15, 10, 15, 10, 10)]),
  clap: drum(1, [op(1, 8, 15, 11, 15, 11, 11, { wave: WAVE_BRIGHT_NOISE }), op(1, 5, 15, 9, 15, 8, 9, { wave: WAVE_NOISE })]),
  closedHat: hat(8, 11, 14),
  pedalHat: hat(11, 10, 12),
  openHat: hat(10, 8, 14),
  shaker: hat(12, 10, 7),
  tom: drum(0, [op(1, 24, 15, 10, 15, 10, 9), op(1, 1, 15, 7, 15, 7, 8)]),
  cymbal: drum(1, [op(1, 13, 15, 6, 15, 6, 7, { wave: WAVE_BRIGHT_NOISE }), op(9, 19, 15, 8, 15, 8, 8, { feedback: 7, wave: 7 })]),
  ride: drum(1, [op(1, 16, 15, 7, 15, 7, 8, { wave: WAVE_BRIGHT_NOISE }), op(12, 18, 15, 7, 15, 7, 8, { wave: 7 })]),
  metal: drum(0, [op(7, 18, 15, 8, 15, 8, 8, { feedback: 5 }), op(3, 0, 15, 8, 15, 8, 8)]),
  wood: drum(0, [op(3, 26, 15, 11, 15, 11, 11), op(1, 0, 15, 10, 15, 10, 10)], 0),
};
const drumGroup = key => {
  if (key === 35 || key === 36) return "kick";
  if (key === 38) return "snare";
  if (key === 40) return "electricSnare";
  if (key === 39) return "clap";
  if (key === 42) return "closedHat";
  if (key === 44) return "pedalHat";
  if (key === 69 || key === 70 || key === 82) return "shaker";
  if (key === 46) return "openHat";
  if ([41, 43, 45, 47, 48, 50].includes(key)) return "tom";
  if ([51, 53, 59].includes(key)) return "ride";
  if ([49, 52, 55, 57].includes(key)) return "cymbal";
  if ([56, 67, 68, 80, 81].includes(key)) return "metal";
  return key < 35 ? "kick" : "wood";
};

export const fallbackVoice = (program, drumKey) =>
  drumKey === undefined ? PROGRAM_VOICES[program] ?? FAMILY_VOICES[(program >> 3) & 15] : DRUM_VOICES[drumGroup(drumKey)];

// The seven ROM selectors in scores also occur on ordinary kit keys.
// Use those keys' own stand-ins at their usual pitch for extended keys.
const ROM_DRUMS = [];
for (const [selector, pitch] of [36, 38, 45, 42, 46, 51, 49].entries()) {
  const patch = { ...fallbackVoice(0, pitch), pitch };
  ROM_DRUMS[selector] = patch;
  // XOF ignores the score's gate. Keep both variants immutable across owners.
  ROM_DRUMS[selector | 8] = { ...patch, operators: patch.operators.map(op => ({ ...op, ignoreKeyOff: true })) };
}

// The most common rate and total level for each substitute's kit key.
// These anchor our existing sounds while preserving the file's relative
// tuning and 0.75 dB level steps. No chip waveform is stored here.
const ROM_RATES = [12000, 19000, 12500, 15000, 15500, 16000, 13200];
const ROM_LEVELS = [4, 4, 4, 16, 12, 12, 0];
const decodeROMVoice = data => {
  if (data.length !== 10) return null;
  const rate = data[1] << 8 | data[2], selector = data[9];
  if (!validSampleRegisters(data, rate) || selector > 6) return null;
  // The preset supplies the natural decay of a finite strike. The third
  // operator applies the score's envelope once to the combined sound.
  const preset = ROM_DRUMS[selector | 8];
  const envelope = sampleOperator(data);
  return {
    ...preset, lfo: data[3], operators: [...preset.operators, envelope],
    rateRatio: rate / ROM_RATES[selector], levelScale: 10 ** (ROM_LEVELS[selector] * 0.75 / 20),
  };
};

// One operator's running state.
class Operator {
  constructor() {
    this.phase = 0;
    this.seed = 0;
    this.increment = 0;
    this.attenuation = SILENT_DB;
    this.stage = OFF;
  }
}

class Voice {
  constructor() {
    this.operators = [new Operator(), new Operator(), new Operator(), new Operator()];
    // The last two outputs of each operator, for feedback.
    this.out1 = new Float64Array(4);
    this.out2 = new Float64Array(4);
    this.history = new Float64Array(32);
    this.active = false;
    this.sampled = false;
    this.looping = false;
    this.position = 0;
  }
}

// FMSynth is the renderer. Commands carry a context time in seconds and take
// effect at that sample; render answers each block's lanes.
export class FMSynth {
  constructor(sampleRate) {
    this.sampleRate = sampleRate;
    this.voices = Array.from({ length: MAX_SYNTH_VOICES }, () => new Voice());
    this.patches = new Map(); // `${sound}:${slot}` -> decoded voice
    this.lanes = Array.from({ length: FM_LANES }, () => ({ ratio: 1, depth: 0 }));
    this.queue = [];
    this.pending = new Map(); // id -> queued note-on command
    this.cancelled = new Set();
    this.onEnded = () => {};
    this.time = 0;
    // Working buffers for one control period of each operator.
    this.scratch = Array.from({ length: 4 }, () => new Float64Array(2 * CONTROL_SAMPLES));
  }

  // handle applies an immediate command or queues a timed one. A note-on
  // resolves its voice now, in the order the page issued its commands, so a
  // later forget cannot change what an earlier note plays.
  handle(command) {
    switch (command.op) {
      case "define": {
        const decoded = decodeVoice(command.data);
        const key = `${command.sound}:${command.slot}`;
        if (decoded) this.patches.set(key, decoded);
        else this.patches.delete(key);
        return;
      }
      case "forget":
        for (const key of [...this.patches.keys()]) if (key.startsWith(`${command.sound}:`)) this.patches.delete(key);
        return;
      case "lane":
        this.dropLane(command.lane);
        this.lanes[command.lane] = { ratio: command.ratio ?? 1, depth: command.depth ?? 0 };
        return;
      case "release":
        this.dropLane(command.lane);
        return;
      case "reset":
        for (const voice of this.voices) if (voice.active) this.finish(voice);
        for (const id of this.pending.keys()) this.onEnded(id);
        this.pending.clear();
        this.queue = [];
        this.cancelled.clear();
        this.patches.clear();
        return;
      case "on": {
        const patch = (command.slot && this.patches.get(`${command.sound}:${command.slot}`)) || fallbackVoice(command.program ?? 0, command.drumKey);
        for (const operator of patch.operators) prepareWave(operator.wave);
        const queued = { ...command, patch };
        this.pending.set(command.id, queued);
        this.enqueue(queued);
        return;
      }
      case "cut": {
        const queued = this.pending.get(command.id);
        if (queued && command.at <= queued.at) {
          this.pending.delete(command.id);
          this.queue = this.queue.filter(entry => entry !== queued);
          this.onEnded(command.id);
          return;
        }
        this.enqueue(command);
        return;
      }
      default:
        this.enqueue(command);
    }
  }

  enqueue(command) {
    let index = this.queue.length;
    while (index > 0 && this.queue[index - 1].at > command.at) index--;
    this.queue.splice(index, 0, command);
  }

  // dropLane silences a lane at once and forgets what was queued for it: the
  // page reuses a released lane for another channel.
  dropLane(lane) {
    for (const voice of this.voices) if (voice.active && voice.lane === lane) this.finish(voice);
    this.queue = this.queue.filter(command => {
      if (command.lane !== lane) return true;
      if (command.op === "on") {
        this.pending.delete(command.id);
        this.onEnded(command.id);
      }
      return false;
    });
    this.lanes[lane] = { ratio: 1, depth: 0 };
  }

  finish(voice) {
    voice.active = false;
    voice.patch = null;
    this.onEnded(voice.id);
  }

  findVoice(id) {
    return this.voices.find(voice => voice.active && voice.id === id);
  }

  apply(command, offsetSeconds) {
    switch (command.op) {
      case "on":
        this.pending.delete(command.id);
        this.start(command, offsetSeconds);
        return;
      case "off": {
        const voice = this.findVoice(command.id);
        if (voice) this.keyOff(voice, command.allNotesOff);
        return;
      }
      case "cut": {
        const voice = this.findVoice(command.id);
        if (voice) this.cut(voice, command.fade ?? 0.005);
        return;
      }
      case "bend": {
        this.lanes[command.lane].ratio = command.ratio;
        for (const voice of this.voices) if (voice.active && voice.lane === command.lane && !voice.drum) this.tune(voice);
        return;
      }
      case "depth":
        this.lanes[command.lane].depth = command.depth;
        for (const voice of this.voices) if (voice.active && voice.lane === command.lane) voice.wheel = command.depth * MODULATION_WHEEL_CENTS;
        return;
    }
  }

  // start sounds a note. A resumed note's age advances its envelopes without
  // rendering them, so a reconnect continues a held note rather than
  // replaying its attack.
  start(command, lateSeconds) {
    let voice = this.voices.find(candidate => !candidate.active);
    if (!voice) {
      // Steal the quietest voice, preferring one already released.
      let best = null, bestScore = -Infinity;
      for (const candidate of this.voices) {
        const score = (candidate.keyOn ? 0 : 1000) + candidate.operators[CARRIERS[candidate.algorithm][0]].attenuation;
        if (score > bestScore) [best, bestScore] = [candidate, score];
      }
      this.finish(best);
      voice = best;
    }
    const patch = command.patch;
    if (patch === DRUM_VOICES.closedHat || patch === DRUM_VOICES.pedalHat || patch.pitch === 42) {
      for (const open of this.voices) {
        if (open.active && open.lane === command.lane && (open.patch === DRUM_VOICES.openHat || open.patch.pitch === 46)) this.cut(open, 0.005);
      }
    }
    const pitch = Math.max(0, Math.min(127, (patch.pitch ?? command.pitch ?? 60) + BASIC_OCTAVE_SEMITONES[patch.basicOctave ?? 1]));
    voice.active = true;
    voice.id = command.id;
    voice.lane = command.lane;
    voice.algorithm = patch.algorithm;
    voice.count = patch.operators.length;
    voice.patch = patch;
    voice.sampled = !!patch.samples;
    voice.drum = command.drumKey !== undefined;
    voice.keyOn = true;
    // The chip's velocity curve is the square root of the velocity's
    // fraction: half velocity is about -3 dB, not -6 dB.
    const velocity = Math.max(0, Math.min(1, (command.velocity ?? 100) / 127));
    voice.level = OUTPUT_LEVEL * Math.sqrt(velocity);
    voice.frequency = patch.samples
      ? patch.rate * (voice.drum ? 1 : 2 ** ((pitch - 60) / 12))
      : 440 * 2 ** ((pitch - 69) / 12);
    if (patch.rateRatio) {
      voice.frequency *= patch.rateRatio;
      voice.level *= patch.levelScale;
    }
    voice.fade = 1;
    voice.fadeStep = 0;
    voice.lfo = patch.lfo ?? 2;
    voice.hasLfo = false;
    voice.wheel = this.lanes[voice.lane].depth * MODULATION_WHEEL_CENTS;
    voice.out1.fill(0);
    voice.out2.fill(0);
    voice.control = 0;
    const keyCode = keyCodeOf(pitch);
    const rate = this.sampleRate;
    for (let index = 0; index < voice.count; index++) {
      const source = patch.operators[index];
      const operator = voice.operators[index];
      operator.multiple = MULTIPLES[source.multiple] * 2 ** (DETUNE_CENTS[source.detune] / 1200);
      operator.wave = WAVES[source.wave];
      operator.feedback = FEEDBACK_CYCLES[source.feedback];
      operator.ignoreKeyOff = source.ignoreKeyOff;
      operator.staticDb = source.totalLevel * 0.75 + KEY_SCALE_DB_PER_OCTAVE[source.keyScaleLevel] * Math.max(0, (pitch - 48) / 12);
      if (patch.touch && index === 0) operator.staticDb += 12 * (1 - velocity);
      operator.vibratoCents = source.vibrato ? VIBRATO_CENTS[source.vibratoDepth] : 0;
      operator.tremoloDb = source.tremolo ? TREMOLO_DB[source.tremoloDepth] : 0;
      if (source.vibrato || source.tremolo) voice.hasLfo = true;
      const attackRate = effectiveRate(source.attack, source.keyScaleRate, keyCode);
      // Amplitude per sample; rate 0 never rises and 60 or more starts full.
      operator.attackStep = attackRate >= 60 ? Infinity : attackRate === 0 ? 0 : 1 / (attackSeconds(attackRate) * rate);
      operator.attackLevel = 0;
      const step = value => {
        const effective = effectiveRate(value, source.keyScaleRate, keyCode);
        return effective === 0 ? 0 : SILENT_DB / (decaySeconds(effective) * rate);
      };
      operator.decayStep = step(source.decay);
      operator.sustainStep = step(source.sustainRate);
      // A release that never ends would hold a voice forever; the slowest
      // real rate stands in for zero.
      operator.releaseStep = step(Math.max(1, source.release));
      operator.sustainDb = source.sustainLevel === 15 ? 93 : source.sustainLevel * 3;
      operator.phase = 0;
      if (source.wave === WAVE_BRIGHT_NOISE) operator.seed = command.id | 0;
      operator.gain = 0;
      operator.gainStep = 0;
      operator.step = 0;
      operator.attenuation = SILENT_DB;
      operator.stage = operator.attackStep === 0 ? OFF : ATTACK;
      if (operator.attackStep === Infinity) {
        operator.attenuation = 0;
        operator.stage = operator.sustainDb === 0 ? SUSTAIN : DECAY;
      }
    }
    voice.oversample = false;
    this.tune(voice, true);
    const age = (command.age ?? 0) + Math.max(0, lateSeconds);
    if (patch.samples) {
      // EP is exclusive. Some kits leave only a frame or two after LP.
      // Repeating a constant or alternating pair would introduce DC or a
      // whistle. Treat those tails and percussion as single strikes.
      voice.looping = !voice.drum && patch.samples.length - patch.loop > 2;
      // XOF lets the envelope run after key-off. A stalled decay or a
      // sustained audible level would leave the loop running forever.
      const carrier = voice.operators[0];
      const reachesSustain = carrier.sustainDb === 0 || carrier.decayStep > 0;
      const fades = carrier.sustainStep > 0 || carrier.sustainDb + carrier.staticDb >= AUDIBLE_DB;
      if (voice.looping && !(reachesSustain && fades)) carrier.ignoreKeyOff = false;
      voice.wrapped = false;
      voice.position = age * rate * carrier.increment;
    }
    if (age > 0) for (let index = 0; index < voice.count; index++) this.advance(voice.operators[index], age * rate);
  }

  tune(voice, starting = false) {
    const lane = this.lanes[voice.lane];
    const ratio = voice.drum ? 1 : lane.ratio;
    for (let index = 0; index < voice.count; index++) {
      const operator = voice.operators[index];
      operator.increment = voice.frequency * operator.multiple * ratio / this.sampleRate;
      // Estimate the upper sidebands of a sine modulator from its peak
      // phase deviation in radians. Rich waves and strong feedback can
      // cross Nyquist at much lower fundamentals. Leave noise kits alone.
      if (voice.oversample || voice.sampled || voice.patch.drum || operator.stage === OFF) continue;
      const source = voice.patch.operators[index];
      const rich = source.wave !== 0 || (index % 2 === 0 && source.feedback >= 4);
      const width = CARRIERS[voice.algorithm].includes(index) ? 1 :
        1 + 2 * Math.PI * MODULATION_CYCLES * GAIN[Math.round(operator.staticDb * GAIN_STEPS)];
      if (operator.increment * width >= 0.45 || (rich && operator.increment >= 1 / 16)) {
        // Keep the higher rate for this note. A bend can cross the
        // threshold repeatedly. Fade in the FIR delay on the first one.
        voice.oversample = true;
        voice.history.fill(0);
        voice.head = 0;
        voice.blend = starting ? 0 : 32;
      }
    }
  }

  // advance moves an operator's envelope forward by a number of samples in
  // closed form, stage by stage. Live playback and a resumed note spend the
  // same fraction of a control period on each side of a stage boundary.
  advance(operator, samples) {
    if (operator.stage === ATTACK) {
      operator.attackLevel += operator.attackStep * samples;
      if (operator.attackLevel < 1) {
        operator.attenuation = attackDb(operator.attackLevel);
        return;
      }
      samples = (operator.attackLevel - 1) / operator.attackStep;
      operator.attenuation = 0;
      operator.stage = operator.sustainDb === 0 ? SUSTAIN : DECAY;
    }
    if (operator.stage === DECAY) {
      operator.attenuation += operator.decayStep * samples;
      if (operator.attenuation < operator.sustainDb) return;
      samples = (operator.attenuation - operator.sustainDb) / operator.decayStep;
      operator.attenuation = operator.sustainDb;
      operator.stage = SUSTAIN;
    }
    if (operator.stage === OFF) return;
    operator.attenuation += (operator.stage === SUSTAIN ? operator.sustainStep : operator.releaseStep) * samples;
    if (operator.attenuation >= SILENT_DB) {
      operator.attenuation = SILENT_DB;
      operator.stage = OFF;
    }
  }

  keyOff(voice, allNotesOff) {
    voice.keyOn = false;
    for (let index = 0; index < voice.count; index++) {
      const operator = voice.operators[index];
      if ((allNotesOff || !operator.ignoreKeyOff) && operator.stage !== OFF) operator.stage = RELEASE;
    }
  }

  cut(voice, fadeSeconds) {
    const samples = Math.max(1, fadeSeconds * this.sampleRate);
    voice.fadeStep = Math.max(voice.fadeStep, voice.fade / samples);
  }

  // render writes frames samples into each lane, starting at the context
  // time startTime, applying every command due before the block ends.
  render(lanes, frames, startTime) {
    for (const lane of lanes) lane.fill(0, 0, frames);
    const rate = this.sampleRate;
    let position = 0;
    while (position < frames) {
      let until = frames;
      while (this.queue.length) {
        const command = this.queue[0];
        const offset = Math.round((command.at - startTime) * rate);
        if (offset > position) {
          until = Math.min(frames, offset);
          break;
        }
        this.queue.shift();
        this.apply(command, (startTime + position / rate) - command.at);
      }
      if (until > position) this.renderSpan(lanes, position, until, startTime);
      position = until;
    }
    this.time = startTime + frames / rate;
  }

  // renderSpan renders one voice at a time across the span, one control
  // period at a time, each operator through the whole period before the next:
  // the same arithmetic in the same order per sample, without a call per
  // operator per sample.
  renderSpan(lanes, from, to, startTime) {
    for (const voice of this.voices) {
      if (!voice.active) continue;
      const lane = lanes[voice.lane];
      let sample = from, ended = false;
      while (sample < to) {
        if (voice.control === 0 && this.control(voice, startTime + sample / this.sampleRate)) {
          ended = true;
          break;
        }
        const count = Math.min(voice.control, to - sample);
        ended = voice.sampled ? this.renderSample(voice, lane, sample, count) : this.renderChunk(voice, lane, sample, count);
        voice.control -= count;
        sample += count;
        if (ended) break;
      }
      if (ended) this.finish(voice);
    }
  }

  // control moves a voice's envelopes, LFOs and pitch modulation on by one
  // control period and sets each operator's gain ramp toward where it will
  // be. It answers true when the voice has fallen silent.
  control(voice, time) {
    const lfo = voice.hasLfo ? SINE[((time * LFO_HZ[voice.lfo] * SINE_SIZE) | 0) & SINE_MASK] : 0;
    const wheel = voice.wheel ? voice.wheel * SINE[((time * LFO_HZ[2] * SINE_SIZE) | 0) & SINE_MASK] : 0;
    for (let index = 0; index < voice.count; index++) {
      const operator = voice.operators[index];
      this.advance(operator, CONTROL_SAMPLES);
      let target = 0;
      if (operator.stage !== OFF) {
        let db = operator.attenuation + operator.staticDb;
        if (operator.tremoloDb !== 0) db += operator.tremoloDb * (0.5 + 0.5 * lfo);
        if (db < SILENT_DB) {
          const position = db * GAIN_STEPS;
          const lower = position | 0;
          target = GAIN[lower] + (GAIN[lower + 1] - GAIN[lower]) * (position - lower);
        }
      }
      operator.gainStep = (target - operator.gain) / CONTROL_SAMPLES;
      const cents = operator.vibratoCents * lfo + wheel;
      operator.step = cents === 0 ? operator.increment : operator.increment * (1 + cents * 0.000577623); // ln(2)/1200
    }
    voice.control = CONTROL_SAMPLES;
    if (voice.patch.rateRatio && voice.operators[2].stage === OFF) return true;
    const carriers = CARRIERS[voice.algorithm];
    for (let index = 0; index < carriers.length; index++) {
      const operator = voice.operators[carriers[index]];
      if (operator.stage === ATTACK || operator.stage !== OFF && operator.attenuation + operator.staticDb < AUDIBLE_DB) return false;
    }
    return true;
  }

  renderBrightNoise(operator, count, output) {
    const gainStep = operator.gainStep;
    // First difference of white noise. Keep the last value across blocks
    // and seed each strike independently, including simultaneous hits.
    let seed = operator.seed, last = operator.phase, gain = operator.gain;
    for (let sample = 0; sample < count; sample++) {
      seed = (Math.imul(1664525, seed) + 1013904223) | 0;
      const value = seed / 4294967296;
      output[sample] = (value - last) * gain;
      gain += gainStep;
      last = value;
    }
    operator.seed = seed;
    operator.phase = last;
    operator.gain = gain;
  }

  // runOperator renders count samples of one operator into output, phase
  // modulated by the preceding operator's output (or null for none). Only
  // the first and third operators feed back into themselves.
  // Scale the modulator outputs into the phase deviation in cycles as the
  // carrier reads them. This saves a separate pass over each control period.
  runOperator(voice, index, count, modulation, output) {
    const operator = voice.operators[index];
    const scale = voice.oversample ? 0.5 : 1;
    const step = operator.step * scale, gainStep = operator.gainStep * scale;
    const { samples, shift } = operator.wave;
    const mask = samples.length - 1;
    const feedback = index === 0 || index === 2 ? operator.feedback * 0.5 : 0;
    let phase = operator.phase, gain = operator.gain;
    if (feedback === 0 && mask >= 0) {
      // No feedback history is read for this operator during this note.
      for (let sample = 0; sample < count; sample++) {
        phase += step;
        if (phase >= 1) phase -= phase | 0;
        const input = modulation === null ? 0 : modulation[sample] * MODULATION_CYCLES;
        const position = Math.floor((phase + input) * SINE_SIZE) >>> shift;
        output[sample] = gain > 0 ? samples[position & mask] * gain : 0;
        gain += gainStep;
      }
      operator.phase = phase;
      operator.gain = gain;
      return;
    }
    let previous = voice.out1[index], older = voice.out2[index];
    for (let sample = 0; sample < count; sample++) {
      phase += step;
      // An operator above the sampling rate's reach steps a cycle or more,
      // and aliases as the chips' own phase counters do.
      if (phase >= 1) phase -= phase | 0;
      let input = modulation === null ? 0 : modulation[sample] * MODULATION_CYCLES;
      if (feedback !== 0) input += (previous + older) * feedback;
      let value = 0;
      if (gain > 0) {
        // Round down before shifting. Truncating toward zero picks the
        // following table entry for a negative fractional phase.
        const position = Math.floor((phase + input) * SINE_SIZE) >>> shift;
        value = (mask >= 0 ? samples[position & mask] : Math.random() * 2 - 1) * gain;
      }
      gain += gainStep;
      older = previous;
      previous = value;
      output[sample] = value;
    }
    operator.phase = phase;
    operator.gain = gain;
    voice.out1[index] = previous;
    voice.out2[index] = older;
  }

  // Each hit owns only its fractional cursor and envelope. Stop at the
  // declared end even if there is padding at the end of the ADPCM block.
  renderSample(voice, lane, offset, count) {
    const { samples, loop } = voice.patch;
    const carrier = voice.operators[0];
    let position = voice.position, gain = carrier.gain;
    const level = voice.level / 32768;
    for (let i = 0; i < count; i++) {
      if (position >= samples.length) {
        if (!voice.looping) return true;
        // A high bend or a restored age may span many complete periods.
        voice.wrapped = true;
        position = loop + (position - loop) % (samples.length - loop);
      }
      const index = position | 0;
      const a = samples[index], b = index + 1 < samples.length ? samples[index + 1] : voice.looping ? samples[loop] : 0;
      if (voice.fadeStep && (voice.fade -= voice.fadeStep) <= 0) return true;
      const fraction = position - index;
      let value = a + (b - a) * fraction;
      if (carrier.step > 1) {
        // Blend through unity so vibrato cannot toggle the filter abruptly.
        const filtered = filteredSample(voice, index, fraction, carrier.step);
        value += (filtered - value) * Math.min(1, (carrier.step - 1) * BANDS);
      }
      if (lane) lane[offset + i] += value * gain * level * voice.fade;
      position += carrier.step;
      gain += carrier.gainStep;
    }
    voice.position = position;
    carrier.gain = gain;
    return !voice.looping && position >= samples.length;
  }

  // Sum carriers before filtering. Each pair produces one output in
  // place. Keep the history across control periods and render calls.
  decimate(voice, count, first, second, third, fourth) {
    const history = voice.history;
    let head = voice.head;
    for (let i = 0; i < count; i++) {
      let value = first[i];
      if (second !== null) value += second[i];
      if (third !== null) value += third[i];
      if (fourth !== null) value += fourth[i];
      head = (head + 1) & 31;
      history[head] = value;
      if (!(i & 1)) continue;
      const centre = head - 16;
      let filtered = 0.5 * history[centre & 31];
      for (let j = 0; j < halfBand.length; j++) {
        const n = 2 * j + 1;
        filtered += halfBand[j] * (history[(centre - n) & 31] + history[(centre + n) & 31]);
      }
      if (voice.blend) filtered += (value - filtered) * (voice.blend-- / 32);
      first[i >> 1] = filtered;
    }
    voice.head = head;
  }

  // renderChunk renders count samples of a voice into its lane through the
  // algorithm's connections and the voice's level and fade. It answers true
  // when a fade has finished the voice.
  renderChunk(voice, lane, offset, count) {
    if (voice.oversample) count *= 2;
    const a = this.scratch[0], b = this.scratch[1], c = this.scratch[2], d = this.scratch[3];
    let first = null, second = null, third = null, fourth = null;
    if (voice.operators[0].wave === WAVES[WAVE_BRIGHT_NOISE]) this.renderBrightNoise(voice.operators[0], count, a);
    else this.runOperator(voice, 0, count, null, a);
    switch (voice.algorithm) {
      case 0:
        this.runOperator(voice, 1, count, a, b);
        first = b;
        break;
      case 1:
        this.runOperator(voice, 1, count, null, b);
        first = a; second = b;
        break;
      case 2:
        this.runOperator(voice, 1, count, null, b);
        this.runOperator(voice, 2, count, null, c);
        this.runOperator(voice, 3, count, null, d);
        first = a; second = b; third = c; fourth = d;
        break;
      case 3:
        this.runOperator(voice, 1, count, null, b);
        this.runOperator(voice, 2, count, b, c);
        // Only this algorithm sums two modulators. Both are spent after d.
        for (let sample = 0; sample < count; sample++) a[sample] += c[sample];
        this.runOperator(voice, 3, count, a, d);
        first = d;
        break;
      case 4:
        this.runOperator(voice, 1, count, a, b);
        this.runOperator(voice, 2, count, b, c);
        this.runOperator(voice, 3, count, c, d);
        first = d;
        break;
      case 5:
        this.runOperator(voice, 1, count, a, b);
        this.runOperator(voice, 2, count, null, c);
        this.runOperator(voice, 3, count, c, d);
        first = b; second = d;
        break;
      case 6:
        this.runOperator(voice, 1, count, null, b);
        this.runOperator(voice, 2, count, b, c);
        this.runOperator(voice, 3, count, c, d);
        first = a; second = d;
        break;
      default:
        this.runOperator(voice, 1, count, null, b);
        this.runOperator(voice, 2, count, b, c);
        this.runOperator(voice, 3, count, null, d);
        first = a; second = c; third = d;
    }
    if (voice.oversample) {
      this.decimate(voice, count, first, second, third, fourth);
      count /= 2;
      second = third = fourth = null;
    }
    const level = voice.level;
    const envelope = voice.patch.rateRatio ? voice.operators[2] : null;
    if (!envelope && lane && second === null && voice.fadeStep === 0) {
      for (let sample = 0; sample < count; sample++) lane[offset + sample] += first[sample] * level;
      return false;
    }
    for (let sample = 0; sample < count; sample++) {
      let value = first[sample];
      if (second !== null) value += second[sample];
      if (third !== null) value += third[sample];
      if (fourth !== null) value += fourth[sample];
      if (envelope) {
        value *= envelope.gain;
        envelope.gain += envelope.gainStep;
      }
      if (voice.fadeStep !== 0) {
        voice.fade -= voice.fadeStep;
        if (voice.fade <= 0) return true;
      }
      if (lane) lane[offset + sample] += value * level * voice.fade;
    }
    return false;
  }
}

// The AudioWorklet side. In a window this block does nothing; the page then
// imports FMSynth for its ScriptProcessor.
if (typeof registerProcessor === "function") {
  registerProcessor("wfeature-fm", class extends AudioWorkletProcessor {
    constructor() {
      super();
      this.ended = [];
      this.synth = new FMSynth(sampleRate);
      this.synth.onEnded = id => this.ended.push(id);
      this.port.onmessage = event => {
        for (const command of event.data) this.synth.handle(command);
        this.report();
      };
    }

    report() {
      if (this.ended.length) {
        this.port.postMessage(this.ended);
        this.ended = [];
      }
    }

    process(inputs, outputs) {
      const lanes = outputs[0];
      if (lanes && lanes.length) this.synth.render(lanes, lanes[0].length, currentTime);
      this.report();
      return true;
    }
  });
}

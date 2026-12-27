import assert from "node:assert/strict";
import { test } from "node:test";
import { createGameSettings } from "./game-settings.js";
import { createKeypadLayout, GRID_KEY } from "./keypad-layout.js";
import { createAudioSettings } from "./audio-settings.js";
import { exportSettings, readSettings, applySettings } from "./settings-file.js";
import { createSafeStorage } from "./storage.js";
import "./text-fixture.mjs";

const memory = () => {
  const values = new Map();
  return createSafeStorage(() => ({
    get length() { return values.size; },
    key: index => [...values.keys()][index],
    getItem: key => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, value),
  }));
};

const a = "games/one/test.zip";
const b = "games/two/test.zip";

test("controls and volumes opt in independently, inherit common values and follow the full path", () => {
  const base = memory();
  const controls = createGameSettings("controls", base);
  const sound = createGameSettings("volume", base);
  const volume = createAudioSettings(sound);
  volume.remember("midi", 70);
  volume.remember("pcm", 20);
  createKeypadLayout(controls).useShape("type2");
  controls.select(a);
  sound.select(a);
  assert.equal(controls.enabled(), false);
  controls.enable(true);
  assert.equal(sound.enabled(), false);
  assert.equal(createKeypadLayout(controls).shape(), "type2");
  const layout = createKeypadLayout(controls);
  layout.useShape("type4");
  assert.ok(layout.set("r2c1", "5").ok);
  const bindings = ["wfeature:keyBindings", "wfeature:padBindings", "wfeature:padBindingsRaw"];
  for (const key of bindings) controls.setItem(key, "{}");
  assert.ok(base.getItem(GRID_KEY + ":" + a));
  assert.equal(base.getItem(GRID_KEY), null);
  assert.equal(base.getItem("wfeature:keypadLayout"), "type2");
  sound.enable(true);
  volume.remember("midi", 0);
  controls.select(b);
  sound.select(b);
  assert.equal(createKeypadLayout(controls).shape(), "type2");
  for (const key of bindings) assert.equal(controls.getItem(key), null);
  assert.equal(volume.stored("midi"), 70);
  volume.remember("pcm", 35);
  sound.select(a);
  assert.equal(volume.stored("midi"), 0);
  assert.equal(volume.stored("pcm"), 35);
  sound.enable(false);
  assert.equal(volume.stored("midi"), 70);
  assert.equal(sound.enabled(), false);

  const restored = memory();
  applySettings(readSettings(exportSettings(base).text), restored);
  const fresh = createGameSettings("controls", restored);
  fresh.select(a);
  assert.equal(fresh.enabled(), true);
  assert.equal(createKeypadLayout(fresh).shape(), "type4");
  assert.equal(createKeypadLayout(fresh).keyAt("r2c1"), "5");
  for (const key of bindings) assert.equal(fresh.getItem(key), "{}");
  const audio = createGameSettings("volume", restored);
  audio.select(a);
  assert.equal(audio.enabled(), false);
  audio.enable(true);
  assert.equal(createAudioSettings(audio).stored("midi"), 0);
  fresh.select("");
  fresh.enable(true);
  assert.equal(fresh.enabled(), false);
  assert.equal(createKeypadLayout(fresh).shape(), "type2");
});

test("blocked storage retains a separate game volume for the life of the page", () => {
  const scope = createGameSettings("volume", createSafeStorage(() => null));
  const audio = createAudioSettings(scope);
  scope.select(a);
  scope.enable(true);
  audio.remember("pcm", 91);
  scope.select(b);
  assert.equal(audio.stored("pcm"), 50);
  scope.select(a);
  assert.equal(audio.stored("pcm"), 91);
});

test("a long escaped picker path keeps both switches and the muted channel through backup", () => {
  for (const length of [54, 55, 251]) {
    const name = encodeURIComponent("\uac00".repeat(length));
    const path = `games/${name}/${name}.zip`;
    const base = memory();
    for (const group of ["volume", "controls"]) {
      const settings = createGameSettings(group, base);
      settings.select(path);
      settings.enable(true);
      if (group === "volume") createAudioSettings(settings).remember("midi", 0);
      else createKeypadLayout(settings).useShape("type3");
    }
    const restored = memory();
    applySettings(readSettings(exportSettings(base).text), restored);
    const volume = createGameSettings("volume", restored);
    const controls = createGameSettings("controls", restored);
    volume.select(path);
    controls.select(path);
    assert.equal(createAudioSettings(volume).stored("midi"), 0);
    assert.equal(createKeypadLayout(controls).shape(), "type3");
  }
});

import { capturing, clearLog, recordEvent, saveReport, stopLogCapture, subscribeLog } from "./debug-log.js";
import { PageAudio } from "./audio.js";
import { initAudioSettings } from "./audio-settings.js";
import { AV_SYNC_MAX, AV_SYNC_MIN, AV_SYNC_STEP, DelayedPictures, pictureDelay, rememberAVSync, soundDelay, storedAVSync } from "./av-sync.js";
import { createRapidFire, RAPID_FIRE } from "./rapid-fire.js";
import { createKeyHolds } from "./key-holds.js";
import { createGameSettings } from "./game-settings.js";
import { createGameSpeed } from "./game-speed.js";
import { AUTO_SCREEN, createScreenChoice, sizeOf } from "./screen-choice.js";
import { initKeypadEditor, fitKeypadLabel } from "./keypad-editor.js";
import { SETTINGS } from "./keypad-layout.js";
import { GameSession, playAudioEvents, sessionAvailable } from "./session.js";
import { Magnifier, unionRect } from "./magnify.js";
import { initAccounts, accountOwnerKey } from "./account.js";
import { browserToken, browserTokenKey, createSessionLink } from "./session-link.js";
import { local as localStore, session as sessionStore } from "./storage.js";
import { createTouchStream, guestPoint } from "./touch.js";
import { groupLabel, initAddGame, initRemoveGame, syncRemoveButton } from "./add-game.js";
import { initGameBrowser } from "./game-browser.js";
import { initCheckpoints, initCheckpointPreview, isCheckpointKey } from "./checkpoint.js";
import { createTextInputDialog } from "./text-input.js";
import { askToConfirm } from "./confirm.js";
import { initSaveBackup } from "./save-backup.js";
import { initSettingsFile } from "./settings-file.js";
import { reach } from "./reach.js";
import { createVibration, initVibrationSetting } from "./vibrate.js";
import { FULLSCREEN, createFullscreen } from "./fullscreen.js";
import {
  PAD_BINDINGS_KEY,
  RAW_PAD_BINDINGS_KEY,
  assignPad,
  createPadInput,
  createPadRumble,
  inputLabel,
  loadPadBindings,
  loadRawPadBindings,
  padActions,
  rawInputs,
  standardInputs,
  storeRawTable,
  targetLabel,
} from "./gamepad.js";
import {
  assign,
  bindable,
  clear as clearBinding,
  codeLabel,
  codeLookup,
  heldBy,
  keyLabel,
  keyOrder,
  loadBindings,
} from "./keybindings.js";
import { phrase, readPageText, useText } from "./text.js";

// The page's words, which the server put in the page; see text.js. They are
// installed before anything below can show one.
useText(readPageText(document));

// The sink is registered once the session is up and before any game starts, so
// a game's very first sound has somewhere to go. The AudioContext behind it
// still waits for a user gesture, which starting a game supplies.
let pageAudio = null;

// The emulator runs on the server and this page draws the pictures it sends.
// The page ran it itself once, in WebAssembly; the same build measured about
// fifteen times slower on a phone than on a desktop, and the cost was Go's
// WebAssembly backend rather than the emulator, so a phone that emulates
// cannot play. Nothing here emulates any more.
let session = null;

const canvas = document.getElementById("canvas");
const canvasContext = canvas.getContext("2d", { alpha: false });
const statusMessage = document.getElementById("status-message");
const statusText = document.getElementById("status-text");

// A window this wide has an empty margin beside a 3:4 phone screen, and the
// stylesheet spends it on the settings and cheat panels. Narrower than this the
// two are modals instead, which several behaviours turn on, so the question is
// asked in one place. The width matches the breakpoint in style.css, where a
// second margin at 1180px takes the run log as well.
const dockedPanels = window.matchMedia("(min-width: 900px)");

// 전체화면 puts the keypad away and gives the game screen the window, rails
// included, so the panels are modals in it whatever the width. Restored before
// anything else draws; see fullscreen.js.
const fullscreen = createFullscreen({
  root: document.documentElement,
  storage: localStore,
  changed: on => fullscreenChanged(on),
});
const panelsDocked = () => dockedPanels.matches && !fullscreen.on;

// Browser key names to the MIDP-style codes the server translates into WIPI key
// values. The keypad buttons carry the same names in their data-key attribute.
const keyCodes = new Map([
  ["1", 49],
  ["2", 50],
  ["3", 51],
  ["4", 52],
  ["5", 53],
  ["6", 54],
  ["7", 55],
  ["8", 56],
  ["9", 57],
  ["0", 48],
  ["*", 42],
  ["#", 35],
  ["CLR", 8],
  // The send key. A game that answers it at all usually answers with a quick
  // save, and no other button on the keypad reaches it.
  ["CALL", 10],
  // The handset's left soft key, which its own screen labelled 메뉴 and which
  // a title of this era puts its in-game menu on. It needs no translating
  // anywhere: WIPI's MH_KEY_SOFT1 and the MIDP value a MIDlet of this era
  // compares against are the same -6, so the server hands it to a WIPI game
  // and to a MIDlet unchanged.
  ["MENU", -6],
  // The right soft key, and -7 for the same reason -6 is the left one:
  // MH_KEY_SOFT2 and the MIDP value are one number. A title's help names it by
  // where it sat — 우측상단키 — and hangs a minimap, a world map or a pause on
  // it with no other key for them.
  ["SOFT2", -7],
  ["UP", 141],
  ["DOWN", 146],
  ["LEFT", 142],
  ["RIGHT", 145],
  ["OK", 148],
]);

// Which physical key sends which phone key. The table itself lives in
// keybindings.js, phone key first, because that is the direction the settings
// panel lists it and the direction its one rule is stated in; keyboardMap is
// the same table the way a keydown asks it. Both are state rather than
// constants: the user can move any key, and rebinding rewrites the pair.
const controlSettings = createGameSettings("controls");
const volumeSettings = createGameSettings("volume");
const KEY_BINDINGS_KEY = "wfeature:keyBindings";

const storedBindings = () => {
  try {
    return JSON.parse(controlSettings.getItem(KEY_BINDINGS_KEY) ?? "null");
  } catch {
    // Storage itself cannot throw here — storage.js answers rather than
    // raising — but a half-written entry still parses as nothing, and the
    // defaults are the answer for that too.
    return null;
  }
};

let keyBindings = loadBindings(storedBindings());
let keyboardMap = codeLookup(keyBindings);

// Which phone key each control of a game controller sends. A controller the
// browser recognises — nearly all of them — is read in one standard layout and
// shares one table; one it does not is read button by button and keeps a table
// of its own under the name the browser gives it. See gamepad.js.
const storedRecord = key => {
  try {
    return JSON.parse(controlSettings.getItem(key) ?? "null");
  } catch {
    return null;
  }
};

let padBindings = loadPadBindings(storedRecord(PAD_BINDINGS_KEY));
let rawPadBindings = loadRawPadBindings(storedRecord(RAW_PAD_BINDINGS_KEY));
const padTable = pad => (pad.standard ? padBindings : rawPadBindings[pad.id] ?? {});

// Assigned by initPadBindings, which is what the panel's rows listen through.
let showPadActivity = () => {};

// Set while the settings panel is waiting for a key to bind. It takes the press
// instead of the game, which is the whole of the difference between changing a
// key and pressing it.
let pendingCapture = null;

// The status popup is raised by having something to say and lowered by the
// empty string, which is how every caller already cleared the old status line.
// Nothing dismisses it on a timer: everything it carries — a session that
// died, a game that exited, a report that was written — is worth reading at
// the reader's pace, and it covers nothing that moves while it is up.
const setStatus = message => {
  statusText.textContent = message;
  statusMessage.classList.toggle("visible", message !== "");
};

const statusVisible = () => statusMessage.classList.contains("visible");

const initStatus = () => {
  document.getElementById("status-close")?.addEventListener("click", () => setStatus(""));
};

// Something the person asked for did not happen. The status line is what they
// can act on; the run log needs the same sentence as an event of its own,
// because that is what a later reading of the log looks for. **A start that
// the server refuses arrives here and nowhere else** — the session's own error
// handler covers a running game, not a request that was answered with an
// error — so without this line the worst failure a title can have, no first
// frame at all, left the log with nothing but a stack trace.
const reportError = error => {
  const message = error instanceof Error ? error.message : String(error);
  setStatus(message);
  recordEvent(`failed: ${message}`);
  console.error(error);
};

// A game that closes itself inside its own start is not a failure. Titles of
// this era do it on purpose: the first run installs the game and says so, and
// the second run finds nothing left to do. The picker comes back either way —
// what changes is that the player is told the game ended rather than shown the
// platform's own text as a fault. The text still goes to the run log, because
// that is where an ending is investigated.
const reportEndingOrError = error => {
  if (!error?.exited) {
    reportError(error);
    return;
  }
  recordEvent(`session exited during start: ${error.message}`);
  setStatus(phrase("status.game-quit"));
};

// The last selection survives returning to the picker.
const shared = document.documentElement.dataset.mode === "shared";
let accountGate = null;
let accountGeneration = 0;
const signedIn = () => !shared || document.documentElement.dataset.auth === "player";
const canChooseGame = () => sessionLink?.state() === "ready" || (shared && sessionLink?.state() === "occupied");
const LAST_GAME_KEY = "wfeature:lastGame";
const FRAME_SCALE_KEY = "wfeature:frameScale";
// The screen is remembered per game rather than once for the page: it is a
// property of the title — which artwork its archive carries — and not a taste.
// See screen-choice.js for what "auto" sends and what an earlier page's value
// means now: choice is what the menu says for a game, screen what a start for
// it carries.
const screenChoice = createScreenChoice();

// The screen the automatic choice takes for each game this page has run, so
// the menu can say it: "자동" alone tells a player nothing about why the game
// looks the way it does. The server says it in every started message — a
// start on a chosen size, a quick load and a return included — because the
// page cannot read the archive.
const automaticScreens = new Map();

// A restart the screen menu asked for: the game is stopped, the picker comes
// back, and this names the game to start again on the screen just chosen.
let restartAfterStop = "";

// Redraws the screen menu, its note and its restart for whatever game the
// menu is about; the settings wiring replaces it once the menu exists.
let refreshScreenSetting = () => {};

// chosenGame is the game the screen setting is about: whatever the list is
// showing, and the last game played once the list is gone.
const chosenGame = () => gameRunning ? currentGamePath : document.getElementById("game-select")?.value || lastGame() || "";

// The handset's motor. The guest asks, the server passes the request on, and
// this is where it is decided whether anything happens — including on a
// browser that has no vibrator and for a person who switched it off. It is
// built once because the setting outlives any one game. A connected game
// controller's motor takes the same requests.
const gamepads = () => {
  try {
    return globalThis.navigator?.getGamepads?.() ?? [];
  } catch {
    // A page embedded where controllers are not allowed is refused outright.
    return [];
  }
};
const vibration = createVibration({
  navigator: globalThis.navigator,
  storage: localStore,
  rumble: createPadRumble({ gamepads }),
});
let vibrationSetting = { refresh() {} };

const rememberGame = path => localStore.setItem(LAST_GAME_KEY, path);

const lastGame = () => localStore.getItem(LAST_GAME_KEY);

// The gear and its panel keep their places for the whole run, so starting a
// game only takes the picker off the canvas.
const hideGameSelect = () => {
  const prestart = document.getElementById("prestart");
  prestart?.classList.add("hidden");
  if (prestart) prestart.inert = true;
};

let gameRunning = false;
// Names the saved report after the game it came from.
let currentGameLabel = "";
let currentGamePath = "";
let currentArchiveID = "";
// The platform the running session belongs to, as the engine detected it.
// Empty until a game has been started.
let currentPlatform = "";

// Whether this platform can say what wrote an address. The panel asks before it
// offers the control, because the poll that keeps the panel live shares a call
// with the write hits: on a platform that cannot record them the poll threw
// every interval, the error reached the page, and the candidate refresh behind
// it never ran — the whole panel read as broken over a feature it never had.
let canWatchWrites = false;

// Whether a touch on the canvas would reach the running game, and the screen
// the game believes it has. Both come from the server's `started`: only one
// platform takes a touch at all, and a page that forwarded every thumb to the
// others would be sending messages nothing reads. The screen size is what the
// canvas geometry is undone back to; see touch.js.
let canTouch = false;
let guestScreen = { width: 0, height: 0 };

// The cheat panel is wired once and re-read per game. What it may offer is a
// property of the session — which platform, and whether that platform can
// watch writes — but the listeners and the poll belong to the page. Running
// the whole of initCheat per game stacked a second click handler and a second
// poller on the same panel every time a game was started.
let cheatWired = false;
let resetCheatPanel = () => {};

let sessionLink = null;
let releaseInput = () => {};
let checkpointControls;
let showCheckpointPreview = () => {};
const textInputDialog = createTextInputDialog({ document, getSession: () => session, releaseInput: () => releaseInput() });
document.getElementById("text-input-toggle")?.addEventListener("click", () => textInputDialog.open());

const sendKey = (eventType, name) => {
  const code = keyCodes.get(name);
  if (code === undefined || !gameRunning) return;
  if (eventType === "press") pageAudio?.activate();
  // Input lands in the log too, so a live watcher can line up what the guest
  // did against what was actually pressed.
  recordEvent(`key ${eventType} ${name} (${code})`);
  // Nothing waits for an acknowledgement: a key is worth one packet, and a
  // round trip per press would put the network in the input path.
  session?.sendKey(eventType, code);
};

// The cells that hold one of this page's own controls rather than a phone key.
// They act on clicks, never on a held key or a slide, and send no handset key.
const localControl = name =>
  name === RAPID_FIRE || name === SETTINGS || name === FULLSCREEN || isCheckpointKey(name);

// The rapid-fire button says which mode it is in.
const rapidFireModes = {
  off: "keypad.rapid-fire.off",
  manual: "keypad.rapid-fire.manual",
  auto: "keypad.rapid-fire.auto",
};
const rapidFireCaption = () => {
  const mode = rapidFire.mode();
  return phrase("keypad.rapid-fire", { mode: Object.hasOwn(rapidFireModes, mode) ? phrase(rapidFireModes[mode]) : mode });
};

const drawRapidFire = () => {
  for (const button of document.querySelectorAll(`button[data-key="${RAPID_FIRE}"]`)) {
    const label = button.querySelector(".keypad-label") ?? button;
    const caption = rapidFireCaption();
    label.textContent = caption;
    fitKeypadLabel(label);
    button.setAttribute("aria-label", caption);
  }
};
const rapidFire = createRapidFire({ send: sendKey, changed: drawRapidFire });

// The switch's own press, from its cell or from a game controller's button.
const cycleRapidFire = () => {
  if (keypadArranging || !gameRunning || document.hidden) return;
  pageAudio?.activate();
  rapidFire.cycle();
};

// The settings key, likewise. While the pad is being edited, a press on the
// key picks its cell instead.
const toggleSettings = () => {
  if (!keypadArranging) document.getElementById("settings-panel")?.classList.toggle("visible");
};

// 전체화면, from its cell, its settings button or a controller. The editor
// arranges a keypad this would hide, so a press while it is open is the
// editor's.
const toggleFullscreen = () => {
  if (!keypadArranging) fullscreen.toggle();
};

// The way back from 전체화면 sits against the picture rather than in the
// window's corner, where on a tall phone it was a hand's width above the game
// and easy to miss: just above the picture's top-right corner when there is
// room there, and just beside that corner when the picture takes the whole
// height. The layout always leaves room on one of the two (`:root.fullscreen`
// in style.css), and the stylesheet's corner is where it is until this runs.
const EXIT_GAP = 8;
const placeFullscreenExit = () => {
  const button = document.getElementById("fullscreen-exit");
  const picture = document.querySelector(".canvas-wrapper")?.getBoundingClientRect();
  if (!fullscreen.on || !button || !picture) return;
  const size = button.offsetWidth;
  // The operating system's strip at the top, which the button stays below.
  const safeTop = parseFloat(getComputedStyle(document.querySelector(".stage-main")).paddingTop) || 0;
  const above = picture.top - safeTop >= size + EXIT_GAP;
  button.style.top = `${above ? picture.top - EXIT_GAP - size : picture.top}px`;
  button.style.left = `${above ? picture.right - size : picture.right + EXIT_GAP}px`;
  button.style.right = "auto";
};

// What follows the layout. A panel open beside the game would be a modal over
// it in the new one, so the panels go back to what the layout opens with: the
// settings docked on a wide window and nothing over the game.
const fullscreenChanged = on => {
  document.getElementById("cheat-panel")?.classList.remove("visible");
  document.getElementById("settings-panel")?.classList.toggle("visible", panelsDocked());
  const toggle = document.getElementById("fullscreen-toggle");
  if (toggle) {
    toggle.textContent = phrase(on ? "fullscreen.leave" : "fullscreen.enter");
    toggle.setAttribute("aria-pressed", String(on));
  }
  placeFullscreenExit();
  recordEvent(`fullscreen ${on ? "on" : "off"}`);
};

// What a game controller's button does when it is bound to one of the page's
// own controls rather than to a phone key.
const padAction = name => {
  if (name === SETTINGS) toggleSettings();
  else if (name === RAPID_FIRE) cycleRapidFire();
  else if (name === FULLSCREEN) toggleFullscreen();
  else if (isCheckpointKey(name)) void checkpointControls?.run(name);
};

const initInput = () => {
  // A key can be printed on more than one button — the shipped type3 puts 1 and
  // 3 on the direction pad while the number pad keeps them, and the editor lets
  // anybody do the same to any key — so lighting a key lights every button
  // carrying it.
  //
  // It is a list rather than a table because the layout moves: the cells carry
  // no key until the editor has rendered, and every later edit makes the
  // previous listing wrong. The editor calls this one, which is the whole of
  // the arrangement.
  const buttonsByKey = new Map();
  relistKeypadButtons = () => {
    buttonsByKey.clear();
    for (const button of document.querySelectorAll("button[data-key]")) {
      const named = buttonsByKey.get(button.dataset.key) ?? [];
      named.push(button);
      buttonsByKey.set(button.dataset.key, named);
    }
  };
  relistKeypadButtons();

  // A phone has no hover and the keypad is drawn rather than native, so this
  // class is the whole of the answer a finger gets. It is held for exactly as
  // long as the key is, which is why the keyboard raises it too: what is lit
  // is what the game is being sent.
  const showPressed = (name, down) => {
    for (const button of buttonsByKey.get(name) ?? []) button.classList.toggle("pressed", down);
  };

  const holds = createKeyHolds({
    press: name => {
      showPressed(name, true);
      rapidFire.press(name);
    },
    release: name => {
      showPressed(name, false);
      rapidFire.release(name);
    },
  });

  // Typing into the cheat panel must not reach the game.
  const isTextEntry = target =>
    target instanceof HTMLElement && (target.tagName === "INPUT" || target.tagName === "SELECT" || target.tagName === "TEXTAREA" || target.isContentEditable);

  // Activation belongs to the group, so moving or merging a button does not
  // depend on the old band's container still existing.
  const padKey = element => {
    const button = element?.closest?.("button[data-key]");
    return button?.dataset.activation === "slide" && !button.disabled && !localControl(button.dataset.key)
      ? button.dataset.key : null;
  };

  // Where a slide may begin. A finger that goes down on the screen or in the
  // margins is on a handset and takes the keys it reaches, which is the whole
  // point of the gesture. Three places are not that: the run log and the cheat
  // panel are a document, and they scroll and are selected; any other button is
  // a control that was aimed at; and the keypad's own frame is where the top
  // row sits, the strip this gesture is deliberately kept out of.
  const slidesFrom = target =>
    target instanceof Element &&
    !isTextEntry(target) &&
    !target.closest(".log-view, .cheat-panel") &&
    !target.closest("button") &&
    !target.matches(".button-container");

  // A touch on the game's screen, for the one platform that has one. The
  // stream holds the press/drag/release rules and touch.js turns a client
  // point into the game's own pixels; what is left here is the DOM.
  const touch = createTouchStream({
    press: (x, y) => session?.sendPointer("press", x, y),
    drag: (x, y) => session?.sendPointer("drag", x, y),
    release: (x, y) => session?.sendPointer("release", x, y),
  });

  // touchPoint answers where on the game's screen an event landed, or null for
  // the bezel beside the picture. The canvas's backing store is the magnified
  // frame the server sent; guestScreen is the screen the game thinks it has.
  const touchPoint = event =>
    guestPoint({
      rect: canvas.getBoundingClientRect(),
      frameWidth: canvas.width,
      frameHeight: canvas.height,
      screenWidth: guestScreen.width,
      screenHeight: guestScreen.height,
      clientX: event.clientX,
      clientY: event.clientY,
    });

  // Whether this finger is touching the game rather than reaching for a key.
  // Only a game that takes a touch claims one: on every other title a finger
  // going down on the screen is still the start of a keypad slide, which is a
  // gesture that predates this and that those titles depend on.
  const touchesTheGame = target =>
    canTouch && gameRunning && target instanceof Element && target.closest("#canvas");

  // The keys are not bound one by one, because a slide has to be able to begin
  // where there is no key: pressing the pad is one gesture and the finger that
  // arrives from the screen or the margin is the same finger.
  document.addEventListener("pointerdown", event => {
    const target = event.target instanceof Element ? event.target : null;
    // The editor owns its pointer gestures while open. Guest input stays idle.
    if (keypadArranging) return;
    if (touchesTheGame(target) && touch.down(event.pointerId, touchPoint(event))) {
      pageAudio?.activate();
      // The canvas keeps the moves and the release once the finger leaves it,
      // for the same reason a key button does — and without it a drag off the
      // screen would simply stop arriving.
      event.preventDefault();
      canvas.setPointerCapture?.(event.pointerId);
      return;
    }
    const button = target?.closest("button[data-key]");
    if (button && !button.disabled) {
      // Local controls need the native click. Canceling their pointerdown also
      // suppresses the touch-generated click in WebKit.
      if (localControl(button.dataset.key)) return;
      event.preventDefault();
      // Capture keeps the moves and the release coming once the finger leaves
      // the button it started on. A finger that started beside the keys needs
      // nothing of the sort: its events already belong to no button, and the
      // window hears them wherever it goes.
      button.setPointerCapture(event.pointerId);
      const name = button.dataset.key;
      if (padKey(button)) holds.moveTo(event.pointerId, name);
      else holds.latch(event.pointerId, name);
      return;
    }
    if (slidesFrom(target)) holds.track(event.pointerId);
  });

  document.addEventListener("click", event => {
    if (event.target?.closest?.(`button[data-key="${RAPID_FIRE}"]`)) cycleRapidFire();
  });

  // Capture also means the event no longer says what is under the finger — it
  // is still addressed to the button the press started on — so the point is
  // asked instead. Off the pad the answer is null, and the key that was held is
  // let go until the finger comes back. Direct-press groups are outside a slide.
  const keyUnder = event => padKey(document.elementFromPoint(event.clientX, event.clientY));

  window.addEventListener(
    "pointermove",
    event => {
      // Only the finger that owns the touch belongs to the canvas, and the
      // stream says so: `move` answers false for any other pointer. Taking
      // the window over for as long as a touch was held stopped the *other*
      // finger's keypad slide — one thumb resting on the screen and the pad
      // went back to press-only, which is exactly the gesture a slide exists
      // to be. A move the stream did not take falls through to the pad.
      if (touch.holding() && touch.move(event.pointerId, touchPoint(event))) return;
      if (!holds.tracking(event.pointerId)) return;
      holds.moveTo(event.pointerId, keyUnder(event));
    },
    { passive: true },
  );

  const release = event => {
    // A cancel is a finger the browser took away — a system gesture, a call
    // arriving — and the guest is owed the release either way, or it is left
    // holding a touch nothing will ever lift.
    if (touch.holding() && touch.up(event.pointerId, touchPoint(event))) return;
    holds.lift(event.pointerId);
  };
  window.addEventListener("pointerup", release);
  window.addEventListener("pointercancel", release);
  window.addEventListener("lostpointercapture", release);

  // Resting on a key or smearing across the pad is a gesture the browser reads
  // as its own: Android offers to translate or search the word under the
  // finger, iOS offers to copy it, and either way the menu lands on top of the
  // game. Nothing outside the panels is text anybody wants to select, so the
  // menu is refused everywhere the panels are not.
  document.addEventListener("contextmenu", event => {
    const target = event.target;
    if (isTextEntry(target) || target?.closest?.(".cheat-panel, .log-view")) return;
    event.preventDefault();
  });

  // What is held, and which phone key it was sent as. The name is kept rather
  // than looked up again on the way out because the binding can move while the
  // key is down — the settings panel is open during the same run — and a
  // release has to name the key the press did.
  const keysDown = new Map();

  document.addEventListener("keydown", event => {
    if (isTextEntry(event.target) || event.ctrlKey || event.metaKey || event.altKey) return;
    // The pad being edited is the pad not being played, whichever way a key
    // arrives. What the keyboard sends is a different panel's setting and is
    // not what this editor moves, so nothing here is a way to change it.
    // A question on screen takes the keys the way it takes a controller's:
    // Space is OK by default, and taking it here sent OK to the game behind
    // the question instead of pressing the 취소 that holds the focus.
    if (keypadArranging || dialogOpen()) return;
    // Local controls use native Space/Enter activation without a handset press.
    if (localControl(event.target?.closest?.("button[data-key]")?.dataset.key) &&
        (event.code === "Space" || event.code === "Enter")) return;
    // A key arriving at all is the proof that there is a keyboard, which is
    // what puts the key settings in the panel.
    noticeKeyboard();
    if (pendingCapture) {
      // The panel is waiting for this press, so the game does not get it.
      event.preventDefault();
      pendingCapture(event.code);
      return;
    }
    const focused = event.target?.closest?.("#keypad-grid button[data-key]");
    const activateFocused = focused && !focused.disabled && !localControl(focused.dataset.key) &&
      (event.code === "Space" || event.code === "Enter");
    const name = activateFocused ? focused.dataset.key : keyboardMap[event.code];
    if (!name) return;
    event.preventDefault();
    // A keydown the operating system repeated is not a second press, and it
    // is not the handset's repeat either: that cadence is the user's keyboard
    // setting rather than a phone's "600:250". The key is already down as far
    // as the game is concerned, and the server makes the handset's repeat for
    // the platforms that have the event — so this one goes nowhere.
    if (event.repeat) return;
    keysDown.set(event.code, name);
    holds.latch(`keyboard:${event.code}`, name);
  });
  // A release answers what is held rather than what is bound: a modifier
  // pressed between the two, or a rebinding, would otherwise lose the keyup and
  // leave the key down in the game for the rest of the run.
  document.addEventListener("keyup", event => {
    const name = keysDown.get(event.code);
    if (name === undefined) return;
    event.preventDefault();
    keysDown.delete(event.code);
    holds.lift(`keyboard:${event.code}`);
  });

  // A game controller is a third hand on the same keys: its buttons latch the
  // way keyboard keys do and its sticks slide the way a finger does, through
  // the same holds, so a key held two ways is one press. The browser does not
  // send a controller's presses as events — it answers what the controller
  // looks like now — so it is read once a frame while one is connected, and
  // not at all otherwise. gamepad.js holds what counts as a press.
  const shown = id => document.getElementById(id)?.classList.contains("visible") === true;
  // The question on screen, if there is one: the page's own confirmation or
  // the text input a title asked for.
  const question = () => {
    if (shown("confirm-dialog")) return document.getElementById("confirm-dialog");
    const text = document.getElementById("text-input-dialog");
    return text?.open ? text : null;
  };
  // A dialog takes every control. A panel drawn over the game — the settings
  // or the cheats on a narrow screen — takes the game's keys and leaves the
  // controller the button that closes it.
  const dialogOpen = () => question() !== null;
  const overGame = id => !panelsDocked() && shown(id);
  // The controller answers the question the dialog takes it for: its
  // directions move between the answers, the control bound to OK presses the
  // one in focus, and the one bound to CLR presses the first, which is always
  // the safe one. Without this a controller could neither go through nor back
  // out of a question, and the player had to reach for the screen.
  //
  // The directions stop at either end rather than go round. The safe answer
  // is first and has the focus, so LEFT or UP — the way to it — went round to
  // the last answer, the one that goes through, and the next press of A
  // restarted the game, deleted it or imported over its saves.
  const answerQuestion = name => {
    const dialog = question();
    const answers = [...(dialog?.querySelectorAll(".confirm-actions button") ?? [])]
      .filter(button => !button.disabled && !button.hidden);
    if (!answers.length) return;
    const at = answers.indexOf(document.activeElement);
    // The focus a controller moves is shown, which a browser does not do for
    // a focus a script moved after a click; see .confirm-actions in style.css.
    const focus = button => {
      dialog.dataset.pad = "";
      button.focus();
    };
    const press = button => {
      delete dialog.dataset.pad;
      button.click();
    };
    if (name === "LEFT" || name === "UP") focus(answers[Math.max(at - 1, 0)]);
    else if (name === "RIGHT" || name === "DOWN") focus(answers[at >= 0 ? Math.min(at + 1, answers.length - 1) : 0]);
    else if (name === "OK" && at >= 0) press(answers[at]);
    else if (name === "OK") focus(answers[0]);
    else if (name === "CLR") press(answers[0]);
  };
  // The mark goes with a pointer or a key inside the dialog, and with the
  // question itself: Escape and the backdrop answer it from outside the
  // dialog, and a mark left behind showed the next question's focus as one
  // the controller had moved.
  for (const id of ["confirm-dialog", "text-input-dialog"]) {
    const dialog = document.getElementById(id);
    const unmark = () => { if (dialog) delete dialog.dataset.pad; };
    dialog?.addEventListener("pointerdown", unmark);
    dialog?.addEventListener("keydown", unmark, true);
    if (dialog && typeof MutationObserver === "function") {
      new MutationObserver(unmark).observe(dialog, { attributes: true, attributeFilter: ["class", "open"] });
    }
  }
  const pads = createPadInput({
    latch: holds.latch,
    lift: holds.lift,
    moveTo: holds.moveTo,
    act: padAction,
    bindingsFor: padTable,
    game: () => !keypadArranging && !dialogOpen() && !overGame("settings-panel") && !overGame("cheat-panel"),
    allows: name => !keypadArranging && !dialogOpen() && !overGame("cheat-panel") &&
      (name === SETTINGS || !overGame("settings-panel")),
    asking: () => !keypadArranging && question() !== null,
    answer: answerQuestion,
    activity: info => showPadActivity(info),
  });
  let reading = false;
  const readPads = () => {
    reading = false;
    if (pads.poll(gamepads()) > 0 && !document.hidden) watchPads();
  };
  const watchPads = () => {
    if (reading) return;
    reading = true;
    requestAnimationFrame(readPads);
  };
  // A controller is announced the first time one of its buttons is pressed on
  // this page rather than when it is plugged in: browsers keep controllers out
  // of sight until then, so that a page cannot list a visitor's hardware.
  window.addEventListener("gamepadconnected", () => {
    noticePad();
    vibrationSetting.refresh();
    watchPads();
  });
  window.addEventListener("gamepaddisconnected", () => {
    vibrationSetting.refresh();
    watchPads();
  });
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) watchPads();
  });
  watchPads();

  // A window that loses focus stops being told about keyup, so a key held
  // across the switch would stay down in the game and lit on the keypad for
  // the rest of the run. Letting go on the way out is what actually happened.
  // A controller's button still held when input comes back stays dead until
  // it is let go, the way a repeated keydown is ignored.
  releaseInput = () => {
    rapidFire.reset();
    holds.clear();
    touch.cancel();
    keysDown.clear();
    pads.reset();
  };
  window.addEventListener("blur", releaseInput);
};

// The receiver has already composed every update into this borrowed canvas.
// Display draws may coalesce without dropping updates needed by later ones;
// what each changed is joined so the magnifier redoes all of it.
const magnifier = new Magnifier();
let pendingPicture = null;
let pendingScale = 1;
let pendingDirty = null;
let drawScheduled = false;
// A picture held back to meet late sound is a copy, shown on the animation
// frame it falls due, so it goes to the magnifier directly (av-sync.js).
const heldPictures = new DelayedPictures({
  show: (picture, { scale, dirty }) => magnifier.present(canvasContext, picture, scale, dirty),
});
const drawFrame = (picture, { scale = 1, dirty = null } = {}) => {
  if (heldPictures.delay > 0) {
    heldPictures.push(picture, { scale, dirty });
    return;
  }
  pendingDirty = pendingPicture ? unionRect(pendingDirty, dirty) : dirty;
  pendingPicture = picture;
  pendingScale = scale;
  if (drawScheduled) return;
  drawScheduled = true;
  requestAnimationFrame(() => {
    drawScheduled = false;
    const frame = pendingPicture, dirty = pendingDirty;
    pendingPicture = null;
    pendingDirty = null;
    if (!frame) return;
    // The picture arrives at the game's own size with the scale the server
    // named, and the magnification filter runs here. The canvas follows the
    // magnified size; its CSS size is unchanged, so the picture stays the same
    // size on screen and gains detail.
    magnifier.present(canvasContext, frame, pendingScale, dirty);
  });
};

// The transport decodes messages; session-link owns reconnection and control.
const openSession = async handlers => {
  if (accountGate && !await accountGate.check()) throw new Error(phrase("account.login-required"));
  if (!sessionAvailable()) throw new Error("session transport unavailable");
  const playing = () => signedIn() && ["playing", "starting"].includes(sessionLink?.state());
  const opening = new GameSession({
    ...handlers,
    onFrame: (picture, presentation) => { if (playing()) drawFrame(picture, presentation); },
    onAudio: events => { if (playing()) return playAudioEvents(pageAudio, events); },
    onVibrate: request => { if (playing()) vibration.request(request); },
    onReset: () => {
      releaseInput();
      textInputDialog.close();
      pendingPicture = null;
      pendingDirty = null;
      heldPictures.reset();
      magnifier.reset();
      canvasContext.clearRect(0, 0, canvas.width, canvas.height);
      resetCheatPanel();
    },
    onError: message => { recordEvent(`session error: ${message}`); setStatus(message); },
    onStats: stats => recordSessionStats(stats),
  });
  await opening.open();
  return opening;
};

const setLaunchDisabled = disabled => {
  document.getElementById("game-start").disabled = disabled;
  document.getElementById("game-quick-start").disabled = disabled;
};

const sessionStateChanged = state => {
  checkpointControls?.refresh();
  recordEvent(`session state: ${state}`);
  if (state !== "playing") textInputDialog.close();
  document.getElementById("text-input-toggle")?.classList.toggle("hidden", state !== "playing");
  if (state !== "playing" && state !== "starting") {
    showCheckpointPreview("");
    releaseInput();
    gameRunning = false;
    vibration.stop();
    pageAudio?.stopAll();
    pendingPicture = null;
    heldPictures.reset();
    pendingDirty = null;
    magnifier.reset();
    refreshScreenSetting();
  }
  const returning = document.getElementById("session-return");
  returning?.classList.toggle("hidden", state !== "occupied");
  if (returning) returning.inert = state !== "occupied";
  document.getElementById("restart")?.classList.toggle("hidden", state !== "playing");
  if (state === "ready") {
    document.getElementById("prestart")?.classList.remove("hidden");
    document.getElementById("prestart").inert = false;
    // A modal settings panel would sit over the picker, so a narrow window
    // closes it. The rail of a wide one holds it open, as initSettings does on
    // load; closing it here hid the rail on every fresh visit.
    document.getElementById("settings-panel")?.classList.toggle("visible", panelsDocked());
    document.getElementById("cheat-panel")?.classList.remove("visible");
    resetCheatPanel();
    setStatus("");
    void initGameSelect();
  } else {
    setLaunchDisabled(true);
    if (state === "occupied" || state === "playing") hideGameSelect();
    if (state === "occupied") setStatus("");
    if (state === "connecting") setStatus(phrase("status.connecting"));
    if (state === "offline") setStatus(phrase("status.offline"));
  }
};

const initResumeOnReturn = () => {
  const wake = async (takeover = false) => {
    if (accountGate && !await accountGate.check()) return;
    await sessionLink.wake(takeover);
  };
  document.getElementById("session-choose")?.addEventListener("click", () => {
    if (!shared || sessionLink.state() !== "occupied") return;
    document.getElementById("session-return").classList.add("hidden");
    document.getElementById("session-return").inert = true;
    const picker = document.getElementById("prestart");
    picker.classList.remove("hidden");
    picker.inert = false;
    void initGameSelect();
  });
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) { releaseInput(); void sessionLink.suspend(); }
    else { pageAudio?.foreground(); void wake(); }
  });
  window.addEventListener("online", () => { void wake(); });
  window.addEventListener("pageshow", () => { pageAudio?.foreground(); void wake(); });
  window.addEventListener("pagehide", () => { releaseInput(); sessionLink.leave(); });
  document.getElementById("session-takeover")?.addEventListener("click", () => {
    pageAudio?.activate();
    void wake(true);
  });
};

// The server's own numbers, which are the only ones there are: the page is not
// emulating, so it cannot measure what emulation costs. They go to the log
// rather than to a variable, because the log is what a report reads back.
const recordSessionStats = stats => {
  if (!stats) return;
  pageAudio?.reportTiming();
  // The speed and the tick rate are what make the rest readable. A frame rate
  // below the game's own says nothing on its own — titles differ in how many
  // ticks they take per picture — and the tick cost only says whether the
  // server ran out of time once the rate says how many of them there were.
  const speed = stats.speed > 0 ? `, speed ${stats.speed.toFixed(2)}x` : "";
  const shed = stats.shed > 0 ? `, shed ${stats.shed}` : "";
  // What the connection carried, pictures, sound and text together: the
  // number a metered link is charged by, less the transport's own headers.
  const traffic = stats.bytes_per_second !== undefined ? `, net ${(stats.bytes_per_second / 1024).toFixed(1)}KB/s` : "";
  recordEvent(`session ${stats.fps.toFixed(1)}fps, tick ${stats.tick_ms.toFixed(1)}ms` +
    ` x${(stats.tick_rate ?? 0).toFixed(1)}/s${speed}, ` +
    `frame ${stats.frame_bytes}B${traffic}, dropped ${stats.skipped}${shed}`);
};

// startServerGame runs a game on the server and draws what comes back. The
// archive never reaches the page — it is already on the machine that will run
// it, which is also why there is nothing to upload and nothing to preload:
// saves are read and written on the same side as the emulator.
const startServerGame = async (path, scale, quickLoad) => {
  pageAudio?.activate();
  await sessionLink.start(path, scale, screenChoice.screen(path), quickLoad);
};

// A session is running from here on: reveal the panels that only mean
// something against a live game and say which platform answered.
const sessionStarted = info => {
  releaseInput();
  gameRunning = true;
  // Retire picker requests even if this session ends before their reply.
  ++listRequest;
  currentPlatform = info.platform ?? "";
  currentGameLabel = info.name ?? "";
  currentGamePath = info.game || lastGame() || "";
  currentArchiveID = info.archive_id ?? "";
  // A previous controller may have edited this same game's settings.
  selectGameSettings(currentGamePath, true);
  if (info.game) rememberGame(info.game);
  if (info.restored) rememberSpeed(currentGamePath, info.speed);
  else applySpeed(storedSpeed(info.game || lastGame()));
  checkpointControls?.started(info);
  showCheckpointPreview(info.has_checkpoint ? currentGamePath : "", currentArchiveID);
  pageAudio?.activate();
  hideGameSelect();
  canWatchWrites = info.can_watch === true;
  canTouch = info.can_touch === true;
  guestScreen = { width: Number(info.width) || 0, height: Number(info.height) || 0 };
  // The server's answer rather than anything the menu said: this runs again on
  // a return and after a quick load, by which time the menu may say something
  // the running game was not started with.
  const automatic = { width: Number(info.auto_width) || 0, height: Number(info.auto_height) || 0 };
  if (currentGamePath && automatic.width > 0 && automatic.height > 0) {
    automaticScreens.set(currentGamePath, automatic);
  }
  refreshScreenSetting();
  recordEvent(`${currentPlatform} session started: ${info.main_class || info.name || ""}`);
  recordEvent(`authentication: ${info.authentication ?? "off"}`);
  setStatus("");
  initCheat();
};

// startChosenGame is what 실행 does: start a game on the server and, if that
// fails, put the picker back so another try is one press away. The screen
// menu's restart comes through here too, so its start has the same wait and
// the same errors as one a player makes.
const startChosenGame = async (path, quickLoad = false) => {
  const select = document.getElementById("game-select");
  const startButton = document.getElementById(quickLoad ? "game-quick-start" : "game-start");
  if (!path || !canChooseGame()) return;
  const generation = accountGeneration;
  select.disabled = true;
  setLaunchDisabled(true);
  startButton.textContent = phrase("picker.starting");

  try {
    if (!quickLoad) rememberGame(path);
    // A restart whose list did not come back has no option to read the name
    // from, and the name the running game had is still the right one.
    const option = [...select.options].find(candidate => candidate.value === path);
    if (option && !quickLoad) currentGameLabel = option.textContent ?? "";
    recordEvent(`starting ${path} on the server`);
    setStatus(phrase("start.status"));
    await startServerGame(path, Number(localStore.getItem(FRAME_SCALE_KEY) ?? "1"), quickLoad);
  } catch (error) {
    if (generation !== accountGeneration || !signedIn()) return;
    reportEndingOrError(error);
    select.disabled = false;
    setLaunchDisabled(!canChooseGame() || !select.value);
  } finally {
    startButton.textContent = quickLoad ? phrase("picker.quick-start") : phrase("picker.start");
  }
};

const initGameSelect = async () => {
  const select = document.getElementById("game-select");
  const startButton = document.getElementById("game-start");
  // A restart the screen menu asked for is this rebuild's to carry out: it is
  // not left for a later one, and it does not wait on the list either — the
  // server knows the game by its path, so a list that failed to load or a
  // last-game record that could not be saved is no reason to stop a game and
  // then not start it.
  const restarting = restartAfterStop;
  restartAfterStop = "";

  // A game added from the page has to appear in the list without a reload, so
  // this runs again after an upload. The wiring below is bound once: a second
  // listener would start the game twice.
  if (!startButton.dataset.bound) {
    startButton.dataset.bound = "yes";
    initAddGame({
      document,
      onStatus: setStatus,
      onAdded: () => initGameSelect(),
    });
    // Only the games this page added can be deleted from it, and which those
    // are is the listing's answer — so the button follows the selection, and
    // the reload after a removal is what turns it off again.
    initRemoveGame({
      document,
      chosenGame,
      onStatus: setStatus,
      onRemoved: () => initGameSelect(),
    });
    select.addEventListener("change", () => {
      syncRemoveButton(document);
      if (!gameRunning) showCheckpointPreview(select.value);
    });
    // The picker is what says which game the save buttons of 백업 act on, so
    // chosenGame is handed over rather than read once: a player changes the
    // selection between pressing them.
    initSaveBackup({
      document,
      chosenGame,
      onStatus: setStatus,
    });
    initSettingsFile({ document, onStatus: setStatus });
    // A tap on the picker opens the folders rather than the select's own
    // list of every archive; choosing a game sets the select and fires its
    // change event, so everything bound above follows it unchanged.
    initGameBrowser({ document });
    initBackupFold();
  }

  await listGames(select, startButton, restarting);
  // The picker is back on that game where the list has it, so the start is
  // the one a player would make by pressing 실행 now.
  if (restarting) void startChosenGame(restarting);
};

// listGames fills the picker from the server's list and selects the game a
// restart is about, or else the last one played. A list that cannot be read
// is reported here and leaves the picker saying so.
let listRequest = 0;
const listGames = async (select, startButton, restarting) => {
  // Uploads and removals can finish after the player starts another game.
  // Returning to the picker always requests a fresh list.
  if (gameRunning) return;
  const request = ++listRequest;
  showCheckpointPreview("");
  const generation = accountGeneration;
  const stale = () => request !== listRequest || generation !== accountGeneration || !signedIn();
  try {
    // Always asked for, never trusted from a cache: an unchanged list costs a
    // revalidation and an added game shows at once.
    const response = await reach(fetch, "games.json", { cache: shared ? "no-store" : "no-cache" });
    if (stale()) return;
    if (shared && response.status === 401) { await accountGate.check(); return; }
    if (!response.ok) throw new Error(phrase("picker.list-failed", { status: response.status }));
    const games = await response.json();
    if (stale()) return;
    // Use the path selected while this request was in flight. A reconnect
    // can refresh an already visible picker, including its search results.
    const previous = restarting || select.value || lastGame();
    setLaunchDisabled(true);
    select.replaceChildren();

    for (const label of [...new Set(games.map(groupLabel))]) {
      const optionGroup = document.createElement("optgroup");
      optionGroup.label = label;
      for (const game of games.filter(candidate => groupLabel(candidate) === label)) {
        const option = document.createElement("option");
        option.value = game.path;
        option.textContent = game.name;
        if (game.added) option.dataset.added = "yes";
        optionGroup.appendChild(option);
      }
      select.appendChild(optionGroup);
    }

    if (games.length === 0) {
      select.add(new Option(phrase("picker.empty"), ""));
      selectGameSettings("");
      syncRemoveButton(document);
      return;
    }

    if (previous && [...select.options].some(option => option.value === previous)) {
      select.value = previous;
    }
    // Setting the value fires no change event, and the speed and screen menus
    // follow that event: without it they kept showing the game selected before
    // the rebuild while a start would use the one selected now.
    select.dispatchEvent(new Event("change"));

    select.disabled = false;
    setLaunchDisabled(!canChooseGame());
    startButton.textContent = phrase("picker.start");
    syncRemoveButton(document);
    checkpointControls?.refresh();
    if (!startButton.dataset.started) {
      startButton.dataset.started = "yes";
      startButton.addEventListener("click", () => startChosenGame(select.value));
      document.getElementById("game-quick-start").addEventListener("click", () => startChosenGame(select.value, true));
    }
  } catch (error) {
    if (stale()) return;
    setLaunchDisabled(true);
    reportError(error);
    select.replaceChildren(new Option(phrase("picker.unavailable"), ""));
    selectGameSettings("");
    syncRemoveButton(document);
  }
};

const initRestart = () => {
  document.getElementById("restart")?.addEventListener("click", async () => {
    // The page's own question rather than the browser's, for the reason in
    // confirm.js: in the app's WebView a JavaScript confirm can answer "no"
    // with nothing on screen, which is a button that does nothing.
    const restart = await askToConfirm({
      document,
      message: phrase("restart.question"),
      confirmLabel: phrase("restart.confirm"),
    });
    if (!restart) return;
    try { await sessionLink.stop(); } catch (error) { reportError(error); }
  });
};

// Input and the editor share this guard; editing never reaches the guest.
let keypadArranging = false;
let relistKeypadButtons = () => {};
const initKeypad = () => initKeypadEditor({
  document, storage: controlSettings, releaseInput: () => releaseInput(),
  // The editor arranges the keypad, so it brings the keypad back.
  onEditing: on => { keypadArranging = on; if (on) fullscreen.set(false); },
  changed: () => { relistKeypadButtons(); drawRapidFire(); checkpointControls?.refresh(); },
});

// initDebugLog reveals the report button when there is a report to take, which
// is when a debug server answered: the reports are a developer's tool and a
// release has no use for one, so the button is taken out of the panel rather
// than left there to press. The server is the side with the numbers and writes
// its own half, instead of shipping one to the page to post back.
const initDebugLog = debugBuild => {
  const button = document.getElementById("debug-log");
  if (!button) return;
  if (!debugBuild) {
    button.remove();
    return;
  }
  button.classList.remove("hidden");
  button.addEventListener("click", async () => {
    button.disabled = true;
    const previous = button.textContent;
    button.textContent = phrase("debug-log.saving");
    try {
      // Two halves, saved together: the server knows what the guest did, and
      // only the page knows what became of the frames and the socket.
      const answer = await session.report(currentGameLabel);
      pageAudio?.reportTiming();
      const pageLog = await saveReport(currentGameLabel).catch(() => null);
      setStatus(pageLog
        ? phrase("debug-log.saved-both", { report: answer.message, page: pageLog })
        : phrase("debug-log.saved", { report: answer.message }));
    } catch (error) {
      reportError(error);
    } finally {
      button.disabled = false;
      button.textContent = previous;
    }
  });
};

// initLogView shows the page log in the left rail. The lines are the same ones
// a saved report carries, so what is on screen during a run and what is read
// back afterwards cannot disagree. It is a debug build's rail: a release drops
// the whole column, and the stylesheet then centres the page on what is left.
const LOG_VIEW_LINES = 400;

const initLogView = debugBuild => {
  const view = document.getElementById("log-view");
  if (!view) return;
  if (!debugBuild) {
    document.querySelector(".rail-left")?.remove();
    return;
  }
  document.body.classList.add("debug-build");

  // Every line starts with a full ISO stamp. The date is the same all run, so
  // the rail keeps the clock and drops the rest.
  const shorten = line => line.replace(/^\d{4}-\d{2}-\d{2}T(\d{2}:\d{2}:\d{2})\.\d+Z /, "$1 ");

  let pinned = true;
  view.addEventListener("scroll", () => {
    pinned = view.scrollHeight - view.scrollTop - view.clientHeight < 24;
  });

  subscribeLog(line => {
    if (line === null) {
      view.replaceChildren();
      pinned = true;
      return;
    }
    const row = document.createElement("div");
    row.className = "log-line";
    row.textContent = shorten(line);
    view.appendChild(row);
    while (view.childElementCount > LOG_VIEW_LINES) view.firstElementChild.remove();
    // Following the tail is the useful default, but a user who has scrolled up
    // to read something is not dragged back down.
    if (pinned) view.scrollTop = view.scrollHeight;
  });

  document.getElementById("log-clear")?.addEventListener("click", () => {
    pageAudio?.clearTiming();
    clearLog();
  });
};

// 백업 is the last thing on the first screen and opens downwards, so on a
// short screen what it opened can be under the edge; the screen scrolls just
// far enough to show it.
const initBackupFold = () => {
  const fold = document.getElementById("backup");
  fold?.addEventListener("toggle", () => {
    if (fold.open) fold.scrollIntoView({ block: "nearest", behavior: "smooth" });
  });
};

// Tapping the dimmed page behind a modal closes it, the same gesture that
// closes the settings panel. The status popup is the one thing that can be on
// top of a panel, so it goes first and alone: a tap meant to put an error away
// must not also shut the panel that was open behind it.
const initModalBackdrop = () => {
  document.getElementById("modal-backdrop")?.addEventListener("click", () => {
    // A question that is waiting for an answer owns this tap: the dialog's own
    // listener reads it as "no", and closing a panel behind it as well would
    // be a second thing happening to a tap that meant one.
    if (document.getElementById("confirm-dialog")?.classList.contains("visible")) return;
    if (statusVisible()) {
      setStatus("");
      return;
    }
    document.getElementById("settings-panel")?.classList.remove("visible");
    document.getElementById("cheat-panel")?.classList.remove("visible");
  });
};

const initSettings = () => {
  const panel = document.getElementById("settings-panel");
  // The key that opens the panel is a keypad cell, so it is found by its key
  // wherever the person put it rather than by an id.
  const isSettingsKey = target =>
    target instanceof Element && target.closest(`button[data-key="${SETTINGS}"]`) !== null;

  document.getElementById("settings-close")?.addEventListener("click", () =>
    panel?.classList.remove("visible"));

  // Clicking away closes a modal, which is what the panel is on a narrow
  // screen. Docked in the rail it is part of the page, and closing it because
  // the user pressed a key on the keypad would be a surprise. So is dismissing
  // an error that landed on top of the panel and taking the panel with it,
  // which is why the status popup is not "away".
  document.addEventListener("click", event => {
    if (isSettingsKey(event.target)) {
      // While the pad is being edited, a press on the key picked its cell.
      toggleSettings();
      return;
    }
    if (panelsDocked()) return;
    if (statusMessage.contains(event.target)) return;
    if (!panel?.contains(event.target)) panel?.classList.remove("visible");
  });

  // The rail has room to hold the settings open, so it starts open there and
  // closes again on the way back to a narrow window, where an open panel would
  // be a modal nobody asked for.
  // 전체화면 has no rail at any width, so it counts as narrow here.
  const followLayout = wide => panel?.classList.toggle("visible", wide);
  followLayout(panelsDocked());
  dockedPanels.addEventListener("change", () => {
    followLayout(panelsDocked());
    if (!panelsDocked()) document.getElementById("cheat-panel")?.classList.remove("visible");
  });

  // The way into 전체화면 that is always there, and in it the way out that a
  // controller's settings button reaches. Its own corner button is the other.
  const fullscreenToggle = document.getElementById("fullscreen-toggle");
  if (fullscreenToggle) {
    fullscreenToggle.textContent = phrase(fullscreen.on ? "fullscreen.leave" : "fullscreen.enter");
    fullscreenToggle.setAttribute("aria-pressed", String(fullscreen.on));
    fullscreenToggle.addEventListener("click", toggleFullscreen);
  }
  document.getElementById("fullscreen-exit")?.addEventListener("click", () => fullscreen.set(false));
  // The picture moves with the window, so the button follows it; a page that
  // came back already in 전체화면 places it once the layout has settled.
  window.addEventListener("resize", placeFullscreenExit);
  const wrapper = document.querySelector(".canvas-wrapper");
  if (wrapper && window.ResizeObserver) new ResizeObserver(placeFullscreenExit).observe(wrapper);
  requestAnimationFrame(placeFullscreenExit);
  // A keypad cell carrying it can only turn it on: the keypad is what goes.
  document.addEventListener("click", event => {
    if (event.target?.closest?.(`button[data-key="${FULLSCREEN}"]`)) toggleFullscreen();
  });
  // Escape leaves it, the way it leaves a video player's, unless something
  // open on top of the game is what the key is for.
  document.addEventListener("keydown", event => {
    if (event.code !== "Escape" || !fullscreen.on || keypadArranging) return;
    const open = id => document.getElementById(id)?.classList.contains("visible");
    if (open("settings-panel") || open("cheat-panel") || open("confirm-dialog") || statusVisible()) return;
    if (document.getElementById("text-input-dialog")?.open) return;
    fullscreen.set(false);
  });

  // Picture against sound: one setting, held for this browser, since what it
  // makes up for is the browser's output — a headset, a display — rather
  // than any game. The slider shows no figure: the player moves it until
  // the two agree. The delay changes when it is let go, because a sound
  // delay rebuilds the sound that is playing.
  const avSync = document.getElementById("av-sync");
  const applyAVSync = value => {
    heldPictures.setDelay(pictureDelay(value));
    pageAudio?.setExtraDelay(soundDelay(value));
  };
  if (avSync) {
    avSync.min = String(AV_SYNC_MIN);
    avSync.max = String(AV_SYNC_MAX);
    avSync.step = String(AV_SYNC_STEP);
    avSync.value = String(storedAVSync(localStore));
    avSync.addEventListener("change", () => {
      rememberAVSync(avSync.value, localStore);
      applyAVSync(Number(avSync.value));
    });
  }
  applyAVSync(storedAVSync(localStore));

  // The magnification filter costs real time per presented frame, so the
  // choice is the user's and it is remembered.
  const scale = document.getElementById("frame-scale");
  const applyScale = value => {
    // The server still decides the scale — a MIDlet's surface is never
    // magnified — and names it with each complete picture; the filter itself
    // runs in this page (magnify.js), because sending magnified pictures cost
    // several times the traffic. The panel is wired before the socket is open,
    // so an early change is stored and carried into the session by the scale
    // that start sends.
    session?.setScale(Number(value));
    localStore.setItem(FRAME_SCALE_KEY, String(value));
  };
  if (scale) {
    scale.value = localStore.getItem(FRAME_SCALE_KEY) ?? "1";
    scale.addEventListener("change", () => applyScale(scale.value));
  }

  // Speed is a multiple of the game's own pace, so unlike the screen it does
  // apply to a running session — there is nothing to restart for. It is stored
  // per game and the menu follows whichever game the setting is about: the one
  // the list is showing before a game starts, the running one afterwards.
  // The panel is wired before the socket is open, so the stored choice is only
  // shown here; applyStoredSpeed pushes it down once there is something to
  // push it to.
  const speed = document.getElementById("game-speed");
  if (speed) {
    const showStoredSpeed = () => {
      speed.value = String(storedSpeed(chosenGame()));
    };
    showStoredSpeed();
    document.getElementById("game-select")?.addEventListener("change", showStoredSpeed);
    speed.addEventListener("change", () => {
      applySpeed(speed.value);
      rememberSpeed(chosenGame(), speed.value);
    });
  }

  // The screen belongs to the game rather than to the page, so the menu shows
  // what the game about to start is set to and changing it is a decision about
  // that game. It cannot apply to a running one — a MIDlet reads its screen
  // once, at startup — so the panel says restart, and offers one, rather than
  // pretending.
  const screen = document.getElementById("screen-size");
  const screenNote = document.getElementById("screen-note");
  const screenRestart = document.getElementById("screen-restart");
  if (screen) {
    const automatic = [...screen.options].find(option => option.value === AUTO_SCREEN);
    const showStored = () => {
      const path = chosenGame();
      const choice = screenChoice.choice(path);
      screen.value = choice;
      // The size is written without spaces because the menu is as narrow as
      // the other settings and the label has to fit in it.
      const took = automaticScreens.get(path);
      if (automatic) {
        automatic.textContent = took
          ? phrase("settings.screen.auto-size", { size: `${took.width}×${took.height}` })
          : phrase("settings.screen.auto");
      }
      // The note and the restart are about the running game: a choice made
      // for a game that is not running is simply what it starts on. What they
      // compare is screens, the one the choice would start on against the one
      // the game is on, so picking the size 자동 already took — or 자동 for a
      // game started on its size — offers no restart that changes nothing.
      // A screen the page cannot know yet offers none either.
      const wanted = choice === AUTO_SCREEN ? took : sizeOf(choice);
      const pending = Boolean(wanted) && gameRunning && path === currentGamePath &&
        (wanted.width !== guestScreen.width || wanted.height !== guestScreen.height);
      if (screenNote) {
        screenNote.textContent = pending ? phrase("settings.screen.restart") : "";
        screenNote.classList.toggle("hidden", !pending);
      }
      screenRestart?.classList.toggle("hidden", !pending);
    };
    refreshScreenSetting = showStored;
    showStored();
    // The list is what says which game the setting is about, so the menu
    // follows it: picking another game shows that game's screen.
    document.getElementById("game-select")?.addEventListener("change", showStored);
    screen.addEventListener("change", () => {
      const path = chosenGame();
      if (!path) return;
      screenChoice.remember(path, screen.value);
      showStored();
    });
    // The same question the panel's restart asks, because it is the same
    // loss: whatever the game has not saved. The game is then started again
    // from the picker once the stop has brought it back; see initGameSelect.
    screenRestart?.addEventListener("click", async () => {
      const restart = await askToConfirm({
        document,
        message: phrase("restart.question"),
        confirmLabel: phrase("restart.confirm"),
      });
      if (!restart || !gameRunning) return;
      restartAfterStop = currentGamePath;
      try {
        await sessionLink.stop();
      } catch (error) {
        restartAfterStop = "";
        reportError(error);
        return;
      }
      // A stop that ended with another page holding the game brings no picker
      // back, and a restart left pending would fire on some later return.
      if (sessionLink.state() !== "ready") restartAfterStop = "";
    });
  }
};

// Whether this browser has a keyboard, which is what decides whether the key
// settings appear at all: on a phone they would be a list of keys nobody can
// press, in the panel that has to stay short enough to use with a thumb.
//
// A media query is the wrong instrument for it. `(pointer: fine)` asks about a
// mouse — it misses a tablet with a keyboard case and answers yes to a desktop
// with a touchscreen and no keyboard at all. The only sound evidence is a key
// actually arriving, so that is what reveals the section, and it is remembered
// so that a later visit does not have to press one again. The media query is
// kept as the opening guess alone, which spares a desktop user the first press.
const KEYBOARD_SEEN_KEY = "wfeature:keyboardSeen";
const keyboardLikely = window.matchMedia("(hover: hover) and (pointer: fine)");

const keyboardSeen = () => localStore.getItem(KEYBOARD_SEEN_KEY) === "1";

let keyboardNoticed = false;
// Assigned by initKeyBindings; a page without the section still counts presses.
let revealKeyBindings = () => {};

const noticeKeyboard = () => {
  if (keyboardNoticed) return;
  keyboardNoticed = true;
  localStore.setItem(KEYBOARD_SEEN_KEY, "1");
  revealKeyBindings();
};

// initKeyBindings draws the key list and takes the presses that change it.
const initKeyBindings = () => {
  const section = document.getElementById("key-bindings");
  const list = document.getElementById("key-bindings-list");
  if (!section || !list) return;

  revealKeyBindings = () => section.classList.remove("hidden");
  if (keyboardSeen() || keyboardLikely.matches) revealKeyBindings();

  // The phone key whose row is waiting for a press, empty when none is.
  let capturing = "";

  const stopCapture = () => {
    capturing = "";
    pendingCapture = null;
    render();
  };

  const apply = next => {
    keyBindings = next;
    keyboardMap = codeLookup(keyBindings);
    controlSettings.setItem(KEY_BINDINGS_KEY, JSON.stringify(keyBindings));
    render();
  };

  const startCapture = name => {
    capturing = name;
    pendingCapture = code => {
      if (code === "Escape") {
        stopCapture();
        return;
      }
      if (!bindable(code)) {
        // Still waiting: refusing a key the browser needs is not a reason to
        // make the user open the row again.
        setStatus(phrase("keyboard.reserved"));
        return;
      }
      // Asked before the assignment, which is what empties the row.
      const loser = heldBy(keyBindings, code, name);
      capturing = "";
      pendingCapture = null;
      apply(assign(keyBindings, name, code));
      if (loser) {
        setStatus(phrase("keyboard.moved", { code: codeLabel(code), from: keyLabel(loser) }));
      }
    };
    render();
  };

  // Nineteen rows are rebuilt rather than patched: there is nothing on them to
  // lose — no text being typed, no scroll of their own — and one path that
  // draws every state is one path to be wrong in.
  const render = () => {
    list.replaceChildren(
      ...keyOrder.map(name => {
        const row = document.createElement("div");
        row.className = "key-binding";

        const label = document.createElement("span");
        label.className = "key-binding-key";
        label.textContent = keyLabel(name);

        const bound = keyBindings[name];
        const code = document.createElement("button");
        code.className = "key-binding-code";
        code.classList.toggle("capturing", capturing === name);
        code.classList.toggle("unbound", !bound && capturing !== name);
        code.textContent = capturing === name ? phrase("keyboard.press") : codeLabel(bound) || phrase("keyboard.none");
        code.addEventListener("click", () => (capturing === name ? stopCapture() : startCapture(name)));

        const drop = document.createElement("button");
        drop.className = "key-binding-clear";
        drop.textContent = "✕";
        drop.setAttribute("aria-label", phrase("keyboard.clear", { key: keyLabel(name) }));
        drop.disabled = !bound;
        drop.addEventListener("click", () => {
          if (capturing === name) stopCapture();
          apply(clearBinding(keyBindings, name));
        });

        row.append(label, code, drop);
        return row;
      }),
    );
  };

  document.getElementById("key-bindings-reset")?.addEventListener("click", () => {
    capturing = "";
    pendingCapture = null;
    apply(loadBindings(null));
  });

  // A row left waiting swallows the next key the game was meant to get, so
  // anything that says the user has moved on disarms it: folding the section
  // away, and touching anything outside it — the keypad, the canvas, the button
  // that closes the panel.
  section.addEventListener("toggle", () => {
    if (!section.open && capturing) stopCapture();
  });
  document.addEventListener("pointerdown", event => {
    if (capturing && !section.contains(event.target)) stopCapture();
  });

  render();
  return stopCapture;
};

// Whether a game controller has ever been used on this page, which is what
// puts its settings in the panel — the same evidence the keyboard's need, for
// the same reason: on a phone with no controller the rows would be a list of
// buttons nobody has. It is remembered, so a later visit can set a controller
// up before pressing anything on it.
const PAD_SEEN_KEY = "wfeature:padSeen";

// Assigned by initPadBindings; a page without the section still reads pads.
let revealPadBindings = () => {};

const noticePad = () => {
  localStore.setItem(PAD_SEEN_KEY, "1");
  revealPadBindings();
};

// initPadBindings draws a controller's controls and what each one sends.
// Unlike the keyboard's list, a row per phone key waiting for a press, this is
// a row per control with its choice beside it: a controller has a fixed set of
// controls, several may send the same key, and a row lights while its control
// is held — which is how a person finds out which row is under their thumb.
const initPadBindings = () => {
  const section = document.getElementById("pad-bindings");
  const list = document.getElementById("pad-bindings-list");
  const status = document.getElementById("pad-bindings-status");
  if (!section || !list) return;

  revealPadBindings = () => section.classList.remove("hidden");
  if (localStore.getItem(PAD_SEEN_KEY) === "1") revealPadBindings();

  // The controller the rows are about: the one last pressed, since that is the
  // one in the hand of whoever is reading. Before any is, the rows are the
  // standard layout's, which nearly every controller is read as.
  let shown = null;
  let lit = new Set();
  const rows = new Map();

  const raw = () => shown !== null && !shown.standard;
  const table = () => (raw() ? rawPadBindings[shown.id] ?? {} : padBindings);

  const store = () => {
    if (raw()) controlSettings.setItem(RAW_PAD_BINDINGS_KEY, JSON.stringify(rawPadBindings));
    else controlSettings.setItem(PAD_BINDINGS_KEY, JSON.stringify(padBindings));
  };

  const choose = (input, name) => {
    if (raw()) rawPadBindings = storeRawTable(rawPadBindings, shown.id, assignPad(table(), input, name));
    else padBindings = assignPad(padBindings, input, name);
    store();
  };

  const group = (label, names) => {
    const options = document.createElement("optgroup");
    options.label = label;
    for (const name of names) options.append(new Option(targetLabel(name), name));
    return options;
  };

  const light = () => {
    for (const [input, row] of rows) row.classList.toggle("active", lit.has(input));
  };

  // The rows are rebuilt when the controller or the table changes and only
  // then: the light follows every press, and rebuilding a list under a thumb
  // that is opening one of its menus would close the menu.
  const render = () => {
    if (status) {
      status.textContent = shown === null
        ? phrase("pad.waiting")
        : phrase(shown.standard ? "pad.connected" : "pad.connected-raw", { id: shown.id });
    }
    const bound = table();
    const naming = shown ?? { standard: true, family: "xbox" };
    rows.clear();
    list.replaceChildren(...(raw() ? rawInputs(shown) : standardInputs).map(input => {
      const row = document.createElement("div");
      row.className = "key-binding pad-binding";
      row.dataset.input = input;
      const label = document.createElement("span");
      label.className = "key-binding-key";
      label.textContent = inputLabel(input, naming);
      const select = document.createElement("select");
      select.className = "pad-binding-target";
      select.dataset.input = input;
      select.setAttribute("aria-label", phrase("pad.target", { control: label.textContent }));
      select.append(new Option(targetLabel(""), ""), group(phrase("pad.group.phone"), keyOrder), group(phrase("pad.group.page"), padActions));
      select.value = bound[input] ?? "";
      select.addEventListener("change", () => choose(input, select.value));
      row.append(label, select);
      rows.set(input, row);
      return row;
    }));
    light();
  };

  showPadActivity = info => {
    if (info.gone) {
      if (shown?.index !== info.index) return;
      shown = null;
      lit = new Set();
      render();
      return;
    }
    const same = shown !== null && shown.index === info.index && shown.id === info.id &&
      shown.standard === info.standard;
    // The controller in the rows has turned out to have a hat switch, which
    // shows itself only once it is read: its axis becomes four rows.
    if ((same && info.reshaped) || (!same && (shown === null || info.rose))) {
      shown = info;
      lit = info.lit;
      render();
      return;
    }
    if (!same) return;
    lit = info.lit;
    light();
  };

  document.getElementById("pad-bindings-reset")?.addEventListener("click", () => {
    if (raw()) rawPadBindings = storeRawTable(rawPadBindings, shown.id, {});
    else padBindings = loadPadBindings(null);
    store();
    render();
  });

  render();
  return render;
};

let selectGameSettings = () => {};

const initGameSettings = refreshKeypad => {
  // The sliders trade the music against the sound effects. Their module
  // restores the browser's values before the lazy audio graph is created.
  const refreshVolume = initAudioSettings({ document, audio: pageAudio, storage: volumeSettings });
  const refreshKeyboard = initKeyBindings();
  const refreshPad = initPadBindings();
  const refreshControls = () => {
    keyBindings = loadBindings(storedBindings());
    keyboardMap = codeLookup(keyBindings);
    padBindings = loadPadBindings(storedRecord(PAD_BINDINGS_KEY));
    rawPadBindings = loadRawPadBindings(storedRecord(RAW_PAD_BINDINGS_KEY));
    refreshKeyboard?.();
    refreshPad?.();
    refreshKeypad?.();
  };
  const bind = (group, settings, refresh) => {
    const all = document.getElementById(`all-${group}`);
    const game = document.getElementById(`per-game-${group}`);
    const change = () => {
      settings.enable(game.checked);
      refresh();
    };
    all.addEventListener("change", change);
    game.addEventListener("change", change);
    return (path, reload) => {
      const changed = settings.select(path);
      all.disabled = game.disabled = !path;
      (settings.enabled() ? game : all).checked = true;
      if (changed || reload) refresh();
    };
  };
  const controls = bind("controls", controlSettings, refreshControls);
  const volume = bind("volume", volumeSettings, refreshVolume);
  selectGameSettings = (path, reload = false) => {
    controls(path, reload);
    volume(path, reload);
  };
  document.getElementById("game-select").addEventListener("change", event => {
    if (!gameRunning) selectGameSettings(event.target.value);
  });
};

const applyStoredSpeed = () => {
  applySpeed(storedSpeed(chosenGame()));
};

const gameSpeed = createGameSpeed();

const storedSpeed = path => gameSpeed.stored(path);

const rememberSpeed = (path, value) => gameSpeed.remember(path, value);

const applySpeed = value => {
  const multiplier = Number(value);
  if (!Number.isFinite(multiplier) || multiplier <= 0) return;
  session?.setSpeed(multiplier);
};

// Re-reading every candidate costs a pass over the list, so live refresh only
// kicks in once a search has actually narrowed.
const REFRESH_LIMIT = 1000;
const REFRESH_INTERVAL = 500;

const hex = value => `0x${(value >>> 0).toString(16).padStart(8, "0")}`;

// The address a user types into the watch box, which is hex with or without
// the prefix. null means it was not an address.
const parseAddressInput = text => {
  const trimmed = (text ?? "").trim();
  if (trimmed === "") return null;
  const body = /^0[xX]/.test(trimmed) ? trimmed.slice(2) : trimmed;
  if (!/^[0-9a-fA-F]+$/.test(body)) return null;
  const value = Number.parseInt(body, 16);
  return Number.isFinite(value) ? value >>> 0 : null;
};

// A saved cheat table names the game it was made against; the last started
// archive is the best answer the page has.
const currentGameName = () => (currentGamePath || lastGame() || "").split("/").pop()?.replace(/\.(zip|jar)$/i, "") ?? "";

const parseNumber = text => {
  const trimmed = text.trim();
  if (trimmed === "") return null;
  const negative = trimmed.startsWith("-");
  const body = negative ? trimmed.slice(1) : trimmed;
  const value = /^0[xX]/.test(body) ? Number.parseInt(body.slice(2), 16) : Number(body);
  return Number.isFinite(value) ? (negative ? -value : value) : null;
};

// cheatEngine answers the panel's operations against the session. The shapes
// are Go's, from internal/cheat, and every call is a promise because every one
// of them is a round trip.
const cheatEngine = () => {
  const call = (op, fields = {}) =>
    session.ask({ kind: "cheat", op, ...fields }).then(message => message.cheat ?? {});
  // A scanning operation answers a count and a list, and both are meaningful
  // at zero — a reset narrows to nothing on purpose. Rendering a missing
  // field would put `undefined` on screen instead of `0`, so the shape is
  // completed here as well as sent complete.
  const candidates = answer => ({ count: answer.count ?? 0, items: answer.items ?? [] });
  return {
    available: () => currentPlatform === "ktf" || currentPlatform === "lgt" || currentPlatform === "skt",
    scan: (type, filter, operand) => call("scan", { type, filter, operand }).then(candidates),
    refresh: () => call("refresh").then(candidates),
    undo: () => call("undo").then(candidates),
    reset: () => call("reset").then(candidates),
    freeze: (address, value, type) => call("freeze", { address, operand: value, type }).then(r => r.frozen ?? []),
    unfreeze: address => call("unfreeze", { address }).then(r => r.frozen ?? []),
    frozen: () => call("frozen").then(r => r.frozen ?? []),
    watch: address => call("watch", { address }),
    unwatchAll: () => call("unwatch", { all: true }),
    hits: () => call("hits").then(r => r.hits ?? { items: [], total: 0, overflowed: false }),
    saveTable: () => call("saveTable").then(r => r.table ?? ""),
    loadTable: text => call("loadTable", { table: text }).then(r => ({ applied: r.applied ?? 0 })),
  };
};

const initCheat = () => {
  const panel = document.getElementById("cheat-panel");
  const toggle = document.getElementById("cheat-toggle");
  if (!panel || !toggle) return;

  // Every platform this emulator runs has an engine now: the two ARM ones
  // search guest memory, and the MIDP runtime searches a synthetic space laid
  // over its object graph. The toggle is still asked rather than assumed,
  // because a platform added later may not have one — and it is hidden rather
  // than removed, because which platform is running changes with the game and
  // a session without an engine must not take the panel away from the next
  // session that has one.
  const cheat = cheatEngine();
  const usable = cheat.available();
  toggle.classList.toggle("hidden", !usable);
  if (!usable) {
    panel.classList.remove("visible");
    return;
  }

  // Write watching is the session's answer too. Not every platform can say
  // what wrote an address, and the ones that cannot say so before the panel
  // opens rather than by failing the first poll.
  for (const id of ["cheat-watch-section", "cheat-watch-row", "cheat-hits"]) {
    document.getElementById(id)?.classList.toggle("hidden", !canWatchWrites);
  }

  // Everything below is the page's, not the session's, so a second game
  // re-reads the answers above and stops here.
  if (cheatWired) {
    resetCheatPanel();
    return;
  }
  cheatWired = true;


  const typeSelect = document.getElementById("cheat-type");
  const bigEndian = document.getElementById("cheat-be");
  const valueInput = document.getElementById("cheat-value");
  const countLabel = document.getElementById("cheat-count");
  const results = document.getElementById("cheat-results");
  const frozenList = document.getElementById("cheat-frozen");

  let lastCount = 0;

  const valueType = () => typeSelect.value + (bigEndian.checked ? "be" : "");

  // Every operation is a promise, because in a session it is a round trip.
  // Failures land in the same place they always did.
  const run = async action => {
    try {
      await action();
    } catch (error) {
      reportError(error);
    }
  };

  // The panel's own status line, used by the controls that have something to
  // report but no list of their own to render it into.
  const setCheatStatus = text => {
    const status = document.getElementById("cheat-status");
    if (status) status.textContent = text;
  };

  const renderResults = result => {
    lastCount = result.count;
    countLabel.textContent = phrase("cheat.count", { count: result.count.toLocaleString() });
    results.replaceChildren();

    for (const item of result.items) {
      const row = document.createElement("div");
      row.className = "cheat-item";

      const address = document.createElement("span");
      address.className = "cheat-address";
      address.textContent = hex(item.address);

      const value = document.createElement("span");
      value.className = "cheat-value";
      value.textContent = String(item.value);

      const freeze = document.createElement("button");
      freeze.textContent = phrase("cheat.freeze");
      freeze.addEventListener("click", () => run(async () => {
        renderFrozen(await cheat.freeze(item.address, item.value, valueType()));
      }));

      row.append(address, value, freeze);
      results.appendChild(row);
    }

    if (result.count > result.items.length) {
      const more = document.createElement("div");
      more.className = "cheat-more";
      more.textContent = phrase("cheat.more", { count: (result.count - result.items.length).toLocaleString() });
      results.appendChild(more);
    }
  };

  const renderFrozen = entries => {
    frozenList.replaceChildren();

    for (const entry of entries) {
      const row = document.createElement("div");
      row.className = "cheat-item";

      const address = document.createElement("span");
      address.className = "cheat-address";
      address.textContent = hex(entry.address);

      const input = document.createElement("input");
      input.className = "cheat-freeze-value";
      input.value = String(entry.value);
      input.addEventListener("change", () => run(async () => {
        const value = parseNumber(input.value);
        if (value === null) return;
        await cheat.freeze(entry.address, value, entry.type);
      }));

      const remove = document.createElement("button");
      remove.textContent = phrase("cheat.unfreeze");
      remove.addEventListener("click", () => run(async () => {
        renderFrozen(await cheat.unfreeze(entry.address));
      }));

      const type = document.createElement("span");
      type.className = "cheat-type-tag";
      type.textContent = entry.type;

      row.append(address, input, type, remove);
      frozenList.appendChild(row);
    }
  };

  const scan = operation => run(async () => {
    const operand = parseNumber(valueInput.value) ?? 0;
    renderResults(await cheat.scan(valueType(), operation, operand));
  });

  for (const button of panel.querySelectorAll("button[data-filter]")) {
    button.addEventListener("click", () => scan(button.dataset.filter));
  }

  document.getElementById("cheat-undo")?.addEventListener("click", () =>
    run(async () => renderResults(await cheat.undo())));

  document.getElementById("cheat-reset")?.addEventListener("click", () =>
    run(async () => renderResults(await cheat.reset())));

  toggle.addEventListener("click", () => {
    // The toggle lives inside the settings panel, which as a modal would
    // otherwise stay open on top of the cheat panel. Docked in the rail the two
    // sit one above the other and both stay.
    if (!panelsDocked()) document.getElementById("settings-panel")?.classList.remove("visible");

    panel.classList.toggle("visible");
    if (panel.classList.contains("visible")) {
      run(async () => renderFrozen(await cheat.frozen()));
    }
  });

  document.getElementById("cheat-close")?.addEventListener("click", () => panel.classList.remove("visible"));

  // Write watching. A scan says where a value is; this says what changes it,
  // which is the part that still means something in the next session.
  const hitsList = document.getElementById("cheat-hits");
  const watchAddress = document.getElementById("cheat-watch-address");
  const renderHits = value => {
    if (!hitsList || !value) return;
    hitsList.textContent = "";
    if (value.items.length === 0) {
      hitsList.textContent = phrase("cheat.hits.none");
      return;
    }
    for (const hit of value.items) {
      const row = document.createElement("div");
      row.className = "cheat-item";
      const address = document.createElement("span");
      address.className = "cheat-address";
      address.textContent = hex(hit.address);
      const detail = document.createElement("span");
      // A host write's pc is the last guest instruction, not the writer, so it
      // is labelled rather than shown as an address to go and disassemble.
      // A platform whose code is not in the address space names the writer
      // instead of addressing it, and sends that name as `site`.
      const where = hit.site ? hit.site : `pc ${hex(hit.pc)}`;
      const writer = hit.origin === "host" ? phrase("cheat.hits.host", { where }) : where;
      detail.textContent = phrase("cheat.hits.row", { writer, count: hit.count, value: hex(hit.value) });
      row.append(address, detail);
      hitsList.append(row);
    }
    if (value.overflowed) {
      const note = document.createElement("div");
      note.className = "cheat-more";
      note.textContent = phrase("cheat.hits.overflow");
      hitsList.append(note);
    }
  };

  document.getElementById("cheat-watch-add")?.addEventListener("click", () => run(async () => {
    const address = parseAddressInput(watchAddress?.value);
    if (address === null) {
      setCheatStatus(phrase("cheat.watch.bad-address"));
      return;
    }
    await cheat.watch(address);
    renderHits(await cheat.hits());
  }));

  document.getElementById("cheat-watch-clear")?.addEventListener("click", () => run(async () => {
    await cheat.unwatchAll();
    renderHits(await cheat.hits());
  }));

  // Cheat tables. A cheat is found once and used forever, so what the session
  // holds is written to a file the user keeps.
  document.getElementById("cheat-save")?.addEventListener("click", () => run(async () => {
    const table = await cheat.saveTable();
    if (!table) return;
    const blob = new Blob([table], { type: "application/json" });
    const link = document.createElement("a");
    link.href = URL.createObjectURL(blob);
    link.download = `${currentGameName() || "cheats"}.cheats.json`;
    link.click();
    URL.revokeObjectURL(link.href);
  }));

  const tableInput = document.getElementById("cheat-load-file");
  document.getElementById("cheat-load")?.addEventListener("click", () => tableInput?.click());
  tableInput?.addEventListener("change", async () => {
    const file = tableInput.files?.[0];
    if (!file) return;
    const text = await file.text();
    tableInput.value = "";
    run(async () => {
      const loaded = await cheat.loadTable(text);
      if (!loaded) return;
      setCheatStatus(phrase("cheat.table.applied", { count: loaded.applied }));
      renderFrozen(await cheat.frozen());
      renderHits(await cheat.hits());
    });
  });

  // A new game gets a new engine on the server, so what is on screen from the
  // last one is not a narrower search — it is a list of addresses in somebody
  // else's memory. The panel is emptied rather than left to be refreshed into
  // agreement.
  resetCheatPanel = () => {
    lastCount = 0;
    renderResults({ count: 0, items: [] });
    renderFrozen([]);
    renderHits({ items: [], total: 0, overflowed: false });
    setCheatStatus("");
  };

  // Keep candidate values and recorded writes live while the panel is open.
  // A refresh still in flight must not be asked for again: over a socket the
  // requests would queue up behind a game that is busy, and the panel would
  // fall further behind the longer it stayed open.
  let refreshing = false;
  setInterval(() => {
    if (!panel.classList.contains("visible") || !gameRunning || refreshing) return;
    refreshing = true;
    void run(async () => {
      // The refresh is the half every platform has, so it goes first: an
      // optional feature must not be able to stop the one the panel is for.
      if (lastCount > 0 && lastCount <= REFRESH_LIMIT) {
        renderResults(await cheat.refresh());
      }
      if (canWatchWrites) renderHits(await cheat.hits());
    }).finally(() => { refreshing = false; });
  }, REFRESH_INTERVAL);
};

const lockAccount = () => {
  ++accountGeneration;
  sessionLink?.leave();
  releaseInput();
  pageAudio?.stopAll();
  for (const dialog of document.querySelectorAll("dialog[open]")) dialog.close();
  currentGamePath = currentGameLabel = currentPlatform = currentArchiveID = "";
  gameRunning = false;
  pendingPicture = pendingDirty = null;
  heldPictures.reset();
  magnifier.reset();
  canvasContext.clearRect(0, 0, canvas.width, canvas.height);
  document.getElementById("game-select").replaceChildren();
  selectGameSettings("");
  showCheckpointPreview("");
  setLaunchDisabled(true);
};

const main = async () => {
  if (shared) {
    accountGate = initAccounts({ document, window, localStore, sessionStore, fetch, onLocked: lockAccount });
    if (!await accountGate.check()) return;
  } else if (localStore.getItem(accountOwnerKey) !== null) {
    localStore.removeItem(accountOwnerKey);
    localStore.removeItem(LAST_GAME_KEY);
    localStore.removeItem(browserTokenKey);
    sessionStore.removeItem("wfeature.resume-token");
  }
  // A page whose settings never stick is otherwise invisible: every control
  // works, nothing is remembered, and the reason is a browser setting rather
  // than this page. The report is where that has to be readable.
  if (!localStore.available()) {
    recordEvent("browser storage is unavailable; settings last for this page only");
  }
  initStatus();
  initInput();
  const refreshKeypad = initKeypad();
  initRestart();
  showCheckpointPreview = initCheckpointPreview({ document, fetch });
  checkpointControls = initCheckpoints({ document, session: () => session,
    state: () => sessionLink?.state(), editing: () => keypadArranging,
    onLoaded: sessionStarted,
    onSaved: () => { if (gameRunning) showCheckpointPreview(currentGamePath, currentArchiveID); },
    onError: error => { recordEvent(`checkpoint failed: ${error.message ?? error}`); console.error(error); },
  });
  initModalBackdrop();
  pageAudio = new PageAudio({ report: recordEvent, diagnostics: capturing });
  initSettings();
  vibrationSetting = initVibrationSetting({ document, vibration });
  initGameSettings(refreshKeypad);

  let profileWired = false;
  sessionLink = createSessionLink({
    shared,
    confirmStart: message => askToConfirm({ document, message, confirmLabel: phrase("start.replace-confirm") }),
    token: browserToken(localStore, sessionStore),
    connect: openSession,
    visible: () => !document.hidden,
    onState: sessionStateChanged,
    onConnection: connection => {
      session = connection;
      if (!connection || profileWired) return;
      profileWired = true;
      const debugBuild = connection.profile === "debug";
      if (!debugBuild) stopLogCapture();
      initLogView(debugBuild);
      initDebugLog(debugBuild);
    },
    onStarted: sessionStarted,
    onExited: reason => {
      recordEvent(`session exited: ${reason}`);
      setStatus(phrase("status.game-ended"));
    },
  });
  initResumeOnReturn();
  // The ready state requests the list. A simultaneous page-show wake can
  // otherwise replace a player's selection with the first option.
  await sessionLink.wake();
};

void main();

if ("serviceWorker" in navigator) {
  window.addEventListener("load", () => {
    navigator.serviceWorker.register("./service-worker.js").catch(error => {
      console.warn("wfeature service worker registration failed", error);
    });
  });
}

import { phrase } from "./text.js";

export const QUICK_SAVE = "QUICK_SAVE";
export const QUICK_LOAD = "QUICK_LOAD";
export const isCheckpointKey = name => name === QUICK_SAVE || name === QUICK_LOAD;

// Checkpoints are local keypad actions. Delegation keeps edited and duplicated
// cells working without attaching another listener whenever the layout changes.
export const initCheckpoints = ({ document, session, state, editing,
  onLoaded, onSaved, onError, setTimer = setTimeout, clearTimer = clearTimeout }) => {
  const note = document.getElementById("checkpoint-status");
  let capable = false;
  let available = false;
  let busy = false;
  let failing = false;
  let timer;
  const feedback = (message, failed = false, duration = 0) => {
    clearTimer(timer);
    failing = failed && message !== "";
    if (!note) return;
    note.textContent = message;
    note.hidden = !message;
    note.classList.toggle("error", failed);
    if (duration) timer = setTimer(() => feedback(""), duration);
  };
  const refresh = () => {
    const playing = state() === "playing" && capable;
    for (const name of [QUICK_SAVE, QUICK_LOAD]) {
      for (const button of document.querySelectorAll(`button[data-key="${name}"]`)) {
        // Unavailable actions must still be selectable and removable in the editor.
        button.disabled = !editing() && (busy || !playing || (name === QUICK_LOAD && !available));
      }
    }
    // A failure stays for its own time on the way back to the same game: a
    // dropped connection rejects the request and leaves play in one turn, so
    // clearing it here erased the note as it was written. The picker covers
    // the screen, so a return to it still clears it.
    const keep = failing && state() !== "ready";
    if (editing() || (!playing && !keep)) feedback("");
  };
  const run = async name => {
    if (busy || editing() || document.hidden || state() !== "playing" || !capable) return;
    if (name === QUICK_LOAD && !available) return;
    busy = true;
    refresh();
    const saving = name === QUICK_SAVE;
    feedback(phrase(saving ? "checkpoint.saving" : "checkpoint.loading"));
    try {
      if (saving) {
        await session().quickSave();
        available = true;
        onSaved?.();
      } else {
        const response = await session().quickLoad();
        onLoaded(response.started);
      }
      if (saving) feedback(phrase("checkpoint.saved"), false, 2000);
      else feedback(phrase("checkpoint.loaded"), false, 3000);
    } catch (error) {
      const reason = error instanceof Error ? error.message : String(error);
      feedback(phrase(saving ? "checkpoint.save-failed" : "checkpoint.load-failed", { reason }), true, 8000);
      onError(error);
    }
    finally { busy = false; refresh(); }
  };
  document.addEventListener("click", event => {
    const button = event.target?.closest?.("button[data-key]");
    if (button && !button.disabled && isCheckpointKey(button.dataset.key)) return run(button.dataset.key);
  });
  refresh();
  return {
    refresh,
    // run is the same action for a control that is not a cell — a game
    // controller's button — and keeps every rule a cell's click has.
    run,
    started(info) {
      capable = info?.can_checkpoint === true;
      available = info?.has_checkpoint === true;
      refresh();
    },
  };
};

// The picker and the running game's settings show the same slot. Cancel the
// old request before moving the card, including when an account signs out.
export const initCheckpointPreview = ({ document, fetch, schedule = fn => setTimeout(fn, 120) }) => {
  const card = document.getElementById("checkpoint-preview");
  const image = card.querySelector("img");
  const time = card.querySelector("time");
  let request, timer;
  image.onerror = () => { image.hidden = true; };
  // Only the picker follows a path without an expected archive. A session
  // from a host that did not supply its ID must leave the card hidden.
  return (game, archiveID = null) => {
    clearTimeout(timer);
    request?.abort();
    card.hidden = image.hidden = true;
    image.removeAttribute("src");
    time.textContent = time.dateTime = "";
    if (!game || archiveID === "") return;
    document.querySelector(archiveID ? "#restart" : ".prestart-note").before(card);
    request = new AbortController();
    const { signal } = request;
    // Stepping through the select should not inspect every archive on the way.
    timer = schedule(async () => {
      try {
        let url = `api/checkpoint/preview?game=${encodeURIComponent(game)}`;
        if (archiveID) url += `&archive_id=${encodeURIComponent(archiveID)}`;
        const response = await fetch(url, { cache: "no-store", signal });
        if (!response.ok || response.status === 204) return;
        const data = await response.json();
        const saved = new Date(data.saved_at);
        if (signal.aborted || !Number.isFinite(saved.getTime())) return;
        time.dateTime = saved.toISOString();
        time.textContent = saved.toLocaleString("ko-KR", {
          year: "numeric", month: "2-digit", day: "2-digit",
          hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23",
        });
        if (data.image) {
          image.hidden = false;
          image.src = "data:image/png;base64," + data.image;
        }
        card.hidden = false;
      } catch {
        // Previews are optional. Launch and quick load report their own errors.
      }
    });
    return timer;
  };
};

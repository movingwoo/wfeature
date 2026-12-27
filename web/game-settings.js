import { local } from "./storage.js";

// One switch per game and group. Turning it off keeps the game's edits for
// later. A setting never edited for this game follows the shared value.
export const createGameSettings = (group, storage = local) => {
  let path = "";
  let active = "";
  const switchKey = () => `wfeature:perGame:${group}:${path}`;
  const select = game => {
    const previous = active;
    path = game;
    active = path && storage.getItem(switchKey()) === "1" ? path : "";
    return active !== previous;
  };
  return {
    select,
    scope: () => active,
    enabled: () => Boolean(active),
    enable(on) {
      if (!path) return;
      storage.setItem(switchKey(), on ? "1" : "0");
      select(path);
    },
    getItem(key) {
      if (active) {
        const value = storage.getItem(`${key}:${active}`);
        if (value !== null) return value;
      }
      return storage.getItem(key);
    },
    setItem: (key, value) => storage.setItem(active ? `${key}:${active}` : key, value),
  };
};

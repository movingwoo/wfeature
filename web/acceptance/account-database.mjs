// Two servers share one fresh account database, then a new process reopens it.
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import https from "node:https";
import net from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { setTimeout as delay } from "node:timers/promises";

const args = process.argv.slice(2);
if (args.length !== 1) throw new Error("Usage: node web/acceptance/account-database.mjs SERVER");
const binary = resolve(args[0]);
const suffix = process.platform === "win32" ? "" : "?";
const installation = mkdtempSync(join(tmpdir(), `wfeature \u2603 #100%${suffix}-`));
const saves = join(installation, "var", "savedata");
const personal = join(saves, "ktf", "fixture", "state");
const cert = join(installation, "var", "tls", "cert.pem");
const flags = ["-multi", "-open=false", "-https", "127.0.0.1:0", "-tls", "var/tls",
  "-web", "web", "-games", "var/games", "-ext", "var/ext", "-logs", "var/logs", "-saves", join(saves, "ktf")];
const servers = new Set();

async function start() {
  const port = net.createServer();
  await new Promise((done, reject) => port.once("error", reject).listen(0, "127.0.0.1", done));
  const address = `127.0.0.1:${port.address().port}`;
  await new Promise(done => port.close(done));
  const child = spawn(binary, [...flags, "-addr", address], { cwd: installation, stdio: ["ignore", "ignore", "pipe"] });
  let log = "";
  child.stderr.on("data", chunk => { log += chunk; });
  child.on("error", error => { log += error.message; });
  const server = { child, control: `http://${address}` };
  servers.add(server);
  server.closed = new Promise(done => child.once("close", code => { servers.delete(server); done(code); }));
  const deadline = performance.now() + 30000;
  while (servers.has(server) && performance.now() < deadline) {
    let status;
    try {
      status = await (await fetch(`${server.control}/api/status`, { signal: AbortSignal.timeout(1000) })).json();
    } catch {}
    if (status?.pid === child.pid && status?.https_port) {
      server.origin = `https://127.0.0.1:${status.https_port}`;
      server.ca = readFileSync(cert);
      return server;
    }
    await delay(50);
  }
  throw new Error(`Server startup failed (${binary}): ${log}`);
}

async function stop(server) {
  const timer = setTimeout(() => server.child.kill("SIGKILL"), 10000);
  try {
    const res = await fetch(`${server.control}/api/shutdown`, { method: "POST", signal: AbortSignal.timeout(5000) });
    assert.equal(res.status, 202);
    assert.equal(await server.closed, 0);
  } finally { clearTimeout(timer); }
}

async function cleanup() {
  const remaining = [...servers];
  for (const server of remaining) server.child.kill("SIGKILL");
  await Promise.all(remaining.map(server => server.closed));
  rmSync(installation, { recursive: true, force: true });
}
for (const [signal, code] of [["SIGINT", 130], ["SIGTERM", 143]]) {
  process.once(signal, () => { cleanup().finally(() => process.exit(code)); });
}

function request(server, method, path, { cookie, body } = {}) {
  const headers = { Origin: server.origin };
  if (cookie) headers.Cookie = cookie;
  if (typeof body === "object") {
    headers["Content-Type"] = "application/json";
    body = JSON.stringify(body);
  }
  return new Promise((done, reject) => {
    const req = https.request(server.origin + path, {
      method, headers, ca: server.ca, agent: false, signal: AbortSignal.timeout(60000),
    }, res => {
      let text = "";
      res.setEncoding("utf8").on("data", chunk => { text += chunk; });
      res.on("error", reject).on("end", () => done({ status: res.statusCode, headers: res.headers, text }));
    });
    req.on("error", reject).end(body);
  });
}

const password = id => `fixture-password-${id}`;
const submit = (server, action, id, pass = password(id)) =>
  request(server, "POST", `/api/${action}`, { body: { id, password: pass } });
function session(response, id) {
  assert.equal(response.status, 200, response.text);
  const { user } = JSON.parse(response.text);
  assert.equal(user.login, id);
  const cookie = response.headers["set-cookie"]?.[0]?.split(";")[0];
  assert.ok(cookie, "successful account response must set a session cookie");
  return { user, cookie };
}
async function get(server, path, { cookie }) {
  const response = await request(server, "GET", path, { cookie });
  assert.equal(response.status, 200, response.text);
  return JSON.parse(response.text);
}
const savePath = "/api/saves/fixture";
const save = value => ({ saves: { state: Buffer.from(value).toString("base64") } });
function invalid(response) {
  assert.equal(response.status, 401, response.text);
  assert.equal(response.headers["retry-after"], undefined);
  assert.ok(!("set-cookie" in response.headers), "invalid login set a cookie");
}
function limited(response, maxSeconds = 30) {
  assert.equal(response.status, 429, response.text);
  assert.match(response.headers["retry-after"] ?? "", /^[1-9]\d*$/);
  assert.ok(Number(response.headers["retry-after"]) <= maxSeconds);
  assert.ok(!("set-cookie" in response.headers), "limited login set a cookie");
}

try {
  mkdirSync(join(saves, "ktf", "fixture"), { recursive: true });
  writeFileSync(personal, "personal progress");
  const initial = await start();
  const owner = session(await submit(initial, "register", "owner"), "owner");
  assert.deepEqual(await get(initial, savePath, owner), { saves: {} });
  for (let count = 0; count < 4; count++) invalid(await submit(initial, "login", "owner", "incorrect password"));
  await stop(initial);
  execFileSync(binary, [...flags, "-bind-personal-saves", "owner"], { cwd: installation, timeout: 10000 });

  const first = await start();
  const second = await start();
  for (const server of [first, second]) {
    assert.deepEqual((await get(server, "/api/account", owner)).user, owner.user);
    assert.deepEqual(await get(server, savePath, owner), save("personal progress"));
  }
  const player = session(await submit(second, "register", "player"), "player");
  assert.deepEqual(await get(first, savePath, player), { saves: {} });
  for (const [account, state] of [[owner, "bound progress"], [player, "private progress"]]) {
    const put = await request(second, "PUT", savePath + "/state", { cookie: account.cookie, body: state });
    assert.equal(put.status, 204, put.text);
    assert.deepEqual(await get(first, savePath, account), save(state));
  }
  assert.equal(readFileSync(personal, "utf8"), "bound progress");
  assert.equal(readFileSync(join(saves, "users", player.user.id, "ktf", "fixture", "state"), "utf8"), "private progress");
  console.log("PASS live session, personal save binding and isolated account saves across both servers");

  const race = await Promise.all([first, second].map(server => submit(server, "register", "racing")));
  assert.deepEqual(race.map(r => r.status).sort(), [200, 409]);
  const winner = session(race.find(r => r.status === 200), "racing");
  for (const server of [first, second]) assert.deepEqual((await get(server, "/api/account", winner)).user, winner.user);
  const revoked = session(await submit(first, "login", "player"), "player");
  assert.equal((await request(second, "POST", "/api/logout", revoked)).status, 200);
  assert.equal((await request(first, "GET", savePath, revoked)).status, 401);
  console.log("PASS one concurrent registration succeeds and logout revokes the other server's session");

  const burstStart = performance.now();
  const failures = await Promise.all(Array.from({ length: 8 }, (_, i) =>
    submit(i % 2 === 0 ? first : second, "login", "racing", "incorrect password")));
  assert.deepEqual(failures.map(r => r.status).sort(), [401, 401, 401, 401, 429, 429, 429, 429]);
  // A heavily loaded runner may finish verifying a password after the first wait expires.
  const maxSeconds = performance.now() - burstStart < 30000 ? 30 : 15 * 60;
  for (const response of failures) {
    if (response.status === 401) invalid(response);
    else limited(response, maxSeconds);
  }
  console.log("PASS eight concurrent logins across both servers returned four 401s and four 429s");
  limited(await submit(second, "login", "owner", "incorrect password"));
  limited(await submit(first, "login", "owner"));
  await Promise.all([stop(first), stop(second)]);

  const restarted = await start();
  limited(await submit(restarted, "login", "owner"));
  assert.deepEqual((await get(restarted, "/api/account", player)).user, player.user);
  assert.deepEqual(session(await submit(restarted, "login", "player"), "player").user, player.user);
  assert.deepEqual(await get(restarted, savePath, player), save("private progress"));
  assert.deepEqual(await get(restarted, savePath, owner), save("bound progress"));
  assert.equal((await request(restarted, "GET", savePath, revoked)).status, 401);
  await stop(restarted);
  console.log("PASS fifth-failure cooldown, credentials, sessions, revocation and saves survive restart");
} finally {
  await cleanup();
}

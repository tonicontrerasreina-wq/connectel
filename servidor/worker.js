// Connectel admin server (Cloudflare Worker + D1).
//
// It keeps what the application's notice says and nothing else: a random
// identifier, the first name shown by Telegram, the games of each platform and
// when it was last connected. It never stores IP addresses.
// Every order of the administrator carries an Ed25519 signature, and so does
// every change the applications receive: this server cannot invent one.

const DAY = 24 * 3600e3;
const FORGET_AFTER = 90 * DAY;
const MAX_BODY = 3 << 20, MAX_HELLO = 600 << 10, MAX_IMAGE = 1400 << 10, MAX_USERS = 5000;
const SOURCES = new Set(["steam", "epic", "ubisoft", "ea", "microsoft", "minecraft"]);
const ID = /^[0-9a-f]{32}$/;

const SCHEMA = [
  "CREATE TABLE IF NOT EXISTS users (id TEXT PRIMARY KEY, secret TEXT NOT NULL, name TEXT NOT NULL, app TEXT NOT NULL, hash TEXT NOT NULL, games TEXT NOT NULL, total INTEGER NOT NULL, first INTEGER NOT NULL, seen INTEGER NOT NULL)",
  "CREATE TABLE IF NOT EXISTS docs (scope TEXT PRIMARY KEY, version INTEGER NOT NULL, payload TEXT NOT NULL, sig TEXT NOT NULL)",
  "CREATE TABLE IF NOT EXISTS images (id TEXT PRIMARY KEY, data TEXT NOT NULL)",
];
let ready;

class Refused extends Error {
  constructor(status, message) { super(message); this.status = status; }
}
const json = (value, status = 200) => new Response(JSON.stringify(value), {
  status, headers: { "content-type": "application/json; charset=utf-8", "cache-control": "no-store" },
});
const bytes = (base64) => Uint8Array.from(atob(base64), (c) => c.charCodeAt(0));
const hex = (buffer) => [...new Uint8Array(buffer)].map((b) => b.toString(16).padStart(2, "0")).join("");
const sha256 = async (data) => hex(await crypto.subtle.digest("SHA-256", typeof data === "string" ? new TextEncoder().encode(data) : data));

async function readBody(request, limit) {
  if (Number(request.headers.get("content-length") || 0) > limit) throw new Refused(413, "Demasiado grande");
  const raw = await request.text();
  if (raw.length > limit) throw new Refused(413, "Demasiado grande");
  try {
    const value = JSON.parse(raw);
    if (value && typeof value === "object") return value;
  } catch { /* Refused below. */ }
  throw new Refused(400, "Petición no válida");
}

async function signed(env, purpose, payload, sig) {
  if (typeof payload !== "string" || typeof sig !== "string") return false;
  // ADMIN_KEY has one public key per PC of the administrator, separated by spaces.
  for (const admin of env.ADMIN_KEY.split(" ")) {
    try {
      const key = await crypto.subtle.importKey("raw", bytes(admin), { name: "Ed25519" }, false, ["verify"]);
      if (await crypto.subtle.verify({ name: "Ed25519" }, key, bytes(sig), new TextEncoder().encode(purpose + "\n" + payload))) return true;
    } catch { /* Not a valid key or signature: try the next one. */ }
  }
  return false;
}

function cleanGames(list) {
  return list.slice(0, 4000).filter((g) => Array.isArray(g) && typeof g[0] === "string" && g[0] && SOURCES.has(g[1]))
    .map((g) => [g[0].slice(0, 160), g[1]]);
}

const docOf = (env, scope) => env.DB.prepare("SELECT version, payload, sig FROM docs WHERE scope = ?").bind(scope).first();
const newer = (doc, have) => (doc && doc.version > Number(have || 0) ? doc : undefined);

async function ownUser(env, body) {
  if (!ID.test(body.id || "") || typeof body.secret !== "string" || body.secret.length < 32) throw new Refused(400, "Identificador no válido");
  const user = await env.DB.prepare("SELECT secret, hash FROM users WHERE id = ?").bind(body.id).first();
  const secret = await sha256(body.secret);
  if (user && user.secret !== secret) throw new Refused(403, "Identificador en uso");
  return { user, secret };
}

async function hello(env, body) {
  const { user, secret } = await ownUser(env, body);
  const now = Date.now(), name = String(body.name || "").slice(0, 64), app = String(body.app || "").slice(0, 16);
  let needGames = false;
  if (Array.isArray(body.games)) {
    if (!user && (await env.DB.prepare("SELECT COUNT(*) AS n FROM users").first()).n >= MAX_USERS) throw new Refused(503, "Lleno");
    const games = cleanGames(body.games);
    await env.DB.prepare(
      "INSERT INTO users (id, secret, name, app, hash, games, total, first, seen) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) " +
      "ON CONFLICT(id) DO UPDATE SET name = excluded.name, app = excluded.app, hash = excluded.hash, games = excluded.games, total = excluded.total, seen = excluded.seen",
    ).bind(body.id, secret, name, app, String(body.hash || "").slice(0, 64), JSON.stringify(games), games.length, now, now).run();
  } else {
    needGames = !user || user.hash !== body.hash;
    if (user) await env.DB.prepare("UPDATE users SET name = ?, app = ?, seen = ? WHERE id = ?").bind(name, app, now, body.id).run();
  }
  return { needGames, all: newer(await docOf(env, "all"), body.all), mine: newer(await docOf(env, body.id), body.mine) };
}

async function removeUser(env, id) {
  await env.DB.batch([
    env.DB.prepare("DELETE FROM users WHERE id = ?").bind(id),
    env.DB.prepare("DELETE FROM docs WHERE scope = ?").bind(id),
  ]);
}

async function publish(env, order) {
  if (!(await signed(env, "connectel-policy", order.doc, order.sig))) throw new Refused(403, "Firma no válida");
  const doc = JSON.parse(order.doc), scope = doc.scope;
  if (scope !== "all" && !ID.test(scope || "") || !Number.isSafeInteger(doc.version) || doc.version < 1) throw new Refused(400, "Cambio no válido");
  // One statement, so two windows cannot both take the same version.
  const done = await env.DB.prepare(
    "INSERT INTO docs (scope, version, payload, sig) SELECT ?, ?, ?, ? WHERE ? = COALESCE((SELECT version FROM docs WHERE scope = ?), 0) + 1 " +
    "ON CONFLICT(scope) DO UPDATE SET version = excluded.version, payload = excluded.payload, sig = excluded.sig",
  ).bind(scope, doc.version, order.doc, order.sig, doc.version, scope).run();
  if (!done.meta.changes) throw new Refused(409, "Hay un cambio más reciente. Vuelve a abrir el panel.");
  return {};
}

async function admin(env, body, origin) {
  if (!(await signed(env, "connectel-admin", body.payload, body.sig))) throw new Refused(403, "Firma no válida");
  const order = JSON.parse(body.payload), now = Date.now();
  if (!(Math.abs(now - order.at) < 5 * 60e3)) throw new Refused(403, "La hora de este PC no es correcta");
  switch (order.action) {
    case "users":
      await env.DB.prepare("DELETE FROM docs WHERE scope IN (SELECT id FROM users WHERE seen < ?)").bind(now - FORGET_AFTER).run();
      await env.DB.prepare("DELETE FROM users WHERE seen < ?").bind(now - FORGET_AFTER).run();
      return { now, users: (await env.DB.prepare("SELECT id, name, app, total, first, seen FROM users ORDER BY seen DESC").all()).results };
    case "user": {
      const user = await env.DB.prepare("SELECT games FROM users WHERE id = ?").bind(String(order.id)).first();
      if (!user) throw new Refused(404, "Este usuario ya no está");
      return { games: JSON.parse(user.games), doc: await docOf(env, String(order.id)) };
    }
    case "catalog":
      return {
        doc: await docOf(env, "all"),
        games: (await env.DB.prepare(
          "SELECT json_extract(g.value, '$[0]') AS name, json_extract(g.value, '$[1]') AS source, COUNT(*) AS users FROM users, json_each(users.games) AS g GROUP BY 1, 2 ORDER BY 1 LIMIT 20000",
        ).all()).results,
      };
    case "publish":
      return publish(env, order);
    case "forget":
      await removeUser(env, String(order.id));
      return {};
    case "image": {
      const data = bytes(String(order.data || ""));
      if (data.length > MAX_IMAGE || data[0] !== 0xff || data[1] !== 0xd8) throw new Refused(400, "Imagen no válida");
      const id = await sha256(data);
      await env.DB.prepare("INSERT OR IGNORE INTO images (id, data) VALUES (?, ?)").bind(id, order.data).run();
      return { url: origin + "/i/" + id + ".jpg" };
    }
  }
  throw new Refused(400, "Orden desconocida");
}

async function route(request, env) {
  const url = new URL(request.url), at = request.method + " " + url.pathname;
  ready ||= env.DB.batch(SCHEMA.map((s) => env.DB.prepare(s)));
  try { await ready; } catch (e) { ready = undefined; throw e; }
  switch (at) {
    case "POST /v1/hello": return json(await hello(env, await readBody(request, MAX_HELLO)));
    case "POST /v1/forget": {
      const body = await readBody(request, 4096);
      if ((await ownUser(env, body)).user) await removeUser(env, body.id);
      return json({});
    }
    case "GET /v1/policy": return json({ all: newer(await docOf(env, "all"), url.searchParams.get("have")) });
    case "POST /v1/admin": return json(await admin(env, await readBody(request, MAX_BODY), url.origin));
  }
  const image = /^GET \/i\/([0-9a-f]{64})\.jpg$/.exec(at);
  if (image) {
    const row = await env.DB.prepare("SELECT data FROM images WHERE id = ?").bind(image[1]).first();
    if (row) return new Response(bytes(row.data), { headers: { "content-type": "image/jpeg", "cache-control": "public, max-age=31536000, immutable", "x-content-type-options": "nosniff" } });
  }
  throw new Refused(404, "No existe");
}

export default {
  async fetch(request, env) {
    try {
      return await route(request, env);
    } catch (e) {
      return e instanceof Refused ? json({ error: e.message }, e.status) : json({ error: "Error del servidor" }, 500);
    }
  },
};

// Runs the worker on this PC, for tests: node servidor/local.mjs <port> <public key>
import { createServer } from "node:http";
import { DatabaseSync } from "node:sqlite";
import worker from "./worker.js";

const db = new DatabaseSync(":memory:");
class Statement {
  constructor(sql, values = []) { this.sql = sql; this.values = values; }
  bind(...values) { return new Statement(this.sql, values); }
  async first() { return db.prepare(this.sql).get(...this.values) ?? null; }
  async all() { return { results: db.prepare(this.sql).all(...this.values) }; }
  async run() { return { meta: { changes: Number(db.prepare(this.sql).run(...this.values).changes) } }; }
}
const DB = { prepare: (sql) => new Statement(sql), batch: async (list) => { for (const s of list) await s.run(); } };
const [port, key] = process.argv.slice(2);
const server = createServer(async (req, res) => {
  const chunks = [];
  for await (const c of req) chunks.push(c);
  const answer = await worker.fetch(new Request("http://" + req.headers.host + req.url, {
    method: req.method, headers: req.headers, body: chunks.length ? Buffer.concat(chunks) : undefined,
  }), { DB, ADMIN_KEY: key });
  res.writeHead(answer.status, Object.fromEntries(answer.headers));
  res.end(Buffer.from(await answer.arrayBuffer()));
});
server.listen(Number(port), "127.0.0.1", () => console.log("puerto " + server.address().port));

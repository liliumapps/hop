// hop plugin runtime. hop starts this with the installed Node, passes the
// commands folder, and talks to it over two pipes: fd 3 (to hop) and fd 4
// (from hop), one JSON message per line. stdout and stderr go to a log, so
// console.log in a command never breaks the protocol.
import fs from "node:fs";
import path from "node:path";
import readline from "node:readline";
import { pathToFileURL } from "node:url";
import { spawn } from "node:child_process";
import { AsyncLocalStorage } from "node:async_hooks";

const dir = process.argv[2];
const out = fs.createWriteStream(null, { fd: 3 });
const send = (msg) => out.write(JSON.stringify(msg) + "\n");

const commands = new Map(); // id -> spec (static)
const providers = []; // { id, file, defaults, commands }
const errors = [];
let provided = new Map(); // id -> spec, from the latest list
let currentFile = "";
const runs = new Map(); // runId -> AbortController
const store = new AsyncLocalStorage(); // { runId, ctx, signal } of the running command
const pending = new Map(); // call id -> resolve
let nextCall = 1;

const API_VERSION = 1;
const WHEN_BUDGET = 100; // ms for each when() and provider

// ---- registration ----

const WHERE = new Set(["repo", "folder", "each", "any"]);
const OUTPUT = new Set(["status", "terminal", "silent"]);

function normalise(spec, defaults = {}) {
  const s = { ...defaults, ...spec };
  if (typeof s.name !== "string" || !s.name.trim()) throw new Error("a command needs a name");
  if (typeof s.run !== "function") throw new Error(`command "${s.name}" needs run()`);
  s.category = s.category || "Custom";
  s.where = s.where || "repo";
  if (!WHERE.has(s.where)) throw new Error(`command "${s.name}": where must be repo, folder, each, or any`);
  s.output = s.output || "status";
  if (!OUTPUT.has(s.output)) throw new Error(`command "${s.name}": output must be status, terminal, or silent`);
  return s;
}

function addCommand(spec, defaults) {
  const s = normalise(spec, defaults);
  let id = `${currentFile}:${s.name}`;
  for (let n = 2; commands.has(id); n++) id = `${currentFile}:${s.name}#${n}`;
  s.file = currentFile;
  commands.set(id, s);
}

const register = {
  command(spec) {
    addCommand(spec);
  },
  commands(defaults, list) {
    if (Array.isArray(defaults)) [defaults, list] = [{}, defaults];
    for (const spec of list || []) addCommand(spec, defaults);
  },
  provide(spec) {
    if (typeof spec?.commands !== "function") throw new Error("provide() needs commands(ctx)");
    const { commands: fn, ...defaults } = spec;
    providers.push({ id: `${currentFile}:provider${providers.length}`, file: currentFile, defaults, fn });
  },
};

// ---- calls into hop (UI) ----

function call(method, params = {}) {
  const run = store.getStore();
  if (!run) throw new Error(`hop.${method}() can only be used inside run()`);
  const cid = nextCall++;
  return new Promise((resolve) => {
    pending.set(cid, resolve);
    send({ type: "call", run: run.runId, cid, method, params });
  });
}

// ---- helpers that run inside Node ----

function quote(s) {
  s = String(s);
  return /^[\w@%+=:,./-]+$/.test(s) ? s : "'" + s.replace(/'/g, "'\\''") + "'";
}

function sh(cmd, opts = {}) {
  const run = store.getStore();
  const cwd = opts.cwd || run?.ctx?.repo || run?.ctx?.path || process.cwd();
  const [file, args] = Array.isArray(cmd) ? [cmd[0], cmd.slice(1)] : ["sh", ["-c", cmd]];
  return new Promise((resolve, reject) => {
    const child = spawn(file, args, {
      cwd,
      env: { ...process.env, ...(opts.env || {}) },
      signal: opts.signal || run?.signal,
      timeout: opts.timeout,
    });
    let stdout = "";
    let stderr = "";
    child.stdout.on("data", (d) => (stdout += d));
    child.stderr.on("data", (d) => (stderr += d));
    if (opts.input != null) child.stdin.end(String(opts.input));
    else child.stdin.end();
    child.on("error", (e) => (opts.allowFail ? resolve({ ok: false, out: stdout, err: e.message, code: -1 }) : reject(e)));
    child.on("close", (code) => {
      const res = { ok: code === 0, out: stdout, err: stderr.trim(), code: code ?? -1 };
      if (!res.ok && !opts.allowFail) {
        const e = new Error(res.err.split("\n").pop() || `${file} exited with ${res.code}`);
        e.result = res;
        reject(e);
      } else resolve(res);
    });
  });
}

async function each(items, fn, opts = {}) {
  const limit = Math.max(1, opts.concurrency || 4);
  const label = opts.label || "Working";
  const results = new Array(items.length);
  let next = 0;
  let done = 0;
  let failed = 0;
  await call("progress", { done, total: items.length, label });
  async function worker() {
    while (next < items.length) {
      const i = next++;
      let errorItem = "";
      let errorMsg = "";
      try {
        results[i] = { item: items[i], ok: true, value: await fn(items[i], i) };
      } catch (e) {
        failed++;
        errorItem = String(items[i]);
        errorMsg = e?.message || String(e);
        results[i] = { item: items[i], ok: false, error: errorMsg };
      }
      done++;
      await call("progress", { done, total: items.length, label, failed, errorItem, errorMsg });
    }
  }
  await Promise.all(Array.from({ length: Math.min(limit, items.length) }, worker));
  return results;
}

async function status(repo) {
  const run = store.getStore();
  const r = await sh(["git", "status", "--porcelain=v2", "--branch"], { cwd: repo || run?.ctx?.repo });
  const st = { branch: "", upstream: "", ahead: 0, behind: 0, files: [] };
  for (const l of r.out.split("\n")) {
    if (l.startsWith("# branch.head ")) st.branch = l.slice(14);
    else if (l.startsWith("# branch.upstream ")) st.upstream = l.slice(18);
    else if (l.startsWith("# branch.ab ")) {
      const [a, b] = l.slice(12).split(" ");
      st.ahead = Math.abs(parseInt(a, 10));
      st.behind = Math.abs(parseInt(b, 10));
    } else if (l.startsWith("1 ") || l.startsWith("2 ")) {
      const f = l.split(" ");
      st.files.push({ path: f.slice(l.startsWith("1 ") ? 8 : 9).join(" ").split("\t")[0], status: f[1], staged: f[1][0] !== ".", untracked: false });
    } else if (l.startsWith("? ")) st.files.push({ path: l.slice(2), status: "??", staged: false, untracked: true });
  }
  return st;
}

const hop = {
  apiVersion: API_VERSION,
  ...register,
  // UI
  ask: (title, opts = {}) => call("ask", { title, initial: opts.initial ?? "", hint: opts.hint ?? "" }),
  confirm: (question) => call("confirm", { question }),
  pick: (title, items) =>
    call("pick", {
      title,
      items: items.map((x) => (typeof x === "object" ? { label: String(x.label), description: String(x.description ?? ""), value: x.value ?? x.label } : { label: String(x), value: x })),
    }),
  notify: (text, opts = {}) => call("notify", { text: String(text), error: !!opts.error }),
  progress: (done, total, label) => call("progress", { done, total, label }),
  open: (target) => call("open", { target: String(target) }),
  edit: (file, line = 1) => call("edit", { path: String(file), line }),
  copy: (text) => call("copy", { text: String(text) }),
  cd: (dir) => call("cd", { path: String(dir) }),
  refresh: (repo) => call("refresh", { repo: repo || "" }),
  terminal: (cmd, opts = {}) => call("terminal", { cmd: Array.isArray(cmd) ? cmd : ["sh", "-c", cmd], cwd: opts.cwd || "" }),
  // in Node
  sh,
  git: (args, opts) => sh(["git", ...args], opts),
  each,
  status,
  quote,
  path,
};
globalThis.hop = hop;

// ---- loading ----

function entries() {
  if (!fs.existsSync(dir)) return [];
  const out = [];
  for (const name of fs.readdirSync(dir).sort()) {
    if (name.startsWith(".") || name.startsWith("_") || name === "node_modules" || name.endsWith(".d.ts")) continue;
    const full = path.join(dir, name);
    const st = fs.statSync(full);
    if (st.isFile() && /\.(mjs|js)$/.test(name)) out.push([name, full]);
    else if (st.isDirectory()) {
      for (const idx of ["index.mjs", "index.js"]) {
        if (fs.existsSync(path.join(full, idx))) {
          out.push([name, path.join(full, idx)]);
          break;
        }
      }
    }
  }
  return out;
}

function where(err, file) {
  const stack = String(err?.stack || "");
  // Files load with a ?t= query (for reloads), which sits before :line.
  const m = stack.match(new RegExp(`${file.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}(?:\\?[^:\\s]*)?:(\\d+)`));
  return m ? ` (line ${m[1]})` : "";
}

async function load() {
  for (const [name, file] of entries()) {
    currentFile = name;
    try {
      const mod = await import(pathToFileURL(file).href + `?t=${Date.now()}`);
      const fn = mod.default ?? mod.register;
      if (typeof fn === "function") await fn(hop);
    } catch (e) {
      errors.push({ file: name, message: (e?.message || String(e)) + where(e, path.basename(file)) });
    }
  }
  currentFile = "";
}

// ---- requests from hop ----

const withBudget = (p) => Promise.race([Promise.resolve(p), new Promise((r) => setTimeout(() => r(undefined), WHEN_BUDGET))]);

function describe(id, s, ctx) {
  let confirm = "";
  try {
    confirm = typeof s.confirm === "function" ? String(s.confirm(ctx) || "") : String(s.confirm || "");
  } catch {}
  return { id, name: s.name, category: s.category, where: s.where, output: s.output, confirm, key: s.key || "", file: s.file };
}

async function list(ctx) {
  const visible = [];
  await Promise.all(
    [...commands].map(async ([id, s]) => {
      let ok = true;
      if (typeof s.when === "function") {
        try {
          const v = await withBudget(s.when(ctx));
          ok = v === undefined ? true : !!v;
        } catch {
          ok = true;
        }
      }
      if (ok) visible.push(describe(id, s, ctx));
    }),
  );
  provided = new Map();
  for (const p of providers) {
    let list = [];
    try {
      list = (await withBudget(p.fn(ctx))) || [];
    } catch (e) {
      errors.push({ file: p.file, message: e.message });
    }
    list.forEach((spec, i) => {
      try {
        const s = normalise(spec, p.defaults);
        s.file = p.file;
        const id = `${p.id}#${i}:${s.name}`;
        provided.set(id, s);
        visible.push(describe(id, s, ctx));
      } catch (e) {
        errors.push({ file: p.file, message: e.message });
      }
    });
  }
  // Keep the order commands were registered in.
  const order = new Map([...commands.keys(), ...provided.keys()].map((k, i) => [k, i]));
  visible.sort((a, b) => order.get(a.id) - order.get(b.id));
  return visible;
}

async function runCommand(msg) {
  const s = commands.get(msg.command) || provided.get(msg.command);
  if (!s) return send({ id: msg.id, error: "this command is gone; reload commands" });
  const ac = new AbortController();
  runs.set(msg.run, ac);
  try {
    await store.run({ runId: msg.run, ctx: msg.ctx, signal: ac.signal }, () => s.run(msg.ctx, { signal: ac.signal }));
    send({ id: msg.id, result: { ok: true } });
  } catch (e) {
    const text = ac.signal.aborted ? "stopped" : (e?.message || String(e)) + where(e, s.file);
    send({ id: msg.id, error: `${s.file}: ${text}` });
  } finally {
    runs.delete(msg.run);
  }
}

readline.createInterface({ input: fs.createReadStream(null, { fd: 4 }) }).on("line", async (line) => {
  let msg;
  try {
    msg = JSON.parse(line);
  } catch {
    return;
  }
  if (msg.cid != null) {
    const resolve = pending.get(msg.cid);
    pending.delete(msg.cid);
    if (resolve) resolve(msg.result ?? null);
    return;
  }
  switch (msg.method) {
    case "list": {
      const before = errors.length;
      const result = await list(msg.ctx || {});
      send({ id: msg.id, result: { commands: result, errors: errors.slice(before) } });
      break;
    }
    case "run":
      runCommand(msg);
      break;
    case "cancel":
      runs.get(msg.run)?.abort();
      break;
  }
});

process.on("unhandledRejection", (e) => console.error("unhandled:", e));
await load();
send({ type: "ready", apiVersion: API_VERSION, node: process.version, errors });

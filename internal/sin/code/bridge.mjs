// sin's script bridge. It runs in the session's shelf pane, connects to the
// socket sin serves, and runs one job at a time: sin writes {script, nonce},
// the bridge writes {ok, stdout, result, error}, and a tool call is a second
// line pair inside the job.

import net from "node:net";
import { writeFile } from "node:fs/promises";

const AsyncFunction = (async () => {}).constructor;

// opts reads the launcher's flags: --socket, --nonce and --ready.
function opts(argv) {
  const out = {};
  for (let i = 0; i + 1 < argv.length; i += 2) {
    out[argv[i].replace(/^--/, "")] = argv[i + 1];
  }
  for (const key of ["socket", "nonce", "ready"]) {
    if (!out[key]) {
      throw new Error(`bridge: --${key} is required`);
    }
  }
  return out;
}

// reader turns one socket into newline-delimited JSON frames. It hands out
// promises, so a job reads its next frame without a callback.
function reader(socket) {
  let buf = "";
  let pending = null;
  const flush = () => {
    if (!pending) {
      return;
    }
    const end = buf.indexOf("\n");
    if (end < 0) {
      return;
    }
    const line = buf.slice(0, end);
    buf = buf.slice(end + 1);
    const { resolve } = pending;
    pending = null;
    resolve(line);
  };
  const fail = (err) => {
    if (!pending) {
      return;
    }
    const { reject } = pending;
    pending = null;
    reject(err);
  };
  socket.setEncoding("utf8");
  socket.on("data", (chunk) => {
    buf += chunk;
    flush();
  });
  socket.on("error", fail);
  socket.on("close", () => fail(new Error("bridge: the socket closed")));
  return () =>
    new Promise((resolve, reject) => {
      pending = { resolve, reject };
      flush();
    });
}

// writeLine sends one frame and waits for the bytes to leave.
function writeLine(socket, value) {
  return new Promise((resolve, reject) => {
    socket.write(JSON.stringify(value) + "\n", (err) => (err ? reject(err) : resolve()));
  });
}

// connect opens the socket, with the error listener replaced by the promise so
// a missing socket is a rejection, not an unhandled event.
function connect(path) {
  return new Promise((resolve, reject) => {
    const socket = net.createConnection(path);
    const once = (err) => {
      socket.destroy();
      reject(err);
    };
    socket.once("error", once);
    socket.once("connect", () => {
      socket.removeListener("error", once);
      resolve(socket);
    });
  });
}

// connectLoop waits for sin to serve the next job. sin listens only while a
// script runs, so between jobs the socket is absent.
async function connectLoop(path) {
  for (;;) {
    try {
      return await connect(path);
    } catch {
      await new Promise((resolve) => setTimeout(resolve, 100));
    }
  }
}

// caller is the sandbox's door to sin: one frame out with its own id, one reply
// in, and an error frame becomes a thrown error inside the script.
function caller(socket, next) {
  const ids = { seq: 0 };
  return async (frame) => {
    const id = ++ids.seq;
    await writeLine(socket, { id, ...frame });
    const reply = JSON.parse(await next());
    if (reply.id !== id) {
      throw new Error(`bridge: the reply carried id ${reply.id}, want ${id}`);
    }
    if (reply.error) {
      throw new Error(reply.error);
    }
    return reply.content;
  };
}

// text and image build the content a script returns: the tool result keeps the
// text, and names an image rather than carrying its bytes.
function text(value) {
  return { text: value === undefined ? "" : String(value) };
}

function image(mime, base64) {
  return { image: { mime: String(mime), data: String(base64) } };
}

// searchTools reads the deferred catalog, and describeTool reads one tool of the
// same catalog, plus its schema.
async function searchTools(socket, next, query, opts) {
  const call = caller(socket, next);
  const limit = opts && opts.limit ? opts.limit : 0;
  return JSON.parse(await call({ catalog: "search", query: String(query), limit }));
}

async function describeTool(socket, next, name) {
  const call = caller(socket, next);
  return JSON.parse(await call({ catalog: "describe", query: String(name) }));
}

// runJob runs one script as the body of an async function, with console.log
// collected into stdout and the resolved value as the result.
async function runJob(socket, next, script) {
  const printed = [];
  const saved = console.log;
  console.log = (...parts) => {
    printed.push(parts.map((part) => String(part)).join(" "));
  };
  try {
    const call = caller(socket, next);
    const allTools = JSON.parse(await call({ catalog: "all" }));
    const tools = new Proxy(
      {},
      {
        get(_target, name) {
          if (typeof name !== "string") {
            return undefined;
          }
          return async (args) => call({ tool: name, args: args === undefined ? {} : args });
        },
      },
    );
    const run = new AsyncFunction(
      "tools",
      "searchTools",
      "describeTool",
      "ALL_TOOLS",
      "text",
      "image",
      script,
    );
    const value = await run(
      tools,
      (query, opts) => searchTools(socket, next, query, opts),
      (name) => describeTool(socket, next, name),
      allTools,
      text,
      image,
    );
    return { ok: true, stdout: printed.join("\n"), result: value === undefined ? null : value, error: "" };
  } catch (err) {
    return { ok: false, stdout: printed.join("\n"), result: null, error: String(err && err.message ? err.message : err) };
  } finally {
    console.log = saved;
  }
}

// answer is the reply for one request: a wrong nonce runs nothing.
async function answer(socket, next, req, want) {
  if (req.nonce !== want) {
    return { ok: false, stdout: "", result: null, error: "nonce" };
  }
  if (typeof req.script !== "string" || req.script.trim() === "") {
    return { ok: false, stdout: "", result: null, error: "script is empty" };
  }
  return runJob(socket, next, req.script);
}

async function main() {
  const config = opts(process.argv.slice(2));
  await writeFile(config.ready, String(process.pid));
  for (;;) {
    let socket;
    try {
      socket = await connectLoop(config.socket);
    } catch {
      continue;
    }
    const next = reader(socket);
    let reply;
    try {
      reply = await answer(socket, next, JSON.parse(await next()), config.nonce);
    } catch (err) {
      reply = { ok: false, stdout: "", result: null, error: String(err && err.message ? err.message : err) };
    }
    try {
      await writeLine(socket, reply);
    } catch {
      // A job whose socket closed is already lost; the next job starts clean.
    }
    socket.end();
  }
}

main().catch((err) => {
  console.error("bridge:", err && err.stack ? err.stack : err);
  process.exit(1);
});

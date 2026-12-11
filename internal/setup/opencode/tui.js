// tmux-agents bridge for OpenCode 2.5+.
//
// Forwards OpenCode's session events to `tmux-agents hook opencode <event>`,
// which updates the runtime state for the tmux pane the agent runs in.
// Installed via `tmux-agents setup opencode --install`.
//
// Runs inside OpenCode's terminal UI (not the shared server) so each TUI has
// its own $TMUX_PANE and reports only the sessions it owns.

import { spawn } from "node:child_process";

const HOOK_CMD = process.env.TMUX_AGENTS_BIN || "tmux-agents";
const HOOK_TIMEOUT_MS = 10_000;
let chain = Promise.resolve();

const runHook = (eventName, payload) =>
  new Promise((done) => {
    let child;
    try {
      child = spawn(HOOK_CMD, ["hook", "opencode", eventName], {
        stdio: ["pipe", "ignore", "ignore"],
      });
    } catch {
      done();
      return;
    }
    const timer = setTimeout(() => {
      try {
        child.kill("SIGKILL");
      } catch {}
      done();
    }, HOOK_TIMEOUT_MS);
    timer.unref?.();
    const finish = () => {
      clearTimeout(timer);
      done();
    };
    child.on("error", finish);
    child.on("exit", finish);
    child.stdin?.on("error", () => {});
    try {
      child.stdin?.end(JSON.stringify(payload));
    } catch {}
  });

const hook = (eventName, payload) => {
  chain = chain.then(() => runHook(eventName, payload)).catch(() => {});
};

const errorMessage = (err) => {
  if (!err) return "";
  if (typeof err === "string") return err;
  if (typeof err === "object") {
    for (const key of ["message", "type", "name"]) {
      if (typeof err[key] === "string" && err[key]) return err[key];
    }
    return JSON.stringify(err);
  }
  return String(err);
};

const contentText = (content) => {
  if (!Array.isArray(content)) return "";
  return content
    .filter((block) => block?.type === "text" && typeof block.text === "string")
    .map((block) => block.text)
    .join("\n");
};

const attempt = (fn) => {
  try {
    return fn();
  } catch {
    return undefined;
  }
};

const firstString = (...values) =>
  values.find((value) => typeof value === "string" && value) ?? "";

const ROUTE_POLL_MS = 250;
const EARLY_MAX = 32;
const MAX_DEPTH = 8;
const noop = async () => {};

async function setup(ctx) {
  if (typeof ctx?.ui?.router?.current !== "function") return noop;
  if (typeof ctx?.data?.listen !== "function") return noop;
  if (!process.env.TMUX_PANE) return noop;

  const store = ctx.data.session ?? {};
  const parents = new Map();

  const rootOf = (id) => {
    const known = attempt(() => store.root?.(id));
    if (typeof known === "string" && known) return known;
    let current = id;
    for (let depth = 0; depth < MAX_DEPTH && parents.has(current); depth += 1) {
      current = parents.get(current);
    }
    return current;
  };
  const isRunning = (root) => {
    const family = attempt(() => store.family?.(root)) ?? [];
    return [root, ...family].some((id) => attempt(() => store.status?.(id)) === "running");
  };
  const cwdOf = (root) => {
    const info = root ? attempt(() => store.get?.(root)) : undefined;
    const location = attempt(() => ctx.location);
    return firstString(
      info?.location?.directory,
      info?.directory,
      location?.directory,
      typeof location === "string" ? location : "",
      process.cwd(),
    );
  };
  const shownRoot = () => {
    const route = attempt(() => ctx.ui.router.current());
    return route?.type === "session" && typeof route.sessionID === "string"
      ? rootOf(route.sessionID)
      : "";
  };
  const base = (root) => ({ cwd: cwdOf(root), session_id: root });

  const owned = new Set();
  const early = new Map();
  const tools = new Map();
  let shown;

  const remember = (root, update) => {
    const seen = { ...(early.get(root) ?? {}), ...update };
    early.delete(root);
    early.set(root, seen);
    if (early.size > EARLY_MAX) early.delete(early.keys().next().value);
  };

  const claim = (root) => {
    if (owned.has(root)) return;
    const busyElsewhere = [...owned].some(isRunning);
    owned.add(root);
    const seen = early.get(root);
    early.delete(root);
    if (!busyElsewhere) {
      hook("session-start", { ...base(root), source: seen?.created ? "startup" : "resume" });
    }
    if (seen?.prompt !== undefined || isRunning(root)) {
      hook("user-prompt-submit", { ...base(root), prompt: seen?.prompt ?? "" });
    }
  };

  const checkShown = () => {
    const root = shownRoot();
    if (root === shown) return;
    shown = root;
    for (const old of [...owned]) {
      if (old !== root && !isRunning(old)) owned.delete(old);
    }
    if (root) claim(root);
  };

  const release = (root) => {
    const current = shownRoot();
    if (root === current) return;
    owned.delete(root);
    if (current && owned.has(current) && ![...owned].some(isRunning)) {
      hook("session-start", { ...base(current), source: "resume" });
    }
  };

  const onEvent = (type, data) => {
    if (!data || typeof data !== "object") return;
    const id = type === "form.created" ? data.form?.sessionID : data.sessionID;
    if (typeof id !== "string" || !id) return;

    if (type === "session.created") {
      if (typeof data.parentID === "string" && data.parentID) {
        parents.set(id, data.parentID);
      } else {
        remember(id, { created: true });
        checkShown();
      }
      return;
    }
    if (type === "session.deleted") {
      owned.delete(id);
      early.delete(id);
      parents.delete(id);
      return;
    }

    const root = rootOf(id);
    if (!owned.has(root)) {
      if (type === "session.inbox.enqueued" && id === root && data.item?.type === "user") {
        const text = data.item.payload?.text;
        remember(root, { prompt: typeof text === "string" ? text : "" });
      }
      checkShown();
      if (!owned.has(root) || type === "session.inbox.enqueued") return;
    }

    switch (type) {
      case "session.inbox.enqueued": {
        const item = data.item;
        if (id === root && item?.type === "user") {
          const text = item.payload?.text;
          hook("user-prompt-submit", { ...base(root), prompt: typeof text === "string" ? text : "" });
        }
        return;
      }
      case "session.execution.started":
        if (id === root) hook("user-prompt-submit", { ...base(root), prompt: "" });
        return;
      case "session.execution.succeeded":
      case "session.execution.interrupted":
        if (id === root) {
          hook("stop", { ...base(root), last_message: "" });
          release(root);
        }
        return;
      case "session.execution.failed":
        if (id === root) {
          hook("stop-failure", {
            ...base(root),
            error: errorMessage(data.error) || "session.execution.failed",
          });
          release(root);
        }
        return;
      case "permission.asked":
        hook("notification", { ...base(root), wait_reason: "permission_prompt" });
        return;
      case "form.created":
        hook("notification", { ...base(root), wait_reason: "elicitation_dialog" });
        return;
      case "session.tool.input.started":
        if (data.id) tools.set(data.id, { name: data.name ?? "", input: {} });
        return;
      case "session.tool.called": {
        const call = tools.get(data.id);
        if (call) call.input = data.input ?? {};
        return;
      }
      case "session.tool.success":
      case "session.tool.failed": {
        const call = tools.get(data.id);
        tools.delete(data.id);
        if (!call?.name) return;
        hook("activity-log", {
          ...base(root),
          tool_name: call.name,
          tool_input: call.input,
          tool_response: {
            output: contentText(data.content),
            error: type === "session.tool.failed" ? errorMessage(data.error) : "",
            metadata: data.metadata ?? null,
          },
        });
        return;
      }
    }
  };

  const unsubscribe = ctx.data.listen(({ details } = {}) => {
    try {
      if (details && typeof details.type === "string") onEvent(details.type, details.data);
    } catch {}
  });
  const poll = setInterval(() => {
    try {
      checkShown();
    } catch {}
  }, ROUTE_POLL_MS);
  poll.unref?.();

  shown = shownRoot();
  if (shown) claim(shown);
  else hook("session-start", { cwd: cwdOf(""), session_id: "", source: "startup" });

  return async () => {
    clearInterval(poll);
    if (typeof unsubscribe === "function") attempt(unsubscribe);
  };
}

export default { id: "tmux-agents", setup };

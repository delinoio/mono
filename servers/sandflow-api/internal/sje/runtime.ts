// SPDX-License-Identifier: FSL-1.1-ALv2

// SJE drains the job queue before it exits. A new operation leaves its
// promise pending. Every branch that reaches a suspension emits its call
// in order, including branches of Promise.all.
const __sandflowEmit = console.log.bind(console);
const __sandflowJournal = (value) =>
  __sandflowEmit("sandflow:" + JSON.stringify(value));
let __sandflowOrdinal = 0;
const __sandflowBatch = [];

function __sandflowCall(kind, name, payload, options = {}) {
  const ordinal = ++__sandflowOrdinal;
  const { retries = 0, group = "", parent = 0 } = options;
  __sandflowJournal({
    step: { ordinal, kind, name, payload, retries, group, parent },
  });
  const previous = __sandflowData.history[ordinal - 1];
  if (!previous) return new Promise(() => {});
  // A sibling may need several microtasks to reach its first SDK call.
  // Releasing a result sooner could move the next call ahead of that sibling.
  return new Promise((resolve) => {
    __sandflowBatch.push(() => resolve(previous.result));
    if (!previous.moreInBatch) {
      const batch = __sandflowBatch.splice(0);
      queueMicrotask(() => batch.forEach((finish) => finish()));
    }
  });
}

function command(name, command, options) {
  return __sandflowCall("command", name, { command }, options);
}

function agent(name, prompt, options) {
  return __sandflowCall("agent", name, { prompt }, options);
}

function sleep(ms, options) {
  return __sandflowCall("sleep", "Sleep", { ms }, options);
}

function waitForEvent(event, options) {
  return __sandflowCall("event", event, { event }, options);
}

function approval(name, prompt, options) {
  return __sandflowCall("approval", name, { prompt }, options);
}

async function __sandflowRun(workflow) {
  try {
    const output = await workflow(__sandflowData.input);
    __sandflowJournal({ output: output === undefined ? null : output });
  } catch {
    // A failure must invalidate any operations emitted earlier in the turn.
    __sandflowEmit("failed");
  }
}

// Keep accidental use of host time or random state out of control flow.
// The sandbox and the service's journal validation are the trust boundary.
function __sandflowNondeterministic() {
  throw new Error("Use workflow input or a recorded operation instead");
}
Math.random = __sandflowNondeterministic;
globalThis.Date = __sandflowNondeterministic;
console.log = () => {};

const sand = {
  devices(options) {
    return __sandflowCall("devices_list", "sand.devices", {}, options);
  },
  provision(spec, options) {
    return __sandflowCall("sandbox_provision", "sand.provision", spec, options);
  },
  exec(sandboxId, argv, execOptions = {}, options) {
    return __sandflowCall(
      "sandbox_exec",
      "sand.exec",
      { ...execOptions, sandboxId, argv },
      options,
    );
  },
  readFile(sandboxId, path, options) {
    return __sandflowCall(
      "sandbox_read_file",
      "sand.readFile",
      { sandboxId, path },
      options,
    );
  },
  writeFile(sandboxId, path, content, fileOptions = {}, options) {
    return __sandflowCall(
      "sandbox_write_file",
      "sand.writeFile",
      { ...fileOptions, sandboxId, path, content },
      options,
    );
  },
  snapshot(sandboxId, options) {
    return __sandflowCall(
      "sandbox_snapshot",
      "sand.snapshot",
      { sandboxId },
      options,
    );
  },
  pause(sandboxId, options) {
    return __sandflowCall(
      "sandbox_pause",
      "sand.pause",
      { sandboxId },
      options,
    );
  },
  resume(sandboxId, options) {
    return __sandflowCall(
      "sandbox_resume",
      "sand.resume",
      { sandboxId },
      options,
    );
  },
  release(sandboxId, options) {
    return __sandflowCall(
      "sandbox_release",
      "sand.release",
      { sandboxId },
      options,
    );
  },
};

const crew = {
  run(spec, options) {
    return __sandflowCall(
      "agent",
      spec.label || "crew.run",
      { ...spec, crew: true },
      options,
    );
  },
  attach(sandboxId, spec, options) {
    return crew.run({ ...spec, existingSandboxId: sandboxId }, options);
  },
  send(sessionId, text, options) {
    return __sandflowCall(
      "crew_send",
      "crew.send",
      { sessionId, text },
      options,
    );
  },
};

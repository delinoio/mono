// SPDX-License-Identifier: Apache-2.0
"use strict";

// Workaround: the `turbo` npm wrapper creates the native Turbo process before
// it registers its SIGTERM and SIGHUP relays. A signal in that interval
// terminates the wrapper and leaves native Turbo and its tasks running. The
// root launcher preloads this file into the wrapper, so a listener already
// exists. Node then delivers the signal after the wrapper's synchronous code,
// to the wrapper's own relay. Applies to POSIX signals of the root `pnpm dev`
// launcher only. Remove it when the wrapper registers its relays before it
// creates the native process.
for (const signal of ["SIGTERM", "SIGHUP"]) {
  const hold = () => {
    if (process.listenerCount(signal) > 1) return;
    // Nothing relays this signal, so give it back its default action.
    process.off(signal, hold);
    process.kill(process.pid, signal);
  };
  process.on(signal, hold);
  const release = (event) => {
    if (event !== signal) return;
    process.off("newListener", release);
    // The wrapper raises the signal on itself after its native process ends.
    // Leave only its own listener, so that it can remove it and terminate.
    // The next tick runs after the new listener exists and before Node
    // delivers a signal.
    process.nextTick(() => process.off(signal, hold));
  };
  process.on("newListener", release);
}

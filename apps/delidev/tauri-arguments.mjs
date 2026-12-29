// SPDX-License-Identifier: Apache-2.0

export function tauriCommandIndex(args) {
  const forwardedIndex = args.indexOf("--");
  const commandArgs =
    forwardedIndex === -1 ? args : args.slice(0, forwardedIndex);
  return commandArgs.findIndex((arg) => !arg.startsWith("-"));
}

export function requestedTarget(args) {
  const forwardedIndex = args.indexOf("--");
  const options = forwardedIndex === -1 ? args : args.slice(0, forwardedIndex);
  for (const [index, option] of options.entries()) {
    const target = /^(?:--target(?:=(.*))?|-[dv]*t(?:=?(.*))?)$/.exec(option);
    if (target) return (target[1] ?? target[2]) || options[index + 1];
  }
}

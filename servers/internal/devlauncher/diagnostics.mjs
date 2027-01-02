// SPDX-License-Identifier: FSL-1.1-ALv2

// Renders the CLI diagnostics of the supervised development launchers. Each
// record stays JSON so its event identifier and fields remain stable, and the
// line receives an ANSI SGR color by default. A non-empty NO_COLOR turns the
// styling off (https://no-color.org); an empty NO_COLOR counts as unset.
const Reset = "\x1b[0m";
const Warning = "\x1b[33m";
const Error = "\x1b[31m";

function eventColor(event) {
  return /_dev_(?:skipped|signal)$/.test(event) ? Warning : Error;
}

// Returns the JSON record with ANSI styling unless NO_COLOR is non-empty.
// `env` defaults to the process environment; tests pass an explicit object.
export function renderDiagnostic(record, env = process.env) {
  const json = JSON.stringify(record);
  if (env.NO_COLOR) return json;
  const event = String(record?.event ?? "");
  return `${eventColor(event)}${json}${Reset}`;
}

// Writes one diagnostic record to standard error, the destination of the
// launcher's own diagnostics.
export function writeDiagnostic(record) {
  console.error(renderDiagnostic(record));
}

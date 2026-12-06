// SPDX-License-Identifier: Apache-2.0
//
// Fixtures for the container name and network alias that `vps-deploy.sh`
// gives to every replacement. Unlike the stub in `deploy-scripts.test.mjs`,
// the `docker` stub here keeps the containers between invocations and rejects
// a duplicate container name like Docker does, so a test can run deployments
// one after another within the same clock second.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  chmodSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { deadlineSkipReason } from "./fixture-deadline.mjs";
import { pythonSkipReason } from "./fixture-python.mjs";

const root = fileURLToPath(new URL("../..", import.meta.url));
const vpsDeploy = join(root, "scripts/ci/vps-deploy.sh");
const script = readFileSync(vpsDeploy, "utf8");

// The script needs Bash 4.4 or newer and util-linux `flock`; macOS ships
// Bash 3.2, and Windows has neither.
const bashVersion = spawnSync(
  "bash",
  ["-c", 'echo "${BASH_VERSINFO[0]} ${BASH_VERSINFO[1]}"'],
  { encoding: "utf8" },
)
  .stdout?.trim()
  .split(" ")
  .map(Number) ?? [0, 0];
const hasFlock = spawnSync("sh", ["-c", "command -v flock"]).status === 0;
function skipReason() {
  if (process.platform === "win32") return "the deploy scripts run on Linux";
  if (!hasFlock) return "flock is not installed";
  const python = pythonSkipReason();
  if (python) return python;
  if (bashVersion[0] < 4 || (bashVersion[0] === 4 && bashVersion[1] < 4)) {
    return `the deploy scripts need Bash 4.4 or newer, found ${bashVersion.join(".")}`;
  }
  return deadlineSkipReason();
}
const skip = skipReason();

// A 64-digit digest whose first and last 12 digits differ: the script names a
// container after the last 12 digits, so a test that repeats one digit could
// not tell the suffix from the prefix. `char` makes each image's digest unique.
const digestImage = (char) =>
  `ghcr.io/delinoio/mono/api@sha256:${`${char}1`.repeat(6)}${"0".repeat(40)}${`2${char}`.repeat(6)}`;
const digestPrefix = (reference) => reference.split(":").at(-1).slice(0, 12);
const digestSuffix = (reference) => reference.slice(-12);
const image = digestImage("e");
const imageSuffix = digestSuffix(image);
const olderImage = digestImage("c");
const oldestImage = digestImage("b");
const frozenSecond = "20261122010101";
const uuidA = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b";
const uuidB = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5c";
const compact = (uuid) => uuid.replaceAll("-", "");
const udpPorts = "3478,5349";
assert.notEqual(digestPrefix(image), imageSuffix);
assert.equal(imageSuffix, "2e2e2e2e2e2e");
const dnsLabel = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;

function scratch(t) {
  const dir = mkdtempSync(join(tmpdir(), "vps-naming-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  return dir;
}

function shellStub(bin, name, body) {
  const file = join(bin, name);
  writeFileSync(
    file,
    `#!/usr/bin/env bash\necho "${name} $*" >> "$STUB_DIR/calls.log"\n${body}\n`,
  );
  chmodSync(file, 0o755);
}

// `docker` stub that keeps one line per container in `containers`:
// `<id> <name> <service label> <image> [<alias>]`. It supports exactly the commands that
// the deploy script runs. `docker run` and `docker create` fail with the
// message of the Docker daemon when the name is taken, and nothing else
// changes. Like Docker, `docker create` leaves a container in the `created`
// state, and only `docker run` or `docker start` makes it `running`; the ids
// of the unstarted containers are in `created`. `STUB_RM_FAIL` lists the targets that a plain `docker rm` fails for.
const dockerBody = `
containers="$STUB_DIR/containers"
created="$STUB_DIR/created"
touch "$containers" "$created"
find_by() { # <name or id> -> prints the matching line
  awk -v key="$1" '$1 == key || $2 == key' "$containers"
}
case "$1" in
  ps)
    if [[ "$*" == *"--filter name="* ]]; then
      all="$*"; name="\${all#*--filter name=^/}"; name="\${name%%\\$*}"
      awk -v key="$name" '$2 == key { print $1 }' "$containers"
    else
      all="$*"; service="\${all#*--filter label=io.delino.service=}"; service="\${service%% *}"
      awk -v key="$service" '$3 == key { print $1 }' "$containers"
    fi ;;
  network)
    [[ "$2" == inspect ]] || exit 1
    [[ "\${STUB_NETWORK_INSPECT_FAIL:-}" != 1 ]] || exit 1
    awk '{ print $1 }' "$containers" ;;
  inspect)
    if [[ "$2" == --type && "$3" == container ]]; then
      [[ "\${STUB_ALIAS_INSPECT_FAIL:-}" != 1 ]] || exit 1
      # Both the JSON array and the \`--format '{{json .}}'\` lines come from one
      # converter. \`$STUB_DIR/dns-names\` holds \`<container name> <DNS name>...\`
      # lines for hostnames that a container has only as endpoint DNS names.
      # Like Docker, the DNS names of an endpoint are the container name, the
      # short id, the aliases and those extra names; \`STUB_NO_DNSNAMES=1\` omits
      # the field as a Docker version without it does.
      if [[ "$4" != --format ]]; then mode=array; shift 3; else mode=lines; shift 5; fi
      for id in "$@"; do find_by "$id"; done |
        MODE="$mode" DNS_FILE="$STUB_DIR/dns-names" python3 -c '
import json
import os
import sys
extra = {}
if os.path.exists(os.environ["DNS_FILE"]):
    for line in open(os.environ["DNS_FILE"]):
        name, *names = line.split()
        extra[name] = names
containers = []
for line in sys.stdin:
    id, name, service, image, *aliases = line.split()
    endpoint = {"Aliases": aliases}
    if os.environ.get("STUB_NO_DNSNAMES") != "1":
        endpoint["DNSNames"] = [name, id[:12], *aliases, *extra.get(name, [])]
    containers.append({
        "Id": id,
        "Name": "/" + name,
        "Config": {
            "Image": image,
            "Labels": {"io.delino.service": service, "io.delino.env-snapshot": "none"},
        },
        "NetworkSettings": {"Networks": {"delino": endpoint}},
    })
if os.environ["MODE"] == "array":
    print(json.dumps(containers))
else:
    for container in containers:
        print(json.dumps(container))
'
      exit 0
    fi
    case "$3" in
      *State.Status*)
        id="$(find_by "$4" | awk '{ print $1 }')"
        if grep -qx "$id" "$created"; then echo created; else echo running; fi ;;
      *Config.Image*) find_by "$4" | awk '{ print $4 }' ;;
      *) echo 172.18.0.5 ;;
    esac ;;
  run|create)
    name=""; service=""; alias=""; args=("$@")
    for ((i = 0; i < \${#args[@]}; i++)); do
      case "\${args[i]}" in
        --name) name="\${args[i+1]}" ;;
        --network-alias) alias="\${args[i+1]}" ;;
        io.delino.service=*) service="\${args[i]#io.delino.service=}" ;;
      esac
    done
    if [[ -n "$(find_by "$name")" ]]; then
      echo "docker: Error response from daemon: Conflict. The container name \\"/$name\\" is already in use." >&2
      exit 125
    fi
    count=$(( $(cat "$STUB_DIR/counter" 2> /dev/null || echo 0) + 1 ))
    echo "$count" > "$STUB_DIR/counter"
    echo "new$count $name $service \${args[\${#args[@]}-1]} $alias" >> "$containers"
    [[ "$1" != create ]] || echo "new$count" >> "$created"
    echo "new$count" ;;
  start)
    id="$(find_by "$2" | awk '{ print $1 }')"
    [[ -n "$id" ]] || exit 1
    grep -vx "$id" "$created" > "$created.tmp" || true
    mv "$created.tmp" "$created"
    echo "$2" ;;
  exec)
    active="$STUB_DIR/active-caddy.json"
    if [[ "$2" == -i ]]; then
      cat > "$active"
      printf '%s' 200
    elif [[ "$3" == caddy && "$4" == adapt ]]; then
      awk '/^[a-z0-9.-]+ [{]$/ { host = $1 } /reverse_proxy / { print host, $2 }' "$VPS_ROOT"/caddy/sites/*.caddy |
        python3 -c '
import json
import sys
routes = []
for line in sys.stdin:
    host, dial = line.split()
    proxy = {"handler": "reverse_proxy", "upstreams": [{"dial": dial}]}
    subroute = {"handler": "subroute", "routes": [{"handle": [proxy]}]}
    routes.append({"match": [{"host": [host]}], "handle": [subroute]})
print(json.dumps({"apps": {"http": {"servers": {"srv0": {"routes": routes}}}}}))
'
    else
      cat "$active"
      if [[ "$*" == *'%header{etag}'* ]]; then
        printf '\\n%s' '"/config/ abcd"'
      fi
    fi ;;
  rm)
    force=""; target="$2"
    if [[ "$2" == --force ]]; then force=1; target="$3"; fi
    [[ -n "$force" || " \${STUB_RM_FAIL:-} " != *" $target "* ]] || exit 1
    line="$(find_by "$target")"
    if [[ -z "$line" ]]; then [[ -n "$force" ]] || exit 1; exit 0; fi
    awk -v key="$target" '!($1 == key || $2 == key)' "$containers" > "$containers.tmp"
    mv "$containers.tmp" "$containers" ;;
  logs) echo "server log line" ;;
esac`;

// Prepares a VPS root with the env files of `services` and an optional
// serving container, route and state for `api`.
function setup(t, { services = ["api"], serving = false, route, state } = {}) {
  const dir = scratch(t);
  const bin = join(dir, "bin");
  const deployRoot = join(dir, "srv");
  mkdirSync(bin);
  mkdirSync(join(deployRoot, "env"), { recursive: true });
  mkdirSync(join(deployRoot, "caddy", "sites"), { recursive: true });
  mkdirSync(join(deployRoot, "state"), { recursive: true });
  writeFileSync(join(dir, "calls.log"), "");
  writeFileSync(join(dir, "containers"), "");
  writeFileSync(join(dir, "active-caddy.json"), "{}");
  for (const service of services) {
    writeFileSync(
      join(deployRoot, "env", `${service}.env`),
      "LOG_LEVEL=info\n",
    );
  }
  if (serving) {
    writeFileSync(
      join(dir, "containers"),
      `old1 api-serving api ${olderImage}\n`,
    );
  }
  if (route !== undefined) {
    writeFileSync(join(deployRoot, "caddy", "sites", "api.caddy"), route);
  }
  if (state !== undefined) {
    writeFileSync(join(deployRoot, "state", "api.current"), state);
  }
  shellStub(bin, "docker", dockerBody);
  shellStub(bin, "curl", 'printf "%s" 200');
  shellStub(bin, "date", `echo ${frozenSecond}`);
  const read = (path) => {
    try {
      return readFileSync(join(deployRoot, path), "utf8");
    } catch {
      return undefined;
    }
  };
  const containers = () =>
    readFileSync(join(dir, "containers"), "utf8")
      .trim()
      .split("\n")
      .filter(Boolean)
      .map((line) => {
        const [id, name, service, containerImage] = line.split(" ");
        return { id, name, service, image: containerImage };
      });
  const calls = () =>
    readFileSync(join(dir, "calls.log"), "utf8").trim().split("\n");
  return { dir, bin, deployRoot, read, containers, calls };
}

// Builds the diagnostic text that every assertion message shows. `result` has
// the shape of a `spawnSync` result. A child that did not launch or that died
// from a signal prints nothing, so the reason is appended on its own lines.
export function formatChildOutput(result) {
  let output = (result.stdout ?? "") + (result.stderr ?? "");
  if (result.error) {
    output += `${output && !output.endsWith("\n") ? "\n" : ""}spawn error: ${result.error.message}\n`;
  }
  if (result.signal) {
    output += `${output && !output.endsWith("\n") ? "\n" : ""}signal: ${result.signal}\n`;
  }
  if (result.status === null && (result.error || result.signal)) {
    output += "status: null\n";
  }
  return output;
}

// Runs the deploy script on its standard input, as `deploy-targets.sh` does.
// `uuid` is written to the identifier source file; `idSource` replaces its
// path, and `null` leaves the default (the kernel) in place.
function deploy(
  s,
  {
    service = "api",
    deployImage = image,
    udp = "none",
    uuid,
    idSource,
    env,
  } = {},
) {
  const source = join(s.dir, "id-source");
  if (uuid !== undefined) writeFileSync(source, `${uuid}\n`);
  const spawnEnv = {
    ...process.env,
    PATH: `${s.bin}${delimiter}${process.env.PATH}`,
    STUB_DIR: s.dir,
    VPS_ROOT: s.deployRoot,
    VPS_HEALTH_TIMEOUT: "3",
    // The Docker stub reports every endpoint under the network `delino` and
    // the proxy container `caddy`, so pin the script to them. Without this, a
    // VPS_NETWORK or VPS_PROXY exported by the parent shell would make the
    // endpoint and proxy lookups fail. A test can still override either
    // through `env`.
    VPS_NETWORK: "delino",
    VPS_PROXY: "caddy",
    ...env,
  };
  if (idSource === null) {
    delete spawnEnv.VPS_ID_SOURCE;
  } else {
    spawnEnv.VPS_ID_SOURCE = idSource ?? source;
  }
  const result = spawnSync(
    "bash",
    [
      "-s",
      "--",
      service,
      deployImage,
      "8080",
      `${service}.example.com`,
      "http1",
      udp,
    ],
    { encoding: "utf8", input: script, env: spawnEnv },
  );
  return { ...result, output: formatChildOutput(result) };
}

const withCalls = (s, prefix) =>
  s.calls().filter((call) => call.startsWith(prefix));

for (const [label, udp, createCommand] of [
  ["docker run", "none", "docker run"],
  ["docker create (UDP ports)", udpPorts, "docker create"],
]) {
  test(
    `a retry within the same second gets its own name and alias and reaches the cleanup with ${label}`,
    { skip },
    (t) => {
      const s = setup(t, {
        serving: true,
        route: "# older route\n",
        state: `${olderImage}\n`,
      });
      writeFileSync(
        join(s.deployRoot, "state", "api.previous"),
        `${oldestImage}\n`,
      );
      // The first run switches the route and records the state, and then
      // fails to remove the old container.
      const first = deploy(s, {
        udp,
        uuid: uuidA,
        env: { STUB_RM_FAIL: "old1" },
      });
      assert.equal(first.status, 1, first.output);
      assert.match(first.stderr, /cleanup of the previous containers failed/);
      assert.equal(s.read("state/api.current"), `${image}\n`);
      assert.equal(s.read("state/api.previous"), `${olderImage}\n`);
      const afterFirst = s.containers();
      assert.deepEqual(
        afterFirst.map(({ name }) => name),
        ["api-serving", `api-${frozenSecond}-${imageSuffix}-${compact(uuidA)}`],
      );
      // The retry at the same clock second and with the same digest.
      const second = deploy(s, { udp, uuid: uuidB });
      assert.equal(second.status, 0, second.output);
      const created = withCalls(s, createCommand);
      assert.equal(created.length, 2, created.join("\n"));
      const names = created.map((call) => call.match(/--name (\S+)/)[1]);
      const aliases = created.map(
        (call) => call.match(/--network-alias (\S+)/)[1],
      );
      assert.equal(new Set(names).size, 2, names.join(" "));
      assert.equal(new Set(aliases).size, 2, aliases.join(" "));
      assert.equal(aliases[1], `api-${compact(uuidB)}`);
      assert.equal(
        names[1],
        `api-${frozenSecond}-${imageSuffix}-${compact(uuidB)}`,
      );
      assert.ok(s.read("caddy/sites/api.caddy").includes(`${aliases[1]}:8080`));
      // The route selects the replacement of the retry. The UDP flow creates
      // a replacement unstarted and starts it after it stops the previous
      // containers; the plain flow starts it with `docker run`.
      const starts = withCalls(s, "docker start").map((call) => call.slice(13));
      assert.deepEqual(starts, udp === "none" ? [] : [names[0], names[1]]);
      // The retry removed both old containers and kept only its own.
      assert.deepEqual(
        s.containers().map(({ name }) => name),
        [names[1]],
      );
      // A retry keeps the image that served before the first attempt.
      assert.equal(s.read("state/api.current"), `${image}\n`);
      assert.equal(s.read("state/api.previous"), `${olderImage}\n`);
      // The image of the replacement is never removed by its own retry.
      assert.ok(
        !withCalls(s, "docker image rm").some((c) => c.includes(image)),
      );
    },
  );

  test(
    `a repeated identifier fails before any change when the name is taken with ${label}`,
    { skip },
    (t) => {
      const s = setup(t, {
        route: "# older route\n",
        state: `${olderImage}\n`,
      });
      writeFileSync(
        join(s.deployRoot, "state", "api.previous"),
        `${oldestImage}\n`,
      );
      const first = deploy(s, { udp, uuid: uuidA });
      assert.equal(first.status, 0, first.output);
      const route = s.read("caddy/sites/api.caddy");
      const state = s.read("state/api.current");
      const previous = s.read("state/api.previous");
      assert.equal(state, `${image}\n`);
      assert.equal(previous, `${olderImage}\n`);
      const serving = s.containers();
      assert.equal(serving.length, 1);
      const before = s.calls();
      // The identifier source repeats the identifier, and the clock second and
      // the digest are the same: Docker would reject the name.
      const second = deploy(s, { udp, uuid: uuidA });
      assert.equal(second.status, 1, second.output);
      assert.match(
        second.stderr,
        new RegExp(
          `a container named api-${frozenSecond}-${imageSuffix}-${compact(uuidA)} already exists; nothing was changed`,
        ),
      );
      const added = s.calls().slice(before.length);
      // The run only pulled the image, read the clock and listed containers: it neither
      // created, stopped, started nor removed a container, and it never
      // reloaded the proxy.
      assert.deepEqual(
        added.map((call) => call.split(" ").slice(0, 2).join(" ")),
        ["docker pull", "docker ps", "date -u", "docker ps"],
        added.join("\n"),
      );
      assert.deepEqual(s.containers(), serving);
      assert.equal(s.read("caddy/sites/api.caddy"), route);
      assert.equal(s.read("state/api.current"), state);
      assert.equal(s.read("state/api.previous"), previous);
    },
  );
}

test(
  "a repeated HTTP alias blocks a different digest before startup",
  { skip },
  (t) => {
    const s = setup(t, { route: "# older route\n", state: `${oldestImage}\n` });
    const first = deploy(s, { uuid: uuidA });
    assert.equal(first.status, 0, first.output);
    const route = s.read("caddy/sites/api.caddy");
    const current = s.read("state/api.current");
    const previous = s.read("state/api.previous");
    const serving = s.containers();
    const active = readFileSync(join(s.dir, "active-caddy.json"), "utf8");

    for (const [env, diagnostic] of [
      [{}, /network alias api-[0-9a-f]{32} is already in use/],
      [
        { STUB_NETWORK_INSPECT_FAIL: "1" },
        /could not list containers on network/,
      ],
      [
        { STUB_ALIAS_INSPECT_FAIL: "1" },
        /could not inspect containers on network/,
      ],
    ]) {
      const rejected = deploy(s, { uuid: uuidA, deployImage: olderImage, env });
      assert.equal(rejected.status, 1, rejected.output);
      assert.match(rejected.stderr, diagnostic);
      assert.equal(withCalls(s, "docker run").length, 1);
      assert.deepEqual(s.containers(), serving);
      assert.equal(s.read("caddy/sites/api.caddy"), route);
      assert.equal(s.read("state/api.current"), current);
      assert.equal(s.read("state/api.previous"), previous);
      assert.equal(
        readFileSync(join(s.dir, "active-caddy.json"), "utf8"),
        active,
      );
    }

    const fresh = deploy(s, { uuid: uuidB, deployImage: olderImage });
    assert.equal(fresh.status, 0, fresh.output);
    assert.equal(withCalls(s, "docker run").length, 2);
    assert.equal(s.read("state/api.current"), `${olderImage}\n`);
    assert.equal(s.read("state/api.previous"), current);
    assert.match(
      s.read("caddy/sites/api.caddy"),
      new RegExp(`api-${compact(uuidB)}:8080`),
    );
    assert.deepEqual(
      s.containers().map(({ image }) => image),
      [olderImage],
    );
  },
);

test(
  "a repeated UDP alias blocks a different digest before any create or stop",
  { skip },
  (t) => {
    const s = setup(t, { route: "# older route\n", state: `${oldestImage}\n` });
    const first = deploy(s, { udp: udpPorts, uuid: uuidA });
    assert.equal(first.status, 0, first.output);
    const route = s.read("caddy/sites/api.caddy");
    const current = s.read("state/api.current");
    const previous = s.read("state/api.previous");
    const serving = s.containers();
    const active = readFileSync(join(s.dir, "active-caddy.json"), "utf8");
    const creates = withCalls(s, "docker create").length;
    const starts = withCalls(s, "docker start").length;
    assert.equal(creates, 1);

    for (const [env, diagnostic] of [
      [{}, /network alias api-[0-9a-f]{32} is already in use/],
      [
        { STUB_NETWORK_INSPECT_FAIL: "1" },
        /could not list containers on network/,
      ],
      [
        { STUB_ALIAS_INSPECT_FAIL: "1" },
        /could not inspect containers on network/,
      ],
    ]) {
      const before = s.calls();
      // The identifier repeats but the digest differs, so the exact container
      // name check passes and only the alias check can reject the deployment.
      const rejected = deploy(s, {
        udp: udpPorts,
        uuid: uuidA,
        deployImage: olderImage,
        env,
      });
      assert.equal(rejected.status, 1, rejected.output);
      assert.match(rejected.stderr, diagnostic);
      // The rejected run neither created, started, stopped nor removed a
      // container, and it never reached the proxy or the image cleanup.
      const added = s.calls().slice(before.length);
      for (const command of [
        "docker create",
        "docker run",
        "docker start",
        "docker stop",
        "docker rm",
        "docker exec",
        "docker image",
      ]) {
        assert.deepEqual(
          added.filter((call) => call.startsWith(command)),
          [],
          `${command}: ${added.join("\n")}`,
        );
      }
      assert.equal(withCalls(s, "docker create").length, creates);
      assert.equal(withCalls(s, "docker start").length, starts);
      assert.deepEqual(s.containers(), serving);
      assert.equal(s.read("caddy/sites/api.caddy"), route);
      assert.equal(s.read("state/api.current"), current);
      assert.equal(s.read("state/api.previous"), previous);
      assert.equal(
        readFileSync(join(s.dir, "active-caddy.json"), "utf8"),
        active,
      );
    }

    // Control: a fresh identifier still deploys through the UDP sequence and
    // stops the serving container before it starts the replacement.
    const fresh = deploy(s, {
      udp: udpPorts,
      uuid: uuidB,
      deployImage: olderImage,
    });
    assert.equal(fresh.status, 0, fresh.output);
    assert.equal(withCalls(s, "docker create").length, creates + 1);
    assert.ok(withCalls(s, "docker stop").length >= 1);
    assert.equal(s.read("state/api.current"), `${olderImage}\n`);
    assert.equal(s.read("state/api.previous"), current);
    assert.match(
      s.read("caddy/sites/api.caddy"),
      new RegExp(`api-${compact(uuidB)}:8080`),
    );
    assert.deepEqual(
      s.containers().map(({ image }) => image),
      [olderImage],
    );
  },
);

test(
  "an endpoint DNS name that equals the planned alias blocks startup",
  { skip },
  (t) => {
    const alias = `api-${compact(uuidA)}`;
    const route = "# older route\n";
    const state = `${olderImage}\n`;
    // \`other-1\` is a container of another service on the same network.
    // \`dnsNames\` are the names that it has only as endpoint DNS names, as with
    // a custom hostname; \`aliases\` are its network aliases.
    const attempt = ({ dnsNames = [], aliases = [], env } = {}) => {
      const s = setup(t, { serving: true, route, state });
      writeFileSync(
        join(s.dir, "containers"),
        `old1 api-serving api ${olderImage}\n` +
          `other1 other-1 other ${image} ${aliases.join(" ")}\n`,
      );
      if (dnsNames.length > 0) {
        writeFileSync(
          join(s.dir, "dns-names"),
          `other-1 ${dnsNames.join(" ")}\n`,
        );
      }
      const before = s.containers();
      const result = deploy(s, { uuid: uuidA, env });
      return { s, before, result };
    };
    const assertRejected = ({ s, before, result }, label) => {
      assert.equal(result.status, 1, `${label}: ${result.output}`);
      assert.match(
        result.stderr,
        new RegExp(`network alias ${alias} is already in use`),
        label,
      );
      // Nothing started, stopped or removed, and no file changed.
      assert.equal(withCalls(s, "docker run").length, 0, label);
      assert.deepEqual(s.containers(), before, label);
      assert.equal(s.read("caddy/sites/api.caddy"), route, label);
      assert.equal(s.read("state/api.current"), state, label);
      assert.equal(s.read("state/api.previous"), undefined, label);
    };

    // The name occurs only in DNSNames, in any letter case.
    assertRejected(attempt({ dnsNames: [alias] }), "DNS name");
    assertRejected(
      attempt({ dnsNames: [alias.toUpperCase()] }),
      "DNS name in upper case",
    );
    // Control: an explicit network alias still blocks.
    assertRejected(attempt({ aliases: [alias] }), "explicit alias");

    // An unrelated DNS name does not block the deployment.
    const free = attempt({ dnsNames: [`${alias}-other`, "db.internal"] });
    assert.equal(free.result.status, 0, free.result.output);
    assert.equal(withCalls(free.s, "docker run").length, 1);

    // An inspect response without DNSNames (an older Docker) still works: the
    // name that only a DNS name carries is then invisible, and the other
    // checks still run.
    const older = attempt({
      dnsNames: [alias],
      env: { STUB_NO_DNSNAMES: "1" },
    });
    assert.equal(older.result.status, 0, older.result.output);
    const olderAlias = attempt({
      aliases: [alias],
      env: { STUB_NO_DNSNAMES: "1" },
    });
    assertRejected(olderAlias, "explicit alias without DNSNames");
  },
);

test(
  "services with the same 35-character prefix get distinct aliases",
  { skip },
  (t) => {
    const prefix = "x".repeat(35);
    const services = [`${prefix}-alpha`, `${prefix}-bravo`];
    const s = setup(t, { services });
    const aliases = [];
    for (const [index, service] of services.entries()) {
      // The clock second and digest are the same. Check the second service
      // cannot take the first service's alias before trying a fresh UUID.
      if (index === 1) {
        const collision = deploy(s, { service, uuid: uuidA });
        assert.equal(collision.status, 1, collision.output);
        assert.match(collision.stderr, /network alias .* is already in use/);
        assert.equal(withCalls(s, "docker run").length, 1);
      }
      const result = deploy(s, {
        service,
        uuid: index === 0 ? uuidA : uuidB,
      });
      assert.equal(result.status, 0, result.output);
      const create = withCalls(s, "docker run").at(-1);
      const alias = create.match(/--network-alias (\S+)/)[1];
      assert.match(alias, dnsLabel);
      assert.ok(alias.length <= 63, alias);
      assert.equal(
        s.read(`caddy/sites/${service}.caddy`).includes(`${alias}:8080`),
        true,
      );
      aliases.push(alias);
    }
    assert.notEqual(aliases[0], aliases[1]);
    assert.equal(new Set(s.containers().map(({ name }) => name)).size, 2);
  },
);

test("a failure to get the identifier changes nothing", { skip }, (t) => {
  const route = "# older route\n";
  for (const [label, options] of [
    ["missing file", { idSource: "/nonexistent/uuid" }],
    ["empty file", { uuid: "" }],
    ["not a UUID", { uuid: "not-a-uuid" }],
    ["too short", { uuid: "0190a1b2-c3d4" }],
    ["not hexadecimal", { uuid: "g".repeat(32) }],
  ]) {
    const s = setup(t, { serving: true, route, state: `${olderImage}\n` });
    writeFileSync(
      join(s.deployRoot, "state", "api.previous"),
      `${oldestImage}\n`,
    );
    const result = deploy(s, options);
    assert.equal(result.status, 1, `${label}: ${result.output}`);
    assert.match(
      result.stderr,
      /::error::(could not read the deployment identifier from .*|.* did not yield a UUID); nothing was changed\./,
      label,
    );
    // No docker command ran, so no container was stopped or removed.
    assert.deepEqual(s.calls(), [""], label);
    assert.deepEqual(
      s.containers().map(({ name }) => name),
      ["api-serving"],
      label,
    );
    assert.equal(s.read("caddy/sites/api.caddy"), route, label);
    assert.equal(s.read("state/api.current"), `${olderImage}\n`, label);
    assert.equal(s.read("state/api.previous"), `${oldestImage}\n`, label);
  }
});

test(
  "the kernel identifier gives every deployment its own name and alias",
  {
    skip:
      skip ||
      (spawnSync("cat", ["/proc/sys/kernel/random/uuid"]).status === 0
        ? false
        : "the kernel does not provide /proc/sys/kernel/random/uuid"),
  },
  (t) => {
    const s = setup(t);
    for (let run = 0; run < 2; run += 1) {
      const result = deploy(s, { idSource: null });
      assert.equal(result.status, 0, result.output);
    }
    const created = withCalls(s, "docker run");
    const names = created.map((call) => call.match(/--name (\S+)/)[1]);
    const aliases = created.map(
      (call) => call.match(/--network-alias (\S+)/)[1],
    );
    assert.equal(new Set(names).size, 2, names.join(" "));
    assert.equal(new Set(aliases).size, 2, aliases.join(" "));
    for (const alias of aliases) {
      assert.match(alias, /^api-[0-9a-f]{32}$/);
    }
    assert.deepEqual(
      s.containers().map(({ name }) => name),
      [names[1]],
    );
  },
);

test("formatChildOutput keeps the text of an ordinary exit unchanged", () => {
  assert.equal(
    formatChildOutput({
      status: 1,
      signal: null,
      stdout: "out\n",
      stderr: "err\n",
    }),
    "out\nerr\n",
  );
  assert.equal(
    formatChildOutput({ status: 0, signal: null, stdout: "", stderr: "" }),
    "",
  );
});

test("formatChildOutput reports a child that did not launch", () => {
  const output = formatChildOutput({
    status: null,
    signal: null,
    stdout: null,
    stderr: null,
    error: new Error("spawnSync bash ENOENT"),
  });
  assert.equal(output, "spawn error: spawnSync bash ENOENT\nstatus: null\n");
});

test("formatChildOutput reports a child that died from a signal", () => {
  const output = formatChildOutput({
    status: null,
    signal: "SIGKILL",
    stdout: "partial",
    stderr: "",
  });
  assert.equal(output, "partial\nsignal: SIGKILL\nstatus: null\n");
});

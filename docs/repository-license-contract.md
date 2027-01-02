# Repository License Contract

## Ownership

Delino-owned source and future distributions use Apache-2.0, except the FSL-1.1-ALv2 directories described below. Root `LICENSE-APACHE` contains the complete terms and `NOTICE` identifies the copyright holder. New repository-owned manifests must declare Apache-2.0, or `FSL-1.1-ALv2` in an FSL-1.1-ALv2 directory.

## FSL-1.1-ALv2 directories

Source in these directories uses the Functional Source License, Version 1.1, ALv2 Future License (`FSL-1.1-ALv2`):

| Directory             | Contents             | License file                 |
| --------------------- | -------------------- | ---------------------------- |
| `servers/`            | Backend services     | `servers/LICENSE`            |
| `cmds/ownsand-agent/` | OwnSand device agent | `cmds/ownsand-agent/LICENSE` |
| `cmds/ownsand-guest/` | OwnSand guest helper | `cmds/ownsand-guest/LICENSE` |

The license file of each directory contains the complete terms and overrides the root Apache-2.0 license for that directory and its descendants. Each version converts to Apache-2.0 on the second anniversary of the date it is made available. Source headers and manifests in these directories declare `FSL-1.1-ALv2`. Keep the license file text unchanged except for the notice. All license files in the table have the same text; change them in the same change set.

The rest of `cmds/` stays Apache-2.0. This includes the `delino` command (`cmds/delino/`), `cmds/internal/` and new command tools, unless this contract adds their directory to the table. The `delino` command is a client of the public APIs and the Apache-2.0 SDKs, and package repositories that accept only OSI-approved licenses can distribute it.

Root `LICENSE-FSL` exists so that the repository license summary on GitHub lists both licenses. GitHub detects license files only at the repository root. The two root license files use the same `LICENSE-<license>` name pattern: `LICENSE-APACHE` and `LICENSE-FSL`. `LICENSE-FSL` starts with a scope statement that limits its terms to the directories in the table, followed by the exact text of their license files. Change it in the same change set as those files. The root `README.md` must state the license of each directory before setup instructions.

## Code sharing across licenses

Apache-2.0 code must not import FSL-1.1-ALv2 code. Code in FSL-1.1-ALv2 directories can import Apache-2.0 code. Code that Apache-2.0 apps, packages, crates or command tools consume must live outside the FSL-1.1-ALv2 directories under Apache-2.0. Project indexes can add stricter import rules between FSL-1.1-ALv2 directories, for example between deployables. Moving code between an FSL-1.1-ALv2 directory and an Apache-2.0 directory changes its license and requires an explicit relicensing decision.

The [self-hosted Gateway](project-delino-gateway.md) uses Apache-2.0 for the core, operator command, console, API and packaging tools. Each Linux archive and container image carries `oss-servers/gateway/LICENSE`, `oss-servers/gateway/NOTICE` and the Go and third-party terms in `THIRD_PARTY_NOTICES`. The [distribution contract](packages-delino-gateway-contract.md) covers the archive and image checks.

## Imported material

Imported agent skills retain their upstream licenses, attribution and notices. A repository-wide default does not relicense imported material. Keep the upstream `LICENSE` file in each imported skill directory. When upstream publishes none, keep a `NOTICE` file in that directory that names the source repository, skill path and commit as recorded in `skills-lock.json` and cites the upstream license declaration, without an invented copyright holder, year or license text; the `NOTICE` file does not change the upstream license. Keep original licenses and copyright notices for any future imported source, fonts and assets. Follow `repository-workflow-contract.md` for the import procedure.

## Distribution

Future distributions must include the complete applicable license terms and notices. A server image that the deployment workflow builds is a distribution and carries `servers/LICENSE`, `GO-LICENSE` (the Go toolchain license for the statically linked standard library and runtime) and `THIRD-PARTY-LICENSES.txt` (the license files of every third-party Go module that the production command package links) in `/usr/share/licenses/<service>/` ([deployment workflow](repository-workflow-contract.md#deployment-workflow)).

The SandFlow server image also includes the Rust worker’s linked crate licenses and the Rust standard library notice under `/usr/share/licenses/sandflow-api/rust/`. That directory includes the root `LICENSE-APACHE` and `NOTICE` for the shared Rustls provider.

The server images are public packages of GitHub Container Registry, and the artifacts of the workflows in this public repository are available to every signed-in GitHub user. Thus an image or a workflow artifact must not contain a program whose license does not permit redistribution, for example a proprietary agent program of a vendor.

The `delino` release carries the root `LICENSE-APACHE` and `NOTICE` and the additional go-quickjs notices from `cmds/delino/LICENSE-QUICKJS`. The BYOA command release carries `cmds/byoa/LICENSE` and `cmds/byoa/NOTICE`. The OwnSand device agent release carries `cmds/ownsand-agent/LICENSE` under the asset name `LICENSE`. Each of these agent and CLI releases also carries `GO-LICENSE` (the Go toolchain license for the statically linked standard library and runtime), `THIRD-PARTY-LICENSES.txt` (the license files of every linked third-party Go module) and `SHA256SUMS` (the SHA-256 checksums of all other release assets) next to the executables. See [Binary releases](repository-workflow-contract.md#binary-releases).

The GitHub Release of DeliDev carries the root `LICENSE-APACHE` and `NOTICE` next to the installers. The installed app carries the notices of its third-party parts. The [DeliDev contract](apps-delidev-foundation.md) lists them.

Each tarball of the npm packages `@delino/byoa-protocol`, `@delino/byoa-react` and `@delino/byoa-tauri` carries the `LICENSE` and the `NOTICE` of its package directory. `scripts/ci/npm-packages.mjs` rejects a tarball without them.

A guest image that contains the OwnSand guest helper carries `cmds/ownsand-guest/LICENSE`, byte for byte, in the guest file system: `/usr/share/licenses/ownsand-guest/LICENSE` in the `LINUX` base image, `/usr/local/share/licenses/ownsand-guest/LICENSE` in the `MACOS` base image and `C:\Program Files\OwnSand\ownsand-guest-LICENSE.txt` in the `WINDOWS` base image. The `MACOS` and `WINDOWS` builders run from the agent outside a checkout, so the agent embeds a copy of the file (`cmds/ownsand-agent/internal/imagebuild/ownsand-guest-license.txt`) that a test pins to the source; keep that copy in the same change set as the license files in the table. See the [OwnSand agent contract](cmds-ownsand-agent-foundation.md#images). Static site hosting (for example on Cloudflare Pages) falls outside the distribution requirements. The uploaded site can omit the root `LICENSE-APACHE` and `NOTICE`. Validate package contents in the owning project's distribution checks. The deployment workflow publishes the server images, the Gateway archives and container images, the GitHub Releases of the OwnSand device agent, the `delino` command, the BYOA command and DeliDev, and the BYOA npm packages. The [OwnSand Linux image](cmds-ownsand-linux-image.md) workflow publishes the signed Linux kernel and root file system on R2. It publishes the kernel and userland sources, configuration, build scripts, Go and third-party notices and SJE notices alongside the image. The [Lino desktop workflow](repository-workflow-contract.md#lino-desktop-releases) stages two macOS disk images, the Windows installer, the Linux packages, the root `LICENSE-APACHE` and `NOTICE` and `SHA256SUMS` in a draft GitHub Release for publication after acceptance. The [Lino Android release](repository-workflow-contract.md#lino-google-play-releases) can send the signed bundle to internal testing on Google Play. The app bundles, archives and desktop packages include the Apache license, NOTICE and third-party JavaScript, Rust and Rust standard library notices. This repository publishes no other runtime packages or release artifacts. Add a new publication channel to this section in the change that adds the channel.

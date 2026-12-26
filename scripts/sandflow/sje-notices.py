# SPDX-License-Identifier: Apache-2.0
"""Collect the locked sources and license notices for the SJE guest CLI."""

import json
import re
import shutil
import sys
import tarfile
from pathlib import Path


def notices(crate, package, sources, root):
    terms = [
        child
        for child in root.iterdir()
        if re.match("license|copying|copyright|unlicense|notice", child.name, re.I)
    ]
    if terms:
        return terms
    # The SWC and Wasmtime crates omit the common license file from some
    # crates. Keep the workspace terms until every crate carries its own copy.
    if crate.startswith("swc_next_") and package["license"] == "Apache-2.0":
        return [sources["sje"] / "LICENSE"]
    if (
        crate.startswith(("cranelift-", "wasmtime-"))
        and package["license"] == "Apache-2.0 WITH LLVM-exception"
    ):
        return [sources["cranelift-codegen-0.138.2"] / "LICENSE"]
    raise RuntimeError(f"Missing license for {crate}")


def collect(work, out):
    licenses = out / "licenses"
    tree = {tuple(line.split()[:2]) for line in (work / "deps").read_text().splitlines()}
    packages = json.loads((work / "metadata.json").read_text())["packages"]
    roots = {"sje": work / "sje"}
    lines = []
    for package in packages:
        name, version = package["name"], package["version"]
        if (name, f"v{version}") not in tree:
            continue
        tree.remove((name, f"v{version}"))
        root = Path(package["manifest_path"]).parent
        key = f"{name}-{version}"
        lines.append(f"{key}: {package['license']} {package['repository'] or ''}\n")
        if package["source"] is None:
            continue
        if package["source"].startswith("git+https://github.com/microsoft/mimalloc?"):
            # The Rust bindings compile the C sources from the same checkout.
            root = next(p for p in root.parents if (p / "include/mimalloc.h").is_file())
            key = "mimalloc"
        roots[key] = root
    if tree:
        raise RuntimeError(f"Missing package metadata for {tree}")

    (licenses / "PACKAGES").write_text("".join(sorted(lines)))
    shutil.copyfile(work / "sje/LICENSE", licenses / "LICENSE")
    with tarfile.open(out / "source.tar", "w") as archive:
        for key, root in sorted(roots.items()):
            archive.add(root, arcname=key, filter=exclude_git)
            if key == "sje":
                continue
            package = next(
                p for p in packages
                if f"{p['name']}-{p['version']}" == key or p["name"] == key
            )
            for file in notices(key, package, roots, root):
                directory = licenses / key
                directory.mkdir(exist_ok=True)
                if file.is_dir():
                    shutil.copytree(file, directory / file.name)
                else:
                    shutil.copyfile(file, directory / file.name)


def exclude_git(info):
    return None if ".git" in Path(info.name).parts else info


if __name__ == "__main__":
    collect(*map(Path, sys.argv[1:]))

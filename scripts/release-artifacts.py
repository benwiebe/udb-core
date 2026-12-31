#!/usr/bin/env python3
"""Collect binary notices and assemble the corresponding source archive."""

import argparse
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tarfile
import tempfile


REPO = Path(__file__).resolve().parent.parent
NOTICES = re.compile(r"^(LICENSE|LICENCE|COPYING|NOTICE|PATENTS|OFL)([._-].*)?$", re.I)


def run(*args, cwd=REPO, env=None):
    return subprocess.check_output(args, cwd=cwd, env=env)


def json_objects(data):
    decoder = json.JSONDecoder()
    remaining = data.decode().lstrip()
    while remaining:
        item, end = decoder.raw_decode(remaining)
        yield item
        remaining = remaining[end:].lstrip()


def copy_notices(source, destination, recursive=False):
    candidates = source.rglob("*") if recursive else source.iterdir()
    files = sorted(path for path in candidates if NOTICES.fullmatch(path.name) and path.is_file())
    if not files:
        raise SystemExit(f"No license or notice found in {source}")
    for path in files:
        output = destination / path.relative_to(source)
        output.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(path, output)


def web_packages(root):
    lock = json.loads((root / "web/package-lock.json").read_text())
    for path, opts in sorted(lock["packages"].items()):
        if path and (not opts.get("dev") or path == "node_modules/vite"):
            yield path, opts


def binary_notices(prefix, platform, destination):
    binaries = [prefix, Path(f"{prefix}-display")]
    if platform.startswith("linux-"):
        binaries.append(Path(f"{prefix}-core"))
    modules = {}
    build_info = {}
    for binary in binaries:
        info = json.loads(run("go", "version", "-m", "-json", str(binary)))
        recorded_settings = {"GOOS", "GOARCH", "GOARM", "CGO_ENABLED", "-tags"}
        info["Settings"] = [
            row for row in info.get("Settings", [])
            if row["Key"] in recorded_settings or row["Key"].startswith("vcs")
        ]
        build_info[binary.name] = info
        for dependency in info.get("Deps", []):
            modules[dependency["Path"]] = dependency

    packages = {item["Path"]: item for item in json_objects(run("go", "list", "-m", "-json", "all"))}
    for path, dependency in sorted(modules.items()):
        package = packages.get(path, {})
        compiled = dependency.get("Replace") or dependency
        source = package.get("Replace") or package
        if (source.get("Path"), source.get("Version", "(devel)")) != (
            compiled["Path"], compiled.get("Version") or "(devel)"
        ):
            raise SystemExit(f"Current module graph does not match the binary for {path}")
        copy_notices(Path(source["Dir"]), destination / "go-modules" / path, recursive=True)

    goroot = Path(run("go", "env", "GOROOT").decode().strip())
    # Homebrew keeps Go's LICENSE one level above its libexec GOROOT.
    go_dir = goroot if (goroot / "LICENSE").is_file() else goroot.parent
    copy_notices(go_dir, destination / "go")
    shutil.copyfile(goroot / "PATENTS", destination / "go/PATENTS")

    web_versions = {}
    for path, opts in web_packages(REPO):
        installed = REPO / "web" / path
        manifest = json.loads((installed / "package.json").read_text())
        if manifest["version"] != opts["version"]:
            raise SystemExit(f"Installed package does not match package-lock.json for {path}")
        copy_notices(installed, destination / "web" / manifest["name"])
        web_versions[manifest["name"]] = opts["version"]

    matrix_revision = None
    if platform.startswith("linux-"):
        matrix = matrix_checkout(REPO, platform)
        copy_notices(matrix, destination / "rpi-rgb-led-matrix")
        matrix_revision = pinned_matrix_revision(REPO)
    manifest = {"goBinaries": build_info, "npmPackages": web_versions, "matrixRevision": matrix_revision}
    (destination / "build-info.json").write_text(json.dumps(manifest, indent=2) + "\n")


def pinned_matrix_revision(root):
    checkout = (root / "scripts/checkout_matrix_library.sh").read_text()
    return re.search(r"^revision=([0-9a-f]{40})$", checkout, re.M)[1]


def matrix_checkout(root, platform):
    names = {
        "linux-arm64": "rpi-rgb-led-matrix-aarch64-linux-gnu",
        "linux-armv6": "rpi-rgb-led-matrix-arm-linux-gnueabihf",
    }
    libs = root / "build/libs"
    native = libs / "rpi-rgb-led-matrix"
    cross = libs / names[platform] if platform in names else None
    for directory in (cross, native):
        if directory and (directory / "COPYING").is_file():
            return directory
    raise SystemExit("The pinned matrix library checkout is required to package Linux builds")



def copy_go_proxy_file(filename, cache, destination):
    # The Go cache gives the exact proxy-escaped path and version.
    source = Path(filename)
    target = destination / source.relative_to(cache)
    target.parent.mkdir(parents=True, exist_ok=True)
    shutil.copyfile(source, target)


def copy_go_sources(mod_dir, destination, env):
    cache = Path(run("go", "env", "GOMODCACHE", cwd=mod_dir, env=env).decode().strip()) / "cache/download"
    downloads = list(json_objects(run("go", "mod", "download", "-json", "all", cwd=mod_dir, env=env)))
    for module in downloads:
        for key in ("Info", "GoMod", "Zip"):
            copy_go_proxy_file(module[key], cache, destination)

    # Go reads some superseded go.mod files to resolve minimal version
    # selection. Those versions do not appear in the selected downloads.
    selected = {f"{module['Path']}@{module['Version']}" for module in downloads}
    graph = run("go", "mod", "graph", cwd=mod_dir, env=env).decode()
    older = sorted({
        version for version in graph.split()
        if "@" in version and not version.startswith(("go@", "toolchain@"))
    } - selected)
    if older:
        metadata = run("go", "list", "-m", "-json", *older, cwd=mod_dir, env=env)
        for module in json_objects(metadata):
            copy_go_proxy_file(module["GoMod"], cache, destination)
    return downloads


def source_archive(ref):
    revision = run("git", "rev-parse", "--verify", f"{ref}^{{commit}}").decode().strip()
    output = Path(os.environ.get("UDB_PACKAGE_DIR", REPO / "build/packages")).resolve()
    output.mkdir(parents=True, exist_ok=True)
    name = f"udb-source-{revision[:12]}"
    with tempfile.TemporaryDirectory(prefix=".source-", dir=output) as temp:
        temp = Path(temp)
        root = temp / name
        root.mkdir()
        checkout = temp / "core.tar"
        checkout.write_bytes(run("git", "archive", revision))
        subprocess.run(["tar", "-xf", checkout, "-C", root], check=True)
        sources = root / "release-sources"
        sources.mkdir()
        env = dict(os.environ, GOWORK="off")
        # Downloading the full module graph can add checksums for test-only
        # dependencies. Keep the archived go.mod and go.sum at the chosen ref.
        mod_dir = temp / "modules"
        mod_dir.mkdir()
        for filename in ("go.mod", "go.sum"):
            shutil.copyfile(root / filename, mod_dir / filename)
        downloads = copy_go_sources(mod_dir, sources / "go-proxy", env)

        npm_sources = sources / "npm"
        npm_sources.mkdir()
        for _, opts in web_packages(root):
            package, = json.loads(run(
                "npm", "pack", "--ignore-scripts", "--json", "--pack-destination",
                str(npm_sources), opts["resolved"], cwd=root,
            ))
            if package["integrity"] != opts["integrity"]:
                raise SystemExit(f"npm package integrity mismatch for {package['name']}")

        matrix_rev = pinned_matrix_revision(root)
        matrix = matrix_checkout(REPO, "linux-arm64")
        matrix_tar = sources / f"rpi-rgb-led-matrix-{matrix_rev}.tar"
        matrix_tar.write_bytes(run("git", "-C", str(matrix), "archive", matrix_rev))
        manifest = {
            "coreRevision": revision,
            "matrixRevision": matrix_rev,
            "go": run("go", "env", "GOVERSION", cwd=mod_dir, env=env).decode().strip(),
            "goMinimum": (root / "go.mod").read_text().split("\ngo ", 1)[1].splitlines()[0],
            "goDependencies": {mod["Path"]: mod["Version"] for mod in downloads},
            "node": run("node", "--version").decode().strip(),
            "npm": run("npm", "--version").decode().strip(),
            "zig": run("zig", "version").decode().strip(),
        }
        (sources / "build-info.json").write_text(json.dumps(manifest, indent=2) + "\n")
        staged = temp / f"{name}.tar.gz"
        with tarfile.open(staged, "w:gz") as archive:
            archive.add(root, arcname=name)
        artifact = output / staged.name
        staged.replace(artifact)
    print(artifact)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    notices = commands.add_parser("notices")
    notices.add_argument("prefix", type=Path)
    notices.add_argument("platform")
    notices.add_argument("destination", type=Path)
    source = commands.add_parser("source")
    source.add_argument("ref")
    args = parser.parse_args()
    if args.command == "notices":
        binary_notices(args.prefix, args.platform, args.destination)
    else:
        source_archive(args.ref)


if __name__ == "__main__":
    try:
        main()
    except subprocess.CalledProcessError as error:
        if error.output:
            print(error.output.decode(errors="replace"))
        raise SystemExit(f"Release artifact command failed: {error.cmd[0]} (exit {error.returncode})") from error

"""Package only the unsigned iPhone application, preserving executable mode."""
import argparse
import hashlib
import os
import plistlib
from pathlib import Path
import re
import zipfile


def check_info(info, build):
    if (info.get("CFBundleIdentifier") != "org.nookonaut.nook01"
            or info.get("CFBundlePackageType") != "APPL"
            or info.get("CFBundleExecutable") != "Nook"
            or info.get("CFBundleSupportedPlatforms") != ["iPhoneOS"]
            or info.get("DTPlatformName") != "iphoneos"):
        raise ValueError("Expected the Nook device build, not a simulator product")
    if info.get("CFBundleVersion") != build or not re.fullmatch(r"[1-9][0-9]*", build):
        raise ValueError("Unexpected build number")
    version = info.get("CFBundleShortVersionString", "")
    if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", version):
        raise ValueError("Expected a three-part app version")
    return version


def package(app, directory, build, commit, attempt, tag=""):
    if app.name != "Nook.app" or not (app / "Nook").is_file() or not os.access(app / "Nook", os.X_OK):
        raise ValueError("Missing Nook application executable")
    version = check_info(plistlib.loads((app / "Info.plist").read_bytes()), build)
    if tag and tag != f"ios-v{version}":
        raise ValueError(f"Tag must match the app version ios-v{version}")
    if not re.fullmatch("[a-f0-9]{40}", commit) or not re.fullmatch("[1-9][0-9]*", attempt):
        raise ValueError("Invalid GitHub build identifiers")
    directory.mkdir(parents=True, exist_ok=True)
    target = directory / f"Nookonaut-{version}-{build}.{attempt}-{commit[:8]}-unsigned.ipa"
    with zipfile.ZipFile(target, "w", compression=zipfile.ZIP_DEFLATED) as archive:
        for file in sorted(app.rglob("*")):
            if (file.is_symlink() or file.name == "_CodeSignature"
                    or file.suffix in {".mobileprovision", ".pem", ".p12", ".key"}
                    or file.name == ".env"):
                raise ValueError(f"Unexpected signing or private file in app: {file.name}")
            if file.is_file():
                archive.write(file, "Payload/" + file.relative_to(app.parent).as_posix())
    with zipfile.ZipFile(target) as archive:
        if archive.testzip() is not None:
            raise ValueError("Corrupt IPA archive")
        check_info(plistlib.loads(archive.read("Payload/Nook.app/Info.plist")), build)
        executable = archive.getinfo("Payload/Nook.app/Nook")
        if not (executable.external_attr >> 16) & 0o111 or executable.file_size == 0:
            raise ValueError("Invalid executable inside IPA")
    return target


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("app", type=Path)
    args = parser.parse_args()
    env = os.environ
    result = package(args.app, Path("dist"), env["GITHUB_RUN_NUMBER"], env["GITHUB_SHA"],
                     env["GITHUB_RUN_ATTEMPT"], env["GITHUB_REF_NAME"] if env["GITHUB_REF_TYPE"] == "tag" else "")
    with open(env["GITHUB_OUTPUT"], "a", encoding="utf-8") as output:
        print("file=" + result.name, file=output)
        print("digest=" + hashlib.sha256(result.read_bytes()).hexdigest(), file=output)
    print(result)

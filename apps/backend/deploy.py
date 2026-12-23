"""Run on the deployment host. Pull only an image, never execute repo updates."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
import time

ROOT = Path(__file__).resolve().parent


def docker(*args, capture=False, image=None):
    env = os.environ.copy()
    if image:
        env["NOOK_IMAGE"] = image
    result = subprocess.run(
        ["docker", *args], cwd=ROOT, env=env, check=True,
        text=True, stdout=subprocess.PIPE if capture else None, timeout=180,
    )
    return (result.stdout or "").strip()


def start(image=None):
    docker("compose", "up", "-d", "--wait", "--wait-timeout", "45",
           "--pull", "never", "nookd", image=image)


def deploy(local):
    if not local:
        docker("compose", "pull", "nookd")
    container = docker("compose", "ps", "-q", "nookd", capture=True)
    previous = None
    if container:
        old, health = docker("inspect", "-f", "{{.Image}} {{.State.Health.Status}}",
                             container, capture=True).split()
        config = json.loads(docker("compose", "config", "--format", "json", capture=True))
        new = config["services"]["nookd"]["image"]
        if health == "healthy":
            if old == docker("image", "inspect", "-f", "{{.Id}}", new, capture=True):
                print("Already running the healthy release", old, flush=True)
                return
            previous = "nookd-rollback:" + old.removeprefix("sha256:")
            docker("tag", old, previous)
    try:
        start()
    except subprocess.SubprocessError:
        if previous:
            print("Deployment failed, restoring", previous, file=sys.stderr)
            start(previous)
        raise


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--local", action="store_true", help="test an already built image")
    parser.add_argument("--watch", action="store_true", help="check every five minutes")
    options = parser.parse_args()
    while True:
        try:
            deploy(options.local)
        except (OSError, subprocess.SubprocessError) as exc:
            print(exc, file=sys.stderr)
            if not options.watch:
                sys.exit(1)
        if not options.watch:
            break
        time.sleep(300)

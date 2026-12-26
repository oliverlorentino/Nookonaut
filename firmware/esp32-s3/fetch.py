"""Fetch the upstream drivers and the IDF JSON test dependency at immutable commits, including licenses."""
from pathlib import Path
from subprocess import check_call, check_output

for name, repo, commit in [
    ("cJSON", "DaveGamble/cJSON", "c859b25da02955fef659d658b8f324b5cde87be3"),
    ("pololu", "pololu/vl53l0x-arduino", "9f3773cb48d4e4e844d689cfc529a06f96d1d264"),
    ("protocols", "espressif/esp-protocols", "b7f3de500a4fd4b58e4248093067058959833260"),
]:
    path = Path(__file__).resolve().parent / "deps" / name
    if not path.exists():
        check_call(["git", "init", "-q", path])
    git = ["git", "-C", path]
    if not (path / ".git" / "index").exists():
        check_call(git + ["fetch", "--depth=1", "https://github.com/" + repo + ".git", commit])
        check_call(git + ["checkout", "-q", "--detach", commit])
    if check_output(git + ["rev-parse", "HEAD"]).decode().strip() != commit or check_output(git + ["status", "--porcelain"]):
        raise SystemExit(f"Unexpected revision or local changes in {path}")

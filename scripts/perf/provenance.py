"""Checkout and toolchain fields shared by the local benchmark suites."""
import json
import subprocess


def capture(build_version):
    def read(*args):
        return subprocess.check_output(args, text=True).strip()

    toolchain = json.loads(read("go", "env", "-json", "GOOS", "GOARCH", "GOVERSION"))
    return dict(git_commit=read("git", "rev-parse", "HEAD"),
                dirty=bool(read("git", "status", "--porcelain", "--untracked-files=normal")),
                build_version=build_version, go_version=toolchain["GOVERSION"],
                os=toolchain["GOOS"], arch=toolchain["GOARCH"])

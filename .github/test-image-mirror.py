"""Exercise the release mirror against two independent, disposable registries."""

from contextlib import contextmanager
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tarfile
import tempfile
import time
from unittest.mock import patch

import mirror_images


def crane(*args):
    return subprocess.check_output(["crane", *args], text=True, timeout=30).strip()


@contextmanager
def registry(logfile):
    with logfile.open("w") as log, subprocess.Popen(
        ["crane", "registry", "serve", "--address", "127.0.0.1:0"], stderr=log
    ) as process:
        try:
            for _ in range(100):
                match = re.search(r"serving on port (\d+)", logfile.read_text())
                if match:
                    host = f"127.0.0.1:{match[1]}"
                    crane("catalog", host)
                    yield host + "/coredns"
                    return
                if process.poll() is not None:
                    break
                time.sleep(0.1)
            raise RuntimeError(f"Registry did not start: {logfile.read_text()}")
        finally:
            process.terminate()
            try:
                process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                process.kill()


def check_tag(source, destination, tag, arches):
    assert crane("digest", f"{source}:{tag}") == crane("digest", f"{destination}:{tag}"), tag
    children = json.loads(crane("manifest", f"{destination}:{tag}"))["manifests"]
    assert {m["platform"]["architecture"] for m in children} == set(arches), children
    for child in children:
        crane("validate", "--remote", f"{destination}@{child['digest']}")


def exercise(source, destination, tmp):
    layer = tmp / "layer.tar"
    marker = tmp / "marker"
    marker.write_text("mirror fixture\n")
    with tarfile.open(layer, "w") as archive:
        archive.add(marker, arcname="marker")
    crane("append", "-f", str(layer), "-t", f"{source}:seed")
    for arch in ("amd64", "arm64", "loong64"):
        crane("mutate", f"{source}:seed", "--set-platform", f"linux/{arch}", "-t", f"{source}:{arch}")
    crane("index", "append", "--docker-empty-base", "-m", f"{source}:amd64", "-m", f"{source}:arm64",
          "-t", f"{source}:1.0.0")
    crane("tag", f"{source}:1.0.0", "latest")

    mirror = [sys.executable, str(Path(mirror_images.__file__)), source, destination, "v1.0.0"]
    subprocess.run(mirror, check=True, timeout=60)
    check_tag(source, destination, "1.0.0", ["amd64", "arm64"])
    check_tag(source, destination, "latest", ["amd64", "arm64"])

    # Retry the old release after Docker Hub's latest has gained a platform.
    crane("index", "append", f"{source}:1.0.0", "-m", f"{source}:loong64", "-t", f"{source}:1.1.0")
    crane("tag", f"{source}:1.1.0", "latest")
    subprocess.run(mirror, check=True, timeout=60)
    check_tag(source, destination, "1.0.0", ["amd64", "arm64"])
    check_tag(source, destination, "latest", ["amd64", "arm64", "loong64"])

    # Advance the source while the old snapshot is being mirrored. Do not publish the stale tag.
    newer = crane("digest", f"{destination}:latest")
    crane("tag", f"{source}:1.0.0", "latest")
    moved = False

    def digest_during_release(ref):
        nonlocal moved
        value = crane("digest", ref)
        if ref == f"{source}:latest" and not moved:
            crane("tag", f"{source}:1.1.0", "latest")
            moved = True
        assert crane("digest", f"{destination}:latest") == newer
        return value

    with patch.object(mirror_images, "digest", digest_during_release):
        mirror_images.mirror_tag(source, destination, "latest")
    assert moved

    # A single runnable platform plus an unknown/unknown descriptor is not a multi-arch release.
    previous = crane("digest", f"{destination}:latest")
    crane("mutate", f"{source}:seed", "--set-platform", "unknown/unknown", "-t", f"{source}:metadata")
    crane("index", "append", "-m", f"{source}:loong64", "-m", f"{source}:metadata", "-t", f"{source}:latest")
    result = subprocess.run(mirror, capture_output=True, text=True, timeout=60)
    assert result.returncode != 0 and "not a multi-architecture image" in result.stderr, result
    assert crane("digest", f"{destination}:latest") == previous


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as directory:
        tmp = Path(directory)
        (tmp / "config.json").write_text('{"auths":{}}')
        os.environ["DOCKER_CONFIG"] = str(tmp)
        with registry(tmp / "source.log") as src, registry(tmp / "destination.log") as dst:
            exercise(src, dst, tmp)

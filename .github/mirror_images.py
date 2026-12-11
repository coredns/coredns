"""Mirror published multi-architecture images by digest, without rebuilding."""

import json
import re
import subprocess
import sys


def digest(ref):
    return subprocess.check_output(["crane", "digest", ref], text=True).strip()


def mirror_tag(source, destination, tag):
    src, dst = f"{source}:{tag}", f"{destination}:{tag}"
    for _ in range(3):
        expected = digest(src)
        snapshot = f"{source}@{expected}"
        index = json.loads(subprocess.check_output(["crane", "manifest", snapshot]))
        arches = {(m.get("platform") or {}).get("architecture") for m in index.get("manifests") or []}
        arches -= {None, "", "unknown"}
        if len(arches) < 2:
            sys.exit(f"Refusing to mirror {src}: not a multi-architecture image")

        # Stage the whole graph by digest before publishing a tag.
        staged = f"{destination}@{expected}"
        subprocess.run(["crane", "copy", snapshot, staged], check=True)
        current = digest(src)
        if current == expected:
            subprocess.run(["crane", "tag", staged, tag], check=True)
            actual = digest(dst)
            if actual != expected:
                sys.exit(f"{dst} has digest {actual}; expected {expected}")
            current = digest(src)
            if current == expected:
                print(f"{dst} = {expected} ({', '.join(sorted(arches))})")
                return
        if tag != "latest":
            sys.exit(f"{src} moved from {expected} to {current} during the copy")
        print(f"{src} moved during the copy; retrying", file=sys.stderr)
    sys.exit(f"{src} kept changing; rerun the mirror job")


if __name__ == "__main__":
    if len(sys.argv) != 4 or not re.fullmatch(r"v[0-9][A-Za-z0-9_.-]{0,127}", sys.argv[3]):
        sys.exit("Usage: mirror_images.py SOURCE_REPO DEST_REPO vVERSION")
    source, destination, release = sys.argv[1:]
    mirror_tag(source, destination, release[1:])
    # A retry for an older release must follow Docker Hub's live latest, not the event's version.
    mirror_tag(source, destination, "latest")

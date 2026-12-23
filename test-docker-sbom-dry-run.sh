#!/usr/bin/env bash
set -euo pipefail

# Exercise Makefile.docker's publish recipe without contacting Docker Hub.
MAKEFILE=${MAKEFILE:-Makefile.docker}
workflow=${WORKFLOW_FILE:-.github/workflows/docker.yml}
if ! grep -Fq 'Makefile.docker image-download' "$workflow"; then
    printf 'Docker release workflow must prepare contexts without building images\n' >&2
    exit 1
fi
if grep -Fq 'Makefile.docker release' "$workflow"; then
    printf 'Docker release workflow still builds local images before Buildx push\n' >&2
    exit 1
fi
commands=$(make --no-print-directory -n VERSION=1.2.3 DOCKER=coredns -f "$MAKEFILE" docker-push)

require() {
    if ! grep -Fq -- "$1" <<<"$commands"; then
        printf 'missing expected dry-run command fragment: %s\n' "$1" >&2
        exit 1
    fi
}

require 'cp Dockerfile build/docker/${arch}'
require 'docker buildx build --platform=${arch} --sbom=true --push'
require 'docker buildx imagetools create --tag coredns/coredns:1.2.3'
require '--tag coredns/coredns:latest'
require 'for arch in amd64 arm arm64 mips64le ppc64le s390x riscv64 loong64; do'
for arch in amd64 arm arm64 ppc64le s390x riscv64 loong64; do
    require "coredns/coredns:${arch}-1.2.3"
done
require 'curl -X DELETE'
require '/tags/${arch}-1.2.3/'
if grep -Fq 'coredns/coredns:mips64le-1.2.3' <<<"$commands"; then
    printf 'unsupported mips64le tag was added to the final multi-arch index\n' >&2
    exit 1
fi

if grep -Fq 'docker manifest ' <<<"$commands"; then
    printf 'legacy docker manifest commands remain in publish recipe\n' >&2
    exit 1
fi

printf 'Docker SBOM dry-run assertions passed.\n'

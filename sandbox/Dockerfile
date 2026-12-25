FROM debian:bookworm-slim AS base
RUN apt-get update && apt-get install -y --no-install-recommends libstdc++6 && rm -rf /var/lib/apt/lists/*
WORKDIR /work

FROM base AS build
RUN apt-get update && apt-get install -y --no-install-recommends build-essential bison flex libfl-dev
COPY source.tar.gz /tmp/
WORKDIR /build
RUN tar -xzf /tmp/source.tar.gz --strip-components=1
ARG JOBS=5
RUN make -j${JOBS} -C src/lib all && make -C src/apps/orbiter && strip src/apps/orbiter/orbiter.out

FROM base AS latex
RUN apt-get update && apt-get install -y --no-install-recommends texlive-latex-recommended texlive-pictures texlive-fonts-recommended cm-super-minimal && rm -rf /var/lib/apt/lists/*
USER 65534:65534

FROM base AS orbiter
COPY --from=build /build/src/apps/orbiter/orbiter.out /usr/local/bin/orbiter
# Orbiter draws posets by calling itself as orbiter.out.
RUN ln -s orbiter /usr/local/bin/orbiter.out
# Orbiter runs "magma FILE". Magma itself is on another machine, so this script
# asks the worker (magma_worker.go) with a marker line on stderr and waits on a
# pipe until the output file is in place. The nonce tells the worker that the
# line is not ordinary output.
COPY --chmod=755 <<'EOF' /usr/local/bin/magma
#!/bin/sh
if test -z "${MAGMA_NONCE:-}"; then echo "Magma is not available here." >&2; exit 1; fi
if test "$#" -ne 1; then echo "usage: magma FILE" >&2; exit 2; fi
pipe=/tmp/magma.$$
mkfifo "$pipe" || exit 1
printf '@magma:%s:%s %s\n' "$MAGMA_NONCE" "$$" "$1" >&2
read -r verdict <"$pipe"
rm -f "$pipe"
if test "$verdict" != ok; then echo "Magma gave no answer for $1." >&2; exit 1; fi
EOF
USER 65534:65534

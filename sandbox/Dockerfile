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
USER 65534:65534

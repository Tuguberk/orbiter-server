# Web portal and worker in one image. The job sandboxes are separate images
# (sandbox/Dockerfile) that the worker starts through the Docker socket.
FROM oven/bun:1.1.44 AS web
WORKDIR /src
COPY package.json bun.lockb tsconfig.json ./
RUN bun install --frozen-lockfile --ignore-scripts
COPY web web
COPY public public
RUN bun node_modules/typescript/bin/tsc && bun run build

FROM golang:1.25-bookworm AS build
RUN apt-get update && apt-get install -y --no-install-recommends libsqlite3-dev && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY examples examples
RUN go build -tags libsqlite3 -trimpath -o /orbiter-server .

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends libsqlite3-0 ca-certificates && rm -rf /var/lib/apt/lists/*
# The worker talks to Docker with the CLI only.
COPY --from=docker:29-cli /usr/local/bin/docker /usr/local/bin/docker
COPY --from=build /orbiter-server /opt/orbiter/orbiter-server
COPY --from=web /src/public /opt/orbiter/public
RUN mkdir /data && chown 10001:10001 /data
WORKDIR /opt/orbiter
USER 10001:10001
ENV DATA_DIR=/data
VOLUME /data
CMD ["/opt/orbiter/orbiter-server"]

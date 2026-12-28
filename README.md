# Orbiter Server

**A self-hosted web portal and email gateway for running [Orbiter](https://github.com/abetten/orbiter) computations in isolated containers.**

Orbiter is a powerful C++ toolkit for combinatorial objects, finite fields, groups and graphs. It is also tedious to compile and awkward to hand to students. Orbiter Server removes that barrier: people send commands by **email** or type them in a **live browser editor**, and get text output, CSV tables and compiled PDF reports back. Nobody installs Orbiter or LaTeX.

<p align="center">
  <img src="docs/screenshots/sessions.jpg" alt="Live session: command editor, files panel and streaming output" width="900">
</p>

## Features

- **Live sessions.** A browser workspace with a command editor, a files panel and a streaming terminal. Run a script, watch the output arrive while it runs, stop it, and preview what it produced. Sessions autosave and you can keep several open.
- **Email interface.** Send a plain-text email and receive the results by reply, including CSV and PDF attachments. Reply to a result to continue from its files. Nothing to install and no account flow beyond being on the approved list.
- **Multi-step pipelines.** Steps run in order in one directory, so a step can read files an earlier step wrote.
- **File preview.** CSV (as a table), PDF, images and text open inside the page. Uploaded files and generated results appear side by side.
- **Isolated execution.** Every job runs in a throw-away Docker container with no network, a memory and CPU limit (2 GiB and 1 CPU by default, configurable), a process limit and a 30-minute timeout. TeX sources are compiled to PDF in a separate container.
- **Roles.** Admins manage members and see every job. Users see only their own work.
- **Fair scheduling.** The worker runs one or several jobs at once (configurable) and picks the user who has waited longest. A user never has two jobs running at once, so one person cannot take every slot.
- **Small footprint.** One Go binary, SQLite, and a small React front end. No message broker, no external database.

## Screenshots

| Jobs | Members |
|---|---|
| ![Job dashboard](docs/screenshots/jobs.jpg) | ![Member management](docs/screenshots/members.jpg) |
| **PDF preview in a session** | **Built-in help and examples** |
| ![PDF preview](docs/screenshots/session-pdf.jpg) | ![Help panel](docs/screenshots/session-help.jpg) |

<details>
<summary>Email submission guide</summary>

![Submission guide](docs/screenshots/guide.jpg)

</details>

## How it works

```mermaid
flowchart LR
    U[Browser] -->|HTTPS| W[Web process<br/>Go + React]
    M[Email] -->|Resend webhook| W
    W <--> DB[(SQLite)]
    K[Worker process] <--> DB
    K -->|docker run| O[Orbiter container<br/>no network]
    K -->|docker run| T[pdfLaTeX container<br/>no network]
    K -->|reply with results| R[Resend API]
```

There are two processes that share one SQLite file:

- **`orbiter-server`** serves the portal and API and receives inbound email webhooks. It never touches Docker.
- **`orbiter-server worker`** is the only process allowed to use Docker. It claims queued jobs, runs them in containers, collects result files, and delivers replies.

Splitting them keeps the internet-facing process unprivileged. The processes do not poll each other every second. When a job is queued the web process pokes the worker through a named pipe (`wake` in the data directory), and when a job finishes the worker pokes the web process (`deliver`) so the result e-mail goes out immediately. An idle system only wakes up about once a minute as a safety net, and the browser refreshes the job list every 30 seconds (every 5 seconds only while a job is queued or running). One worker process is enforced with a file lock. It can run several jobs at once, see [Resource profile](#resource-profile).

## Quick start (local)

You need Go 1.25+, a C compiler with the SQLite development library (3.35+), Make, [Bun](https://bun.sh), curl, and Docker with cgroup v2.

```sh
make images                    # builds the Orbiter and TeX sandbox images (first time only)
make all test integration      # builds the front end and server, runs the tests
make dev                       # web + worker on http://127.0.0.1:8090
```

Open <http://127.0.0.1:8090> and sign in as **`admin@example.test`** with password **`orbiter-local`**. Local mode sends no real email, binds to `127.0.0.1` only, and keeps its data in `var/preview`. `make samples` fills the dashboard with example jobs. Do not expose a local-mode port to a network.

If the machine is short on RAM, build the images with `make images JOBS=2`.

`make images` downloads the pinned Orbiter source revision from GitHub and compiles it inside Docker. Nothing from the upstream project is vendored in this repository.

## Using it

### Sessions (in the browser)

1. Open **Sessions** and create a session with **+**.
2. Write Orbiter commands in the editor. Leave out the program name: `-v 2 -define S -set -here "2,3,5,7" -end` is enough.
3. Press **Run** (<kbd>⌘</kbd>/<kbd>Ctrl</kbd> + <kbd>Enter</kbd>). Output streams live. **Stop** cancels.
4. Upload data files in the **Files** panel and refer to them by name.
5. Files your commands create appear under **Results**. Click one to preview it.
6. The **?** button opens a panel with usage notes, limits and ready-made examples you can insert.

A line that starts with `orbiter` begins a new step, other lines continue the current one, and `#` starts a comment. Steps share one directory.

```text
# Export a graph, then select one column of the result
orbiter -v 2 -define G -graph -Hamming 3 2 -end
  -with G -do -graph_theoretic_activity -export_csv -end
orbiter -v 2 -csv_file_select_cols Hamming_3_2.csv _one C0
```

Labels and `MAKE` lines work here as they do in e-mail, see [Labels](#labels) and [Makefiles](#makefiles). When a makefile is among the session's files, a single target can also be run on its own without changing the saved commands.

Session runs are ordinary jobs that are hidden from the Jobs list and have their own quota.

### Email

Send a plain-text message from an approved address to the inbox address. The subject becomes the job name.

```text
BEGIN ORBITER
-v 3 -define F -finite_field -q 5 -end
-with F -do -finite_field_activity -cheat_sheet_GF -end
END ORBITER
```

The reply contains the terminal output, CSV files, the TeX source and a compiled PDF. The **Submission guide** page in the portal explains every feature and has examples that you can send, copy or open in a session.

- Start each step with `orbiter`, `orbiter.out` or `$(ORBITER)`, or separate steps with a line containing only `---`. Quote arguments that contain spaces.
- Attach input files (up to 8, 4 MiB in total, unique names). Use them by name in the commands.
- A step that exits with a non-zero status stops the sequence and the log is included in the reply. Every TeX report that was written is still compiled to PDF where possible.
- Add `ESTIMATE 3m` before the first command to declare the expected runtime. Estimates above 30 minutes are rejected before a container starts.
- A recipe such as [`examples/reflections.orb`](examples/reflections.orb) can be pasted in as it is. All its commands run in order, and the `pdflatex` and `open` lines are skipped because PDFs are compiled automatically. To choose among several targets, use a [`MAKE` line](#makefiles).

### Labels

Give long data a name on a line of its own and write `$(NAME)` where you need it. This works in e-mail and in sessions.

```text
MY-SET="1, 2, 3, 5, 8, 13"   # element numbers
orbiter -v 2 -define S -set -here $(MY-SET) -end -print_symbols
```

- Names may contain letters, digits, `_`, `-` and `.`, and may start with a digit. `${NAME}` means the same as `$(NAME)`.
- A label may use other labels, and it may be defined after the line that uses it. If a label is defined twice, the last definition counts.
- In a definition, text after `#` is a comment, except inside quotation marks.
- A label that is not defined, or that refers to itself, stops the job before it starts, with a message that names it. Other uses of `$(...)`, such as `$(shell ...)`, are refused.
- `$(ORBITER)` and `$(ORBITER_EXE_PATH)` are set by the server and cannot be changed.
- The text of a job may have 256 KiB, and all its commands together 512 KiB after the labels are filled in. A single argument may have 120 KiB, and a job 10,000 arguments. Put larger data into an input file.

### Makefiles

Attach your makefile to the e-mail (or upload it to the session) and name the targets to run:

```text
BEGIN ORBITER
MAKE report
END ORBITER
```

- `MAKE` is written in capitals at the start of a line. It takes one or more targets. You can use several `MAKE` lines and mix them with ordinary commands. They run in order.
- The file may be called `makefile`, `Makefile` or `GNUmakefile`, or end in `.mk` or `.makefile`. With several makefiles, or with another file name, write `MAKE -f graphs.mk target`. Put a name that contains spaces in quotation marks.
- You can also paste the makefile into the job, together with the `MAKE` line. Then only the named targets run.
- Prerequisites that are targets run first, once for each `MAKE` line.
- `NAME=value` lines in the job replace the values in the makefile.
- In a target, only lines that start with `$(ORBITER)` or `orbiter` run. `pdflatex`, `open` and `echo` lines are skipped. Any other command, such as `cp` or `rm`, and shell features such as `>` or `&&`, stop the job before it starts with a message that names the target. Neither make nor a shell is run.
- Conditional parts (`ifeq`, `ifdef`, `define`) are not supported, and `include` lines are ignored.
- In a reply, the makefile of the earlier job is still available.

### Continuing a conversation

Reply to a result e-mail with a new command block to carry on from that job. The new job starts with the earlier job's input files and result files, plus anything you attach to the reply, so it can read what the first one wrote:

```text
BEGIN ORBITER
-v 2 -csv_file_select_cols Hamming_3_2.csv _one C0
END ORBITER
```

- The result is sent as a reply in your own conversation: the subject is yours with `Re:`, and the `In-Reply-To` and `References` headers put it under your message, so the whole exchange is one thread in your mail app.
- A reply continues the latest job of that conversation, found through the message ids in its `References` header. A reply to a message that started no job of yours is ignored. The `[Orbiter #N]` token in the subject of older result e-mails still works.
- If you reply while the previous job is still running, you get a notice to wait for its result.
- Only your own finished jobs can be continued, for 7 days after they ended (the retention period). Anything else gets one generic "not available" notice.
- Files carry over, not memory: Orbiter objects defined in an earlier job are gone, so write what you need later to a file. Earlier PDFs are not carried, they are rebuilt from the TeX source. New attachments replace carried files of the same name, and results replace inputs.
- At most 50 files and 4 MiB are carried. Files that do not fit are listed at the top of the job's output.
- Quoted text is ignored (lines starting with `>`), and the markers must stand alone on their line, so the quoted earlier message never counts as a second block. If your mail client does not mark quotes, delete the quoted text.
- A continuation counts towards the usual 10 jobs per 24 hours and shows as "Continues #N" in the portal.

The commands are read from the plain-text part of the message. If a mail system sends only HTML, the text is rebuilt from it. No-break spaces, typographic quotes, Windows line ends and trailing spaces are cleaned up first, so a block pasted through a school or corporate mail system still works.

Results go to the approved sender, and everyone else in To or CC of the original message is copied on the answer. Mail from unknown, pending, rejected or blocked senders, replies to anything other than an Orbiter result, and messages that do not list the inbox as a recipient are discarded without being opened or answered.

## Limits

| | Email | Sessions |
|---|---|---|
| Run time (all steps and PDF builds) | 30 min | 30 min |
| Memory / CPU per job | 2 GiB / 1 vCPU (default) | same, see [Resource profile](#resource-profile) |
| Network inside the container | none | none |
| Input files | 8, 4 MiB total | 50, 4 MiB total |
| Text of a job | 256 KiB | 256 KiB |
| Result files | 50, 100 MiB total | 50, 100 MiB total |
| Quota | 10 requests per 24 h, 2 waiting | 100 runs per 24 h, 1 active, 15 sessions |
| Live output in the page | n/a | first 256 KiB (full log downloadable) |

At most 20 MiB of results are attached to the result e-mail; larger files stay downloadable in the portal ("Download in Jobs").

Job metadata is kept for 30 days. Commands, logs, inputs and results become inaccessible 7 days after the job finishes and are removed by a cleanup that runs every five minutes.

Programs that are not in the image, such as GAP, cannot be used. Magma works through a connected machine, see [Remote Magma](#remote-magma).

## Remote Magma

Some Orbiter functions (conjugacy classes, normalizers, centralizers, subgroup lattices) call [Magma](http://magma.maths.usyd.edu.au/), which is commercial and not part of the images. Instead, a machine that has Magma connects to the portal, takes the Magma files that jobs produce, runs them and sends the output files back. Orbiter itself is not changed, and every approved member can use it.

**Whoever connects a machine must make sure that their Magma licence allows serving the portal's users.**

### Connecting a machine

1. As an admin open **Members**, enter a name under **Magma** and press **Add machine**. The token is shown once. Use one token per machine.
2. Install the client, a small C++ program with its own repository, [orbiter-magma-client](https://github.com/Tuguberk/orbiter-magma-client#installation), on that machine and start it with the portal's address and the token. The machine only makes outgoing HTTPS connections, so it needs no open port.
3. The list shows whether it is connected, when it was last seen and how many tasks it has done. **Remove** makes its token invalid at once, and its current task goes to another machine.

Several machines can be connected. Each works on one task at a time.

### How it works

```mermaid
sequenceDiagram
    participant O as Orbiter container
    participant K as Worker
    participant W as Web process
    participant M as Magma machine
    M->>W: GET /magma/v1/task (held up to 50 s)
    O->>K: "magma FILE" prints a marker on stderr
    K->>O: docker exec: read FILE
    K->>W: magma_tasks (SQLite) + pipe
    W->>M: the Magma code
    M->>W: POST the output file
    W->>K: magma_answers (SQLite) + pipe
    K->>O: docker exec: write the output file, continue
```

- The container keeps its restrictions, including having no network. `magma` in the image is a short script that asks the worker and waits.
- Some Orbiter functions stop after calling Magma and expect to be started again. When a step fails but Magma gave it a new answer, the step is run again (up to 20 times), and the log says so.
- If no machine has been seen for a minute, the call fails at once with "This step needs Magma, but no Magma machine is connected right now." Otherwise the job waits, within its normal 30 minutes and occupying its worker slot. Cancelling a job cancels its task unless another job needs the same one.
- A machine that goes silent for a minute loses its task to the next one. After three attempts the call fails.
- The reverse proxy must allow requests of 50 seconds, and uploads of up to 32 MiB.
- The [protocol](https://github.com/Tuguberk/orbiter-magma-client#the-protocol) is described with the client. Installed clients are not updated together with the portal, so a change that breaks them needs new paths (`/magma/v2/...`), and the old ones must keep working for a while.

### Stored answers

Magma may list the same classes or generators in a different order each time, while Orbiter numbers objects by that order. So the first answer to a Magma file is stored under the SHA-256 of the file, and the same file gets this answer from then on, whichever machine computed it. Jobs that need the same file at the same time share one task. Failures and empty answers are not stored.

The store holds up to 512 MiB. When it is full, the answers that have not been used for the longest time are deleted, and a deleted one may come back in a different order. Stored answers are not subject to the 7-day retention: they contain the output and the hash, but neither the Magma code nor who asked.

### Security

- Tokens are 32 random bytes and only their hash is stored. A token gives access to the task routes and nothing else.
- Members can influence the Magma code, and a determined one can write it freely. **The machine's owner should treat it as untrusted input**: the client checks it against an allow-list before running it, and it should run as an unprivileged account.
- The server accepts a Magma file of at most 8 MiB with one plain output file name, a result of at most 32 MiB and an error text of at most 8 KiB. A member has at most one task at a time, because their jobs run one after the other.
- Whoever runs a connected machine sees the Magma files and determines the answers, so connect only machines you trust.

### Protocol (version 1)

Every request carries `Authorization: Bearer <token>`. An unknown token gets 401.

| Request | Answer |
|---|---|
| `GET /magma/v1/task` | 200 with the Magma code, `X-Task-Id` and `X-Time-Limit` (seconds), or 204 after 50 s without work. A task the machine still had is given up |
| `GET /magma/v1/task/<id>` | Keep-alive, every 15 s while computing. 200 to go on, 410 to stop |
| `POST /magma/v1/task/<id>/result` | The output file. 200 when stored, 410 when no longer wanted, 413 when too large |
| `POST /magma/v1/task/<id>/error` | A text for the job's owner. 200 or 410 |

## Deployment

The reference setup is a Linux server with Docker, any TLS reverse proxy (nginx, Traefik, Caddy, Cloudflare Tunnel...) and [Resend](https://resend.com) for inbound and outbound email. The web and worker processes run under systemd and are not containerised. Only the jobs run in Docker.

### 1. Email and DNS

1. Point an `A` record (and `AAAA` if you have IPv6) for your hostname, for example `orbiter.example.org`, at the server.
2. In Resend, add the domain, enable sending and receiving, and create the DNS records it displays (MX, SPF, DKIM). Keep MX and verification records DNS-only (not proxied).
3. Forward the `email.received` event to `https://orbiter.example.org/webhooks/resend`.
4. Create an API key that can read received mail and send mail, and note the webhook signing secret. Give both to the web service only. The system clock must be accurate for signature checks.

### 2. Configuration

Copy `.env.example` to `/etc/orbiter.env`, root-owned with mode `0600`.

| Variable | Meaning |
|---|---|
| `ORIGIN` | Public URL, used in links and for CSRF checks |
| `LISTEN` | Listen address. Keep it on loopback behind the proxy |
| `INBOX` | Address that receives submissions |
| `RESEND_FROM` | Sender used for replies, e.g. `Orbiter <orbiter@orbiter.example.org>` |
| `CLIENT_IP_HEADER` | Header that carries the client IP when behind a reverse proxy (see Install) |
| `ADMIN_EMAIL` | The owner account. It cannot be removed, blocked or demoted |
| `ADMIN_PASSWORD` | Owner password, at least 8 characters. Required in production |
| `RESEND_API_KEY` | Resend API key |
| `RESEND_WEBHOOK_SECRET` | Resend webhook signing secret |
| `DATA_DIR` | Directory holding the SQLite database |

Never set `LOCAL_MAIL` in production: it disables outgoing mail and relaxes cookie security.

### 3. Install

Build on a machine with the target CPU architecture, then copy `orbiter-server` and `public/` to `/opt/orbiter`. Do not copy a macOS binary to Linux.

```sh
sudo groupadd --system orbiter
sudo useradd --system --gid orbiter --shell /usr/sbin/nologin orbiter-web
sudo useradd --system --gid orbiter --shell /usr/sbin/nologin orbiter-worker
sudo usermod -aG docker orbiter-worker        # the worker is the only account with Docker access

sudo install -d -m 2770 -o orbiter-web -g orbiter /var/lib/orbiter
sudo touch /var/lib/orbiter/orbiter.db
sudo chown orbiter-web:orbiter /var/lib/orbiter/orbiter.db
sudo chmod 0660 /var/lib/orbiter/orbiter.db

sudo install -m 0644 deploy/orbiter-*.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now orbiter-web orbiter-worker
```

Put a reverse proxy in front of the web process. It must terminate TLS, forward everything to `LISTEN` (default `127.0.0.1:8090`, change the port if it is taken), and pass the real client address in a header. Then set `CLIENT_IP_HEADER` to that header's name (`X-Forwarded-For`, `X-Real-IP` or `CF-Connecting-IP`). Without it all visitors share the proxy's address, and the login rate limit (60 attempts per 10 minutes per address) applies to everyone together. The header is only trusted when the request comes from a loopback or private address, so the proxy must run on the same host or private network. The Resend webhook path `/webhooks/resend` must be reachable from the internet.

Membership in the `docker` group is effectively root on the host. Dedicate the machine to this service, and keep the application directory and images read-only for the service accounts.

**E-mail quota.** Resend's free plan allows 100 e-mails per day, and received mail counts as well as sent mail, so each e-mailed job uses two. When the provider answers that a limit is reached, results are kept and sent after the limit resets (midnight UTC for the daily quota) without using up their retries, and the job shows "Delayed, e-mail limit reached". Session runs send no e-mail. Results can always be downloaded from the portal.

### 3b. Alternative: Docker Compose behind Traefik

If the server already runs a Traefik reverse proxy on an external Docker network, use [`compose.yaml`](compose.yaml) instead of systemd. It runs the web portal and the worker as two containers from one image. The web container joins the proxy network and publishes no host port. The worker has no network and gets the Docker socket (see Security model).

```sh
# 1. Sandbox images. The Orbiter build is heavy: on a shared server limit it with a dedicated builder.
mkdir -p .build/images && curl -L https://codeload.github.com/abetten/orbiter/tar.gz/f341390e0069dd7e26c62147e5d23261be7dca4f -o .build/images/source.tar.gz
docker buildx create --name orbiter-build --driver docker-container --driver-opt memory=3g --driver-opt cpuset-cpus=0-1
docker buildx build --builder orbiter-build --load -f sandbox/Dockerfile --target orbiter --build-arg JOBS=2 --label org.opencontainers.image.revision=f341390e0069dd7e26c62147e5d23261be7dca4f -t orbiter-engine:pilot .build/images
docker buildx build --builder orbiter-build --load -f sandbox/Dockerfile --target latex -t orbiter-tex:pilot .build/images
docker buildx rm orbiter-build

# 2. Configuration: copy .env.example to .env (mode 0600) and fill it in,
#    including DOMAIN, DOCKER_GID and CLIENT_IP_HEADER.
# 3. Start
docker compose up -d --build
```

Set `CLIENT_IP_HEADER=CF-Connecting-IP` when the site sits behind Cloudflare, and attach a middleware that only admits your CDN through `TRAEFIK_MIDDLEWARES` if you do not want the origin reachable directly. After an upgrade run `docker compose up -d --build`, which restarts both services.

### 4. Resource profile

By default the worker runs one job at a time with 2 GiB and 1 CPU, which suits a dedicated server. On a small or shared test machine, give it smaller limits and let a few jobs run side by side. Copy [`deploy/orbiter-worker.env.example`](deploy/orbiter-worker.env.example) to `/etc/orbiter-worker.env` and restart the worker.

| Variable | Default | Allowed | Meaning |
|---|---|---|---|
| `WORKER_SLOTS` | 1 | 1 to 8 | Jobs that may run at the same time |
| `JOB_MEMORY_MB` | 2048 | 128 to 2048 | Memory limit per Orbiter job |
| `JOB_CPUS` | 1 | 0.1 to 1 | CPU limit per job |
| `TEX_MEMORY_MB` | 1024 | 128 to 1024 | Memory limit for a PDF build |
| `WORKER_POLL_SECONDS` | 60 | 5 to 3600 | Safety-net poll while idle. Jobs normally start at once because the web process wakes the worker |

Peak use is about `WORKER_SLOTS` x the per-job limits, so `3 / 512 / 0.5` needs roughly 1.5 GiB of RAM and 1.5 CPU in the worst case, and usually far less. A job that exceeds its memory limit is killed and the run reports "CPU or memory limit reached" with the limit. Heavy computations run proportionally slower with less CPU, and the 30-minute limit still applies. Invalid values stop the worker at start-up. The portal's help page shows the active limits.

### 5. Operate

- Logs: `journalctl -u orbiter-web -u orbiter-worker`.
- Restart **both** services after an upgrade. The web process serves the new front end immediately, but the worker keeps running old code until restarted.
- Backups contain commands, logs, uploaded files and password hashes. Encrypt them and decide on a retention period. For an online SQLite backup use `sqlite3 /var/lib/orbiter/orbiter.db ".backup /safe/dir/orbiter.db"`. Stop both services when restoring.
- Verify the setup end to end before inviting people: sign in as the owner, add a second account, send a real email, and check the recipient's inbox. A `sent` status only means Resend accepted the message.

## Security model

- Passwords are hashed with PBKDF2-SHA256 (600,000 iterations). Logins are rate limited per address and per IP. Sessions are `HttpOnly`, `SameSite=Lax` cookies, and `Secure` outside local mode.
- Changing a member's password signs them out everywhere.
- Containers run as an unprivileged user with no network, memory, CPU and process limits, and a time limit.
- Files are served with a strict Content-Security-Policy. Only PDFs and common image types may be displayed inline. Everything else, including HTML and SVG, is forced to download.
- Webhooks are verified against the Resend signature and rejected if the timestamp is more than five minutes off. State-changing API calls must come from the configured origin with a JSON content type.
- The internet-facing web process has no Docker access. The worker has no listening port and its systemd unit restricts it to Unix sockets (needed for Docker) only.

**Know the trade-off:** the worker account must be in the `docker` group, which is equivalent to root on that host. The containers are tightly restricted, but a container escape or a bug in how the worker handles job output would expose everything else on the machine. Run this on a dedicated server, or give the worker rootless Docker or its own Docker daemon, before opening it to people you do not trust. Registration is by approval only, so for a small invited group the risk is limited.

If you find a vulnerability, please report it privately rather than in a public issue.

## Development

```text
main.go, api.go       HTTP server, schema, authentication, JSON API
workspace.go          Sessions: workspaces, uploads, runs, live output
mail.go, command.go   Inbound email parsing and the Resend client
inputs.go, pipeline.go  Attachments, multi-step command plans and labels
makefile.go           Reads makefiles and plans MAKE lines
worker.go, terminal.go  Job runner, Docker invocation, live transcript
magma.go, magma_worker.go  Remote Magma: task routes and store, container side
web/                  React front end (TypeScript), bundled into public/app.js
sandbox/Dockerfile    Orbiter and pdfLaTeX images, magma script
Dockerfile, compose.yaml   container image and Compose deployment
deploy/               systemd units and worker limits example
```

```sh
make test                      # vet and unit tests, no Docker required
make integration               # real Orbiter and TeX containers, local mail stub
ALL_FIELDS=1 make integration  # extended test over many finite fields
ENGINE_IMAGE=my:tag make integration  # run the Magma tests with another Orbiter image
make frontend                  # type-check and bundle the front end
```

After front-end changes run `make frontend`. When iterating on the UI, `bun run build` rebuilds `public/app.js` and a hard reload picks it up.

Tests never send real email.

## Status

This was built as a pilot for teaching and research groups. It has been tested end to end on Linux ARM64 with images built from the pinned Orbiter source. A clean-VPS install with real DNS and email delivery should be validated in your own environment before you rely on it. Known limits: Docker access as described under Security model, no queue priority beyond fair ordering, no self-service password change, and no audit log.

## Acknowledgements

Orbiter is developed by Anton Betten and contributors. Orbiter Server is an independent project and is not affiliated with or endorsed by them. It builds Orbiter from the upstream source at a pinned revision and does not redistribute it.

## License

A license has not been chosen yet. See [LICENSE](LICENSE) once it is added.

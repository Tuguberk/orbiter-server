# orbiter-magma-client

Orbiter sometimes needs Magma, for example for conjugacy classes and
normalizers. The Orbiter server has no Magma. This small program runs on a
computer that has it:

1. It asks the server for work. The connection goes out from your computer, so
   you do not open a port.
2. It gets a Magma program that Orbiter wrote, and checks it.
3. It runs the program in Magma, in a new private directory.
4. It sends back the one file that the program wrote.

Your Magma, its licence and your passwords stay on your computer.

> **State of testing.** The client has been tested only against a stand-in
> (`test/fake_magma.py`), **not yet against the real Magma**. Please begin with
> the test in "Set-up" below.

> **Your licence.** Whoever runs this client must make sure that their Magma
> licence allows it. Clause G7 of the
> [Simons agreement](https://magma.maths.usyd.edu.au/magma/simons_details) says
> that a registered platform may not be used to provide access to Magma for
> users who are neither employees, students or affiliates of the participating
> organization. The client cannot check who the users of the server are. If you
> are not sure, ask the Magma group first.

## What it can and cannot do on your computer

The programs come from a server that students use, and Magma itself can run
shell commands and open files. So the client accepts only what it knows.

- Every word, string and symbol of a program must be in a short list in
  `src/check.cpp`. Commands such as `System`, `Pipe`, `Open`, `Read`, `load` and
  `eval` are not in the list. Comments are refused too, as Orbiter writes none.
- A program can write one output file, with a plain name, in its own directory.
  The directory is always removed.
- Magma runs with a memory limit and a time limit. At the time limit, on
  cancellation and when the client stops, Magma and all its children are killed.
- The server gets the output file, or an error message with the end of Magma's
  messages. Absolute paths are taken out of it. If Magma does not start at all,
  its messages stay in your log.
- The client sends its token only over https, and it checks the certificate.

It is not a sandbox: Magma runs under your account, and the check is what
protects you. For more distance, use a separate account for the client. Magma
uses one processor core and up to `--memory-mb` of memory while a task runs.
There is one task at a time.

## Build

You need a C++17 compiler, make and libcurl (on Debian and Ubuntu:
`g++ make libcurl4-openssl-dev`; on macOS the command line tools are enough).

    make
    make test             # needs python3, takes about 20 seconds
    make test-sanitized   # the same with address and undefined-behaviour checks

## Set-up

First try your Magma without a server. This must print 5, then five lines with
the classes of Sym(4), then their normalizers:

    ./orbiter-magma-client --run test/accepted/Sym_4_classes.magma --magma /usr/local/bin/magma

Then store the token that you got from the administrator of the server, and
start the client:

    (umask 077; cat > ~/.orbiter-magma-token)     # paste, Enter, Ctrl-D
    ./orbiter-magma-client --server https://orbiter.example.org \
        --token-file ~/.orbiter-magma-token --magma /usr/local/bin/magma

`--magma` can be left out if `magma` is in your `PATH`. `--memory-mb` changes the
memory limit (default 2000). Ctrl-C stops the client.

If the server or the network is away, the client tries again after 1, 2, 4, ...
up to 60 seconds. It stops by itself only if the server refuses the token.

## Running it permanently

**With systemd** (Linux). Copy the client to `~/bin` and write this to
`~/.config/systemd/user/orbiter-magma-client.service`:

    [Unit]
    Description=Runs Magma for the Orbiter server

    [Service]
    ExecStart=%h/bin/orbiter-magma-client --server https://orbiter.example.org --token-file %h/.orbiter-magma-token --magma /usr/local/bin/magma
    Restart=on-failure
    RestartSec=30
    RestartPreventExitStatus=2

    [Install]
    WantedBy=default.target

Then:

    systemctl --user daemon-reload
    systemctl --user enable --now orbiter-magma-client
    loginctl enable-linger              # keeps it running when you log out
    journalctl --user -u orbiter-magma-client -f       # shows the log

Exit code 2 means wrong options or a refused token. A restart does not help
there, so systemd does not try.

**With tmux** (Linux and macOS), until the next reboot:

    tmux new -d -s magma './orbiter-magma-client --server https://orbiter.example.org --token-file ~/.orbiter-magma-token'
    tmux attach -t magma                # Ctrl-B D leaves it running

## When Orbiter gets a new Magma call

The client refuses the new program and names the first thing it does not know:

    $ ./orbiter-magma-client --check new.magma
    new.magma: refused, line 5: 'Stabilizer' is not allowed

1. Add the name to `allowed_names` in `src/check.cpp`. Strings and symbols have
   their own tables next to it.
2. Copy the program to `test/accepted/`, change the number of files in
   `test_accepted_files`, and run `make test`.

Never add a name that reaches files, other programs or the evaluator. Look it up
in the Magma handbook if you are not sure.

## The source

| File | Task |
|---|---|
| `src/check.cpp` | decides whether a program may run (the allow-list) |
| `src/runner.cpp` | runs Magma in a child process with its limits |
| `src/http.cpp` | requests to the server, with libcurl |
| `src/main.cpp` | options, log and the main loop |

`check.cpp` and `runner.cpp` know nothing about the server, so they could be used
in Orbiter as they are. The runner puts a line before and after each program.
The line after it proves that the program ran to its end. Without it, a result
that was cut off by an error could be taken for a complete one.

`test/mock_server.py` is a small server for trying the client by hand; its first
lines say how.

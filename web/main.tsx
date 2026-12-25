import React, { useState, useEffect, useRef } from "react";
import { createRoot } from "react-dom/client";
import Sessions from "./sessions";
import { examples } from "./examples";
import { resources } from "./limits";
import {
  Orbit,
  Activity,
  Layers,
  CheckCircle2,
  Users,
  BookOpen,
  LogOut,
  Copy,
  Search,
  Pause,
  Play,
  Mail,
  ArrowRight,
  ArrowUpRight,
  ChevronRight,
  RefreshCw,
  Download,
  Clock3,
  X,
  UserPlus,
  ShieldCheck,
  KeyRound,
  Trash2,
  SquareTerminal,
  Plus,
  PanelLeftClose,
  PanelLeftOpen,
  User as UserIcon,
  ListFilter,
  ChevronDown,
  Ban,
  Check,
  Terminal,
  FileText,
} from "lucide-react";

async function api(path: string, body?: object) {
  const r = await fetch(
    "/api/" + path,
    body
      ? {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(body),
        }
      : {},
  );
  if (!r.ok) throw Error((await r.text()) || "Unable to reach the service");
  return r.json();
}
const date = (v: number) =>
  v
    ? new Date(v * 1000).toLocaleString("en-GB", {
        day: "2-digit",
        month: "short",
        hour: "2-digit",
        minute: "2-digit",
      })
    : "—";
const label = (s: string) =>
  s.replaceAll("_", " ").replace(/^./, (x) => x.toUpperCase());
function Brand() {
  return (
    <div className="brand">
      <Orbit size={31} strokeWidth={1.8} />
      <span>Orbiter</span>
    </div>
  );
}
function Art() {
  return (
    <svg
      className="art"
      viewBox="-220 -170 440 340"
      fill="none"
      aria-hidden="true"
    >
      {Array.from({ length: 27 }, (_, i) => (
        <ellipse
          key={i}
          rx="176"
          ry="68"
          transform={`rotate(${i * 4 - 52}) translate(${Math.sin(i * 0.24) * 20},0)`}
          stroke="currentColor"
          strokeWidth=".85"
          opacity={0.4 + i * 0.016}
        />
      ))}
      {[
        [112, 79],
        [-117, -54],
        [43, -111],
        [-40, 118],
        [146, -84],
      ].map(([x, y]) => (
        <circle key={x} cx={x} cy={y} r="5" fill="currentColor" />
      ))}
    </svg>
  );
}
function Login({ data, refresh }) {
  const [email, setEmail] = useState(""),
    [password, setPassword] = useState(""),
    [error, setError] = useState(""),
    [busy, setBusy] = useState(false);
  async function submit(e) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await api("login", { email, password });
      await refresh();
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy(false);
    }
  }
  return (
    <main className="welcome">
      <section className="splash">
        <Brand />
        <Art />
        <div>
          <div className="eyebrow">Computational mathematics</div>
          <h1>Orbiter Studio</h1>
          <p>
            Write and run Orbiter computations in live sessions or by email,
            collect reports and track your jobs from any computer.
          </p>
        </div>
      </section>
      <section className="gate">
        <form onSubmit={submit}>
          <div className="gateicon">
            <Mail />
          </div>
          <h1>Sign in</h1>
          <p>Use the email address and password your administrator gave you.</p>
          <label>
            Email address
            <input
              type="email"
              autoComplete="username"
              placeholder="name@university.edu"
              required
              value={email}
              onChange={(e) => setEmail(e.target.value.trim())}
            />
          </label>
          <label>
            Password
            <input
              type="password"
              autoComplete="current-password"
              required
              value={password}
              onChange={(e) => setPassword(e.target.value)}
            />
          </label>
          {error && <p role="alert">{error}</p>}
          <button className="primary" disabled={busy}>
            {busy ? "Please wait…" : "Enter workspace"}
            <ArrowRight />
          </button>
          <small>Accounts are created by a project administrator.</small>
          {data.local && (
            <button
              type="button"
              className="link"
              onClick={() => {
                setEmail("admin@example.test");
                setPassword("orbiter-local");
              }}
            >
              Use local administrator
            </button>
          )}
        </form>
      </section>
    </main>
  );
}
function Pill({ state }) {
  return (
    <span className={"pill " + state}>
      <i />
      {label(state)}
    </span>
  );
}
function CopyButton({ text, notify, title = "Copy" }) {
  return (
    <button
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(text);
          notify("Copied to clipboard");
        } catch {
          notify("Clipboard unavailable. Select the text manually.");
        }
      }}
    >
      <Copy />
      {title}
    </button>
  );
}
function Guide({ data, notify }) {
  const [mode, setMode] = useState("Pipeline");
  const { command, title, description } = examples[mode];
  const body = "BEGIN ORBITER\n" + command + "\nEND ORBITER";
  const labels =
    'BEGIN ORBITER\nPRIMES="2,3,5,7,11,13"\norbiter -v 2 -define S -set -here $(PRIMES) -end -print_symbols\nEND ORBITER';
  const make = "BEGIN ORBITER\nMAKE Hamming_3_2\nEND ORBITER";
  const followUp =
    "BEGIN ORBITER\n-v 2 -csv_file_select_cols Hamming_3_2.csv _one C0\nEND ORBITER";
  return (
    <>
      <h1>Submission guide</h1>
      <p>
        Send one or more Orbiter commands from <b>{data.email}</b>. Commands run
        in order in the same directory. Each step can read files from earlier
        steps.
      </p>
      <section className="card guide">
        <h2>1. Start with an example or use your own command</h2>
        <div className="row">
          {Object.keys(examples).map((m) => (
            <button
              className={mode === m ? "active" : ""}
              key={m}
              onClick={() => setMode(m)}
            >
              {m}
            </button>
          ))}
        </div>
        <p>{description}</p>
        <h2>2. Send as plain text</h2>
        <div className="row">
          <b>To</b>
          <span>{data.inbox}</span>
          <CopyButton text={data.inbox} notify={notify} />
        </div>
        <p>
          <b>Subject (optional)</b> &nbsp; {title}
        </p>
        <p>
          Use the subject to name your job or leave it blank for an automatic
          title.
        </p>
        <pre>{body}</pre>
        <p>
          Start each command on a new line with <code>orbiter</code> or{" "}
          <code>orbiter.out</code>. You can also put <code>---</code> on a line
          between commands. Quote arguments containing spaces. The first failed
          command stops the sequence.
        </p>
        <div className="row">
          <a
            className="button primary"
            href={
              "mailto:" +
              data.inbox +
              "?subject=" +
              encodeURIComponent(title) +
              "&body=" +
              encodeURIComponent(body)
            }
          >
            Open email app <ArrowUpRight />
          </a>
          <CopyButton text={body} notify={notify} title="Copy message" />
        </div>
        <h2>3. Use labels and makefiles</h2>
        <p>
          <b>Labels</b> give a long text a name. Define it on a line of its own
          and write <code>$(NAME)</code> wherever you need it.
        </p>
        <pre>{labels}</pre>
        <p>
          <b>Makefiles</b> run by target. Attach your makefile to the email and
          write <code>MAKE</code> with the name of the target. The file can be
          called <code>makefile</code>, <code>Makefile</code> or{" "}
          <code>GNUmakefile</code>, or end in <code>.mk</code> or{" "}
          <code>.makefile</code>. If you attach several, name the file:{" "}
          <code>MAKE -f graphs.mk Hamming_3_2</code>.
        </p>
        <pre>{make}</pre>
        <h2>4. Track results in Jobs</h2>
        <p>
          Download results and the full terminal log for 7 days after
          completion. If a command fails, the email includes the log or a link
          for large logs.
        </p>
        <p>
          All steps and PDF compilation share a 30-minute limit. If you know the
          runtime, add <code>ESTIMATE 3m</code> before the first command. Jobs
          estimated above 30 minutes are skipped, as are your identical jobs
          that timed out in the past 7 days.
        </p>
        <p>
          Attach up to 8 files (4 MiB total). Orbiter runs offline with{" "}
          {resources(data.limits)}. You can paste recipes that use{" "}
          <code>$(ORBITER)</code> and labels. Shell commands do not run: a
          target that uses one, such as <code>cp</code>, is refused. Each user
          can have 2 jobs waiting and submit 10 per 24 hours.
        </p>
        <h2>5. Continue in the same conversation</h2>
        <p>
          The result arrives as a <b>reply inside your own conversation</b>,
          with your subject. <b>Reply</b> to it with a new command block and the
          new job starts with the files of the latest job of that conversation:
          its inputs, its results and anything you attach to the reply. The
          whole exchange stays in one thread in your mail app.
        </p>
        <pre>{followUp}</pre>
        <div className="row">
          <CopyButton text={followUp} notify={notify} title="Copy reply" />
        </div>
        <p>
          This reply reads <code>Hamming_3_2.csv</code>, which the first job
          wrote, so it needs no repeat of the earlier steps. Reply to the thread
          rather than writing a new message, and wait for the previous result
          before you reply again.
        </p>
        <ul>
          <li>
            Only your own finished jobs can be continued, for 7 days after they
            ended.
          </li>
          <li>
            <b>Files carry over, not memory.</b> Objects defined earlier, such
            as <code>-define G ...</code>, are gone. Write what you need later
            to a file.
          </li>
          <li>
            Up to 50 files and 4 MiB carry over. Earlier PDFs are rebuilt from
            the TeX source. Files that do not fit are listed at the top of the
            output.
          </li>
          <li>
            Write above the quoted text. Quoted lines starting with{" "}
            <code>&gt;</code> are ignored. If your mail app does not mark
            quotes, delete the quoted text.
          </li>
          <li>A continuation counts towards your 10 jobs per 24 hours.</li>
        </ul>
      </section>
    </>
  );
}
function Members({ data, act }) {
  const [email, setEmail] = useState(""),
    [password, setPassword] = useState(""),
    [role, setRole] = useState("user");
  const change = (email, state, role = "", password = "") =>
    act("member", { email, state, role, password });
  const setPass = (u) => {
    const p = prompt("New password for " + u.email + " (8 characters or more)");
    if (p) change(u.email, u.state, "", p);
  };
  return (
    <>
      <h1>Members</h1>
      <p>Review access requests and manage approved email addresses.</p>
      <form
        className="row add"
        onSubmit={async (e) => {
          e.preventDefault();
          if (await change(email, "approved", role, password)) {
            setEmail("");
            setPassword("");
            setRole("user");
          }
        }}
      >
        <input
          required
          placeholder="name@university.edu"
          type="email"
          value={email}
          onChange={(e) => setEmail(e.target.value)}
        />
        <input
          required
          minLength={8}
          maxLength={128}
          placeholder="Password (8+ characters)"
          type="text"
          autoComplete="off"
          aria-label="Password"
          value={password}
          onChange={(e) => setPassword(e.target.value)}
        />
        <div className="seg" role="radiogroup" aria-label="Role">
          {[
            ["user", "User", UserIcon],
            ["admin", "Admin", ShieldCheck],
          ].map(([v, text, Icon]: any) => (
            <button
              type="button"
              role="radio"
              aria-checked={role === v}
              className={role === v ? "on" : ""}
              key={v}
              onClick={() => setRole(v)}
            >
              <Icon />
              {text}
            </button>
          ))}
        </div>
        <button className="primary">
          <UserPlus />
          Add member
        </button>
      </form>
      <section className="card scroll">
        <table>
          <thead>
            <tr>
              <th>Email address</th>
              <th>Role</th>
              <th>Status</th>
              <th>Joined</th>
              <th>Jobs</th>
              <th>Access</th>
            </tr>
          </thead>
          <tbody>
            {data.members.map((u) => (
              <tr key={u.email}>
                <td>{u.email}</td>
                <td>
                  <span className={"role " + u.role}>
                    {u.role === "admin" ? <ShieldCheck /> : <UserIcon />}
                    {u.role === "admin" ? "Admin" : "User"}
                  </span>
                </td>
                <td>
                  <Pill state={u.state} />
                  {!u.login && <small className="nopass"> No password</small>}
                </td>
                <td>{date(u.created)}</td>
                <td>{u.jobs}</td>
                <td>
                  {data.email === u.email || u.owner ? (
                    <small>{u.owner ? "Owner" : "You"}</small>
                  ) : (
                    <div className="row actions">
                      <button onClick={() => setPass(u)}>
                        <KeyRound />
                        Set password
                      </button>
                      <button
                        className="danger"
                        onClick={() =>
                          confirm(
                            "Remove " +
                              u.email +
                              "? Their account and all their jobs will be deleted.",
                          ) && act("remove", { email: u.email })
                        }
                      >
                        <Trash2 />
                        Remove
                      </button>
                      {u.state === "approved" && u.role !== "admin" && (
                        <button
                          onClick={() => change(u.email, "approved", "admin")}
                        >
                          <ShieldCheck />
                          Make admin
                        </button>
                      )}
                      {u.state === "approved" && u.role === "admin" && (
                        <button
                          onClick={() =>
                            confirm("Remove admin rights from this member?") &&
                            change(u.email, "approved", "user")
                          }
                        >
                          Remove admin
                        </button>
                      )}
                      {u.state !== "approved" && (
                        <button onClick={() => change(u.email, "approved")}>
                          <Check />
                          Approve
                        </button>
                      )}
                      {u.state === "pending" && (
                        <button onClick={() => change(u.email, "rejected")}>
                          Reject
                        </button>
                      )}
                      {u.state === "approved" && (
                        <button
                          onClick={() =>
                            confirm(
                              "Block this member and cancel their active jobs?",
                            ) && change(u.email, "blocked")
                          }
                        >
                          <Ban />
                          Block
                        </button>
                      )}
                    </div>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </section>
    </>
  );
}
function MagmaMachines({ data, act, notify, refresh }) {
  const [name, setName] = useState(""),
    [added, setAdded] = useState(null);
  async function add(e) {
    e.preventDefault();
    try {
      const { token } = await api("magma_add", { name });
      setAdded({ name, token });
      setName("");
      await refresh();
    } catch (e) {
      notify(e.message);
    }
  }
  return (
    <section className="magma">
      <h2>Magma</h2>
      <p>
        Orbiter steps that need Magma run it on a machine connected here. Its
        Magma licence must allow serving the members of this portal.
      </p>
      <form className="row add" onSubmit={add}>
        <input
          required
          maxLength={80}
          placeholder="Name, e.g. Office server"
          aria-label="Machine name"
          value={name}
          onChange={(e) => setName(e.target.value)}
        />
        <button className="primary">
          <Plus />
          Add machine
        </button>
      </form>
      {added && (
        <div className="card newtoken" role="status">
          <p>
            Token for <b>{added.name}</b>. It is shown only now, so copy it to
            the client on that machine. Use one token per machine.
          </p>
          <code>{added.token}</code>
          <div className="row">
            <CopyButton text={added.token} notify={notify} title="Copy token" />
            <button onClick={() => setAdded(null)}>
              <Check />
              Done
            </button>
          </div>
        </div>
      )}
      <div className="card scroll">
        <table>
          <thead>
            <tr>
              <th>Machine</th>
              <th>Status</th>
              <th>Last seen</th>
              <th>Tasks done</th>
              <th>Access</th>
            </tr>
          </thead>
          <tbody>
            {data.magma.map((m) => (
              <tr key={m.id}>
                <td>{m.name}</td>
                <td>
                  <Pill state={m.connected ? "connected" : "offline"} />
                </td>
                <td>{date(m.seen)}</td>
                <td>{m.done}</td>
                <td>
                  <button
                    className="danger"
                    onClick={() =>
                      confirm(
                        "Remove " + m.name + "? Its token stops working.",
                      ) && act("magma_remove", { id: m.id })
                    }
                  >
                    <Trash2 />
                    Remove
                  </button>
                </td>
              </tr>
            ))}
            {!data.magma.length && (
              <tr>
                <td colSpan={5}>
                  <small>No machine yet. Steps that need Magma fail.</small>
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
    </section>
  );
}
function Details({ job: j, close, act }) {
  useEffect(() => {
    const esc = (e) => {
      if (e.key === "Escape") close();
    };
    window.addEventListener("keydown", esc);
    return () => window.removeEventListener("keydown", esc);
  }, []);
  const pending = ["queued", "running"].includes(j.state);
  return (
    <div className="shade" onClick={close}>
      <section
        className="drawer"
        role="dialog"
        aria-modal="true"
        aria-label="Job details"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="row split">
          <div className="eyebrow">Job #{j.id}</div>
          <button aria-label="Close details" onClick={close}>
            <X />
          </button>
        </div>
        <h1>{j.title}</h1>
        <Pill state={j.state} />
        <p>
          {j.email} · {date(j.created)}
        </p>
        {j.parent && <p>Restarted from #{j.parent}</p>}
        {j.cont && <p>Continues job #{j.cont}</p>}
        <div className="row split">
          <span>Result email</span>
          <b
            title={
              j.delivery === "preview"
                ? "Local mode: the result e-mail is not sent"
                : undefined
            }
          >
            {j.delivery === "preview"
              ? "Not sent (local preview)"
              : j.delivery === "pending" && j.retry > Date.now() / 1000 + 20
                ? "Delayed, e-mail limit reached"
                : label(j.delivery)}
          </b>
        </div>
        {j.note && <p className="notice">{j.note}</p>}
        {j.expires && j.command && <p>Available until {date(j.expires)}</p>}
        {j.command ? (
          <>
            <h2>Commands</h2>
            <pre>{j.command}</pre>
            {j.inputs?.length > 0 && (
              <p>Each run uses {j.inputs.join(", ")}.</p>
            )}
            <button
              onClick={async () => {
                if (
                  await act("action", {
                    id: j.id,
                    action: pending ? "cancel" : "rerun",
                  })
                )
                  close();
              }}
            >
              {pending ? (
                <>
                  <Ban />
                  Cancel job
                </>
              ) : (
                <>
                  <RefreshCw />
                  Run again
                </>
              )}
            </button>
          </>
        ) : (
          <p>Command unavailable or expired.</p>
        )}
        {j.files?.length > 0 && (
          <>
            <h2>Result files</h2>
            {j.files.map((f) => (
              <a
                className="download"
                key={f}
                href={"/api/file?id=" + j.id + "&name=" + encodeURIComponent(f)}
                download
              >
                <FileText />
                {f}
                <Download />
              </a>
            ))}
          </>
        )}
        {j.hasTerminal && !pending && (
          <>
            <h2>Terminal preview</h2>
            <a className="download" href={"/api/terminal?id=" + j.id} download>
              <FileText /> Download full output <Download />
            </a>
            {j.output && <pre>{j.output}</pre>}
          </>
        )}
      </section>
    </div>
  );
}
const stages = [
  "queued",
  "running",
  "succeeded",
  "partial",
  "failed",
  "timed_out",
  "cancelled",
];
function StatusFilter({ value, onChange, count, total }) {
  const [openMenu, setOpenMenu] = useState(false),
    box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!openMenu) return;
    const out = (e: MouseEvent) =>
      box.current &&
      !box.current.contains(e.target as Node) &&
      setOpenMenu(false);
    const esc = (e: KeyboardEvent) => e.key === "Escape" && setOpenMenu(false);
    document.addEventListener("mousedown", out);
    document.addEventListener("keydown", esc);
    return () => {
      document.removeEventListener("mousedown", out);
      document.removeEventListener("keydown", esc);
    };
  }, [openMenu]);
  const pick = (v: string) => {
    onChange(v);
    setOpenMenu(false);
  };
  const items: [string, string, number][] = [
    ["", "All statuses", total],
    ...stages.map((s): [string, string, number] => [s, label(s), count(s)]),
  ];
  return (
    <div className="filter" ref={box}>
      <button
        type="button"
        className={"filter-btn" + (value ? " active" : "")}
        aria-haspopup="listbox"
        aria-expanded={openMenu}
        aria-label="Filter jobs"
        onClick={() => setOpenMenu(!openMenu)}
      >
        <ListFilter />
        {value ? <span className={"dot " + value} /> : null}
        {value ? label(value) : "All statuses"}
        <ChevronDown className="chev" />
      </button>
      {openMenu && (
        <div className="menu" role="listbox">
          {items.map(([v, text, n]) => (
            <button
              type="button"
              role="option"
              aria-selected={value === v}
              className={"opt" + (value === v ? " on" : "")}
              key={v || "all"}
              onClick={() => pick(v)}
            >
              {v ? <span className={"dot " + v} /> : <Layers />}
              <span className="grow">{text}</span>
              <em>{n}</em>
              {value === v && <Check className="tick" />}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}
function Jobs({ data, act, navigate, open }) {
  const [term, setTerm] = useState(""),
    [filter, setFilter] = useState(""),
    [page, setPage] = useState(0);
  const all = data.jobs,
    matched = all.filter(
      (j) =>
        (!filter || j.state === filter) &&
        [j.email, j.title, "#" + j.id]
          .join(" ")
          .toLowerCase()
          .includes(term.toLowerCase()),
    );
  const count = (s) => all.filter((j) => j.state === s).length;
  const cards: [typeof Layers, string, number][] = [
    [Layers, "Total jobs", all.length],
    [Activity, "Running", count("running")],
    [Clock3, "Queued", count("queued")],
    [CheckCircle2, "Completed", count("succeeded")],
  ];
  const last = Math.max(0, Math.ceil(matched.length / 10) - 1),
    p = Math.min(page, last);
  return (
    <>
      <div className="row split heading">
        <div>
          <h1>Job dashboard</h1>
          <p>
            {data.admin
              ? "Monitor computations across your research group."
              : "Track your email submissions and download results."}
          </p>
        </div>
        <button className="primary" onClick={() => navigate("Guide")}>
          <Mail />
          How to submit
        </button>
      </div>
      <div className="stats">
        {cards.map(([Icon, name, n], i) => (
          <div key={name} className={"stat s" + i}>
            <div>
              <span>{name}</span>
              <strong>{n}</strong>
            </div>
            <div className="icon">
              <Icon />
            </div>
          </div>
        ))}
      </div>
      <section className="card">
        <div className="row split tools">
          <h2>{data.admin ? "All jobs" : "My jobs"}</h2>
          <div className="row">
            <div className="field">
              <Search />
              <input
                placeholder="Search jobs…"
                aria-label="Search jobs"
                value={term}
                onChange={(e) => {
                  setTerm(e.target.value);
                  setPage(0);
                }}
              />
            </div>
            <StatusFilter
              value={filter}
              count={count}
              total={all.length}
              onChange={(v) => {
                setFilter(v);
                setPage(0);
              }}
            />
          </div>
        </div>
        <div className="scroll">
          <table>
            <thead>
              <tr>
                <th>Job name</th>
                <th>Status</th>
                {data.admin && <th>Submitted by</th>}
                <th>Submitted</th>
                <th>Duration</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {matched.slice(p * 10, p * 10 + 10).map((j) => (
                <tr className="click" onClick={() => open(j.id)} key={j.id}>
                  <td>
                    <button className="jobname">
                      <Terminal />
                      <div>
                        {j.title}
                        <small>#{String(j.id).padStart(4, "0")}</small>
                      </div>
                    </button>
                  </td>
                  <td>
                    <Pill state={j.state} />
                  </td>
                  {data.admin && <td>{j.email}</td>}
                  <td>{date(j.created)}</td>
                  <td>
                    {j.started
                      ? Math.max(
                          0,
                          Math.floor(
                            (j.ended || Date.now() / 1000) - j.started,
                          ),
                        ) + "s"
                      : "—"}
                  </td>
                  <td>
                    <ChevronRight />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {!matched.length ? (
          <div className="empty">
            <div className="gateicon">
              <Layers />
            </div>
            <h2>{all.length ? "No matching jobs" : "No jobs yet"}</h2>
            <p>
              {all.length
                ? "Try another name or status."
                : "Send your first Orbiter command by email."}
            </p>
            {!all.length && (
              <button className="link" onClick={() => navigate("Guide")}>
                View submission guide <ArrowRight />
              </button>
            )}
          </div>
        ) : (
          <div className="row split foot">
            <span>
              {p * 10 + 1}–{Math.min(p * 10 + 10, matched.length)} of{" "}
              {matched.length} jobs
            </span>
            <div className="row">
              <button disabled={!p} onClick={() => setPage(p - 1)}>
                Previous
              </button>
              <button disabled={p === last} onClick={() => setPage(p + 1)}>
                Next
              </button>
            </div>
          </div>
        )}
      </section>
      {data.admin && (
        <div className="row queue">
          <button onClick={() => act("pause", {})}>
            {data.paused ? (
              <>
                <Play />
                Resume queue
              </>
            ) : (
              <>
                <Pause />
                Pause queue
              </>
            )}
          </button>
          <span>
            Pausing stops new submissions and keeps waiting jobs in place.
          </span>
        </div>
      )}
    </>
  );
}
const routes = {
  Jobs: "#/jobs",
  Sessions: "#/sessions",
  Members: "#/members",
  Guide: "#/guide",
};
const tabFromHash = () =>
  Object.keys(routes).find((t) => location.hash.startsWith(routes[t])) ||
  "Jobs";
function App() {
  const [data, setData] = useState<any>(null),
    [tab, setTab] = useState(tabFromHash),
    [message, notify] = useState(""),
    [job, setJob] = useState(null),
    [navPref, setNavPref] = useState<boolean | null>(() => {
      const v = localStorage.getItem("orbiter.nav");
      return v === null ? null : v === "1";
    });
  function navigate(t: string) {
    setTab(t);
    if (!location.hash.startsWith(routes[t]))
      history.pushState(null, "", routes[t]);
  }
  useEffect(() => {
    const sync = () => setTab(tabFromHash());
    addEventListener("popstate", sync);
    addEventListener("hashchange", sync);
    return () => {
      removeEventListener("popstate", sync);
      removeEventListener("hashchange", sync);
    };
  }, []);
  async function refresh() {
    try {
      setData(await api("dashboard"));
    } catch (e) {
      notify(e.message);
    }
  }
  // Refresh quickly only while something is queued or running. An idle or
  // hidden page costs the server almost nothing.
  const busy = !!data?.jobs?.some(
    (j) => j.state === "queued" || j.state === "running",
  );
  useEffect(() => {
    refresh();
  }, []);
  useEffect(() => {
    const timer = setInterval(
      () => {
        if (!document.hidden) refresh();
      },
      busy ? 5000 : 30000,
    );
    const visible = () => !document.hidden && refresh();
    document.addEventListener("visibilitychange", visible);
    return () => {
      clearInterval(timer);
      document.removeEventListener("visibilitychange", visible);
    };
  }, [busy]);
  useEffect(() => {
    if (message) {
      let t = setTimeout(() => notify(""), 3800);
      return () => clearTimeout(t);
    }
  }, [message]);
  async function act(action, body) {
    try {
      await api(action, body);
      if (action === "logout") {
        setJob(null);
        navigate("Jobs");
      }
      await refresh();
      return true;
    } catch (e) {
      notify(e.message);
      return false;
    }
  }
  async function open(id) {
    try {
      setJob(await api("job?id=" + id));
    } catch (e) {
      notify(e.message);
    }
  }
  useEffect(() => {
    setJob(null);
    const id = new URLSearchParams(location.search).get("job");
    if (data?.state === "approved" && id && /^\d+$/.test(id)) {
      history.replaceState(null, "", location.pathname + location.hash);
      open(id);
    }
  }, [data?.email, data?.state]);
  useEffect(() => {
    if (!job) return;
    const j = data?.jobs?.find((x) => x.id === job.id);
    if (!j) setJob(null);
    else if (
      j.state !== job.state ||
      j.delivery !== job.delivery ||
      (job.command && job.expires && job.expires * 1000 <= Date.now())
    )
      open(job.id);
  }, [data]);
  if (!data) return <p>{message || "Loading workspace…"}</p>;
  if (!data.email) return <Login data={data} refresh={refresh} />;
  const signout = (
    <button className="link logout" onClick={() => act("logout", {})}>
      <LogOut />
      Sign out
    </button>
  );
  if (data.state !== "approved")
    return (
      <main className="waiting">
        <div className="gateicon">
          <ShieldCheck />
        </div>
        <h1>
          {data.state === "pending" ? "Awaiting approval" : "Access restricted"}
        </h1>
        <p>{data.email}</p>
        <p>
          {data.state === "pending"
            ? "Your email is verified. An administrator will review your request. This page updates automatically."
            : "Contact your project administrator for access."}
        </p>
        {signout}
      </main>
    );
  const collapsed = navPref ?? tab === "Sessions";
  const pending = data.members?.filter((m) => m.state === "pending").length;
  return (
    <div className={"shell" + (collapsed ? " collapsed" : "")}>
      <aside>
        <Brand />
        <nav>
          {(
            [
              [Layers, "Jobs"],
              [SquareTerminal, "Sessions"],
              ...(data.admin ? [[Users, "Members"]] : []),
              [BookOpen, "Guide"],
            ] as [typeof Layers, string][]
          ).map(([Icon, text]) => (
            <button
              key={text}
              title={text === "Guide" ? "Submission guide" : text}
              className={tab === text ? "selected" : ""}
              onClick={() => navigate(text)}
            >
              <Icon />
              <span>{text === "Guide" ? "Submission guide" : text}</span>
              {text === "Members" && !!pending && <b>{pending}</b>}
            </button>
          ))}
        </nav>
        <div className="sideend">
          <button
            className="collapse"
            title={collapsed ? "Expand menu" : "Collapse menu"}
            onClick={() => {
              setNavPref(!collapsed);
              localStorage.setItem("orbiter.nav", collapsed ? "0" : "1");
            }}
          >
            {collapsed ? <PanelLeftOpen /> : <PanelLeftClose />}
            <span>Collapse menu</span>
          </button>
          {data.local && <small className="localtag">Local preview</small>}
          <div className="identity">
            <b title={data.email}>{data.email.slice(0, 2).toUpperCase()}</b>
            <div>
              {data.admin ? "Admin" : "User"}
              <small>{data.email}</small>
            </div>
            <button
              className="iconbtn"
              title="Sign out"
              aria-label="Sign out"
              onClick={() => act("logout", {})}
            >
              <LogOut />
            </button>
          </div>
        </div>
      </aside>
      <main className="content">
        <header>
          <div className="row">
            <span>Workspace</span>
            <ChevronRight />
            {tab}
          </div>
          <div className="row">
            {data.local && <small>Local preview</small>}
            {signout}
          </div>
        </header>
        <article className={tab === "Sessions" ? "wide" : ""}>
          {data.paused === 1 && (
            <p className="notice">
              Submissions are paused. Running jobs can finish.
            </p>
          )}
          {tab === "Guide" ? (
            <Guide {...{ data, notify }} />
          ) : tab === "Sessions" ? (
            <Sessions
              api={api}
              notify={notify}
              engine={!!data.engine}
              limits={data.limits}
            />
          ) : tab === "Members" && data.admin ? (
            <>
              <Members {...{ data, act }} />
              <MagmaMachines {...{ data, act, notify, refresh }} />
            </>
          ) : (
            <Jobs {...{ data, act, navigate, open }} />
          )}
        </article>
      </main>
      {job && data.jobs.some((j) => j.id === job.id) && (
        <Details job={job} close={() => setJob(null)} act={act} />
      )}
      {message && (
        <div role="status" className="toast">
          {message}
        </div>
      )}
    </div>
  );
}
createRoot(document.getElementById("root")!).render(<App />);

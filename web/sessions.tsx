import { examples } from "./examples";
import { FileLink } from "./buttons";
import { resources } from "./limits";
import React, {
  useState,
  useEffect,
  useLayoutEffect,
  useRef,
  ReactNode,
} from "react";
import {
  Play,
  Square,
  Plus,
  Trash2,
  Upload,
  Download,
  File as FileIcon,
  History,
  SquareTerminal,
  ChevronDown,
  Check,
  X,
  LayoutList,
  ListPlus,
  ListTree,
  FileText,
  CircleHelp,
  Copy,
  FileSpreadsheet,
  Image as ImageIcon,
} from "lucide-react";

type Api = (path: string, body?: object) => Promise<any>;

const ACTIVE = ["queued", "running"];
const MAX_FILES = 50;
const LIVE_LIMIT = 256 << 10;
const MAX_BYTES = 4 << 20;
const idFromHash = () =>
  Number(location.hash.match(/^#\/sessions\/(\d+)/)?.[1]) || 0;
const label = (s: string) =>
  s.replaceAll("_", " ").replace(/^./, (x) => x.toUpperCase());
const size = (n: number) =>
  n < 1024
    ? n + " B"
    : n < 1 << 20
      ? (n / 1024).toFixed(1) + " KB"
      : (n / (1 << 20)).toFixed(1) + " MB";
const ago = (t: number) => {
  const s = Math.max(0, Math.floor(Date.now() / 1000) - t);
  if (s < 45) return "just now";
  if (s < 3600) return Math.round(s / 60) + " min ago";
  if (s < 86400) return Math.round(s / 3600) + " h ago";
  return new Date(t * 1000).toLocaleDateString("en-GB", {
    day: "2-digit",
    month: "short",
  });
};
const ansi = /\x1b\[[0-9;?]*[A-Za-z]/g;

// Colours for the few token kinds an Orbiter command line has.
const tokens =
  /(^[ \t]*#[^\n]*)|("(?:[^"\\\n]|\\.)*"?|'[^'\n]*'?)|((?<=^|\s)-{1,2}[A-Za-z_][\w-]*)|(\b\d+(?:\.\d+)?\b)|(^[ \t]*(?:orbiter\b|MAKE(?=[ \t]))|\$\(\w[\w.-]*\)|\$\{\w[\w.-]*\})/gm;
const kinds = ["", "c", "s", "f", "n", "k"];
function highlight(text: string): ReactNode[] {
  const out: ReactNode[] = [];
  let last = 0;
  for (const m of text.matchAll(tokens)) {
    if (m.index > last) out.push(text.slice(last, m.index));
    const kind = kinds[m.slice(1).findIndex((g) => g !== undefined) + 1];
    out.push(
      <span key={m.index} className={"t-" + kind}>
        {m[0]}
      </span>,
    );
    last = m.index + m[0].length;
  }
  out.push(text.slice(last));
  return out;
}

// ---- File preview -------------------------------------------------------
type Target = { key: string; url: string; name: string };
const extOf = (n: string) => n.split(".").pop()!.toLowerCase();
const IMAGES: Record<string, string> = {
  png: "image/png",
  jpg: "image/jpeg",
  jpeg: "image/jpeg",
  gif: "image/gif",
  webp: "image/webp",
};
const wsTarget = (id: number, name: string): Target => ({
  key: `ws:${id}:${name}`,
  url: `/api/wsfile?id=${id}&name=${encodeURIComponent(name)}`,
  name,
});
const runTarget = (id: number, name: string): Target => ({
  key: `run:${id}:${name}`,
  url: `/api/file?id=${id}&name=${encodeURIComponent(name)}`,
  name,
});
function FileTypeIcon({ name }: { name: string }) {
  const e = extOf(name);
  return e === "csv" || e === "tsv" ? (
    <FileSpreadsheet />
  ) : e in IMAGES ? (
    <ImageIcon />
  ) : e === "pdf" || e === "tex" || e === "txt" || e === "log" ? (
    <FileText />
  ) : (
    <FileIcon />
  );
}

// Small RFC 4180 reader: quoted fields, doubled quotes, any of , ; or tab.
function parseCsv(text: string, rows: number): string[][] {
  const first = text.split("\n", 1)[0];
  const sep = [",", ";", "\t"].reduce((a, b) =>
    first.split(b).length > first.split(a).length ? b : a,
  );
  const out: string[][] = [];
  let row: string[] = [],
    cell = "",
    quoted = false;
  for (let i = 0; i < text.length && out.length < rows; i++) {
    const c = text[i];
    if (quoted) {
      if (c === '"' && text[i + 1] === '"') (cell += '"'), i++;
      else if (c === '"') quoted = false;
      else cell += c;
    } else if (c === '"') quoted = true;
    else if (c === sep) row.push(cell), (cell = "");
    else if (c === "\n" || c === "\r") {
      if (c === "\r" && text[i + 1] === "\n") i++;
      row.push(cell);
      out.push(row);
      row = [];
      cell = "";
    } else cell += c;
  }
  if ((cell || row.length) && out.length < rows) out.push([...row, cell]);
  return out;
}
const CSV_ROWS = 1000;
const TEXT_CHARS = 200000;

function Preview({ target }: { target: Target }) {
  const [state, setState] = useState<any>({ loading: true });
  useEffect(() => {
    let dead = false;
    setState({ loading: true });
    (async () => {
      try {
        const e = extOf(target.name);
        if (e === "pdf" || e in IMAGES) {
          // The server serves these inline, with a CSP that allows framing.
          setState({
            kind: e === "pdf" ? "pdf" : "image",
            url: target.url + "&inline=1",
          });
          return;
        }
        const r = await fetch(target.url);
        if (!r.ok) throw Error((await r.text()) || "File unavailable");
        const buf = await r.arrayBuffer();
        if (dead) return;
        const bytes = new Uint8Array(buf);
        if (bytes.subarray(0, 8192).includes(0)) {
          setState({ kind: "binary", size: buf.byteLength });
          return;
        }
        const text = new TextDecoder().decode(bytes);
        setState(
          e === "csv" || e === "tsv"
            ? {
                kind: "csv",
                rows: parseCsv(text, CSV_ROWS + 1),
                size: buf.byteLength,
                text,
              }
            : {
                kind: "text",
                text: text.slice(0, TEXT_CHARS),
                cut: text.length > TEXT_CHARS,
                size: buf.byteLength,
              },
        );
      } catch (err) {
        if (!dead) setState({ error: err.message });
      }
    })();
    return () => {
      dead = true;
    };
  }, [target.key]);
  const st = state;
  return (
    <div className="preview">
      <div className="previewbar">
        <FileTypeIcon name={target.name} />
        <b>{target.name}</b>
        {st.size != null && <small>{size(st.size)}</small>}
        {st.kind === "csv" && (
          <small>
            {Math.min(st.rows.length, CSV_ROWS + 1) - 1 < CSV_ROWS
              ? st.rows.length - 1 + " rows"
              : "first " + CSV_ROWS + " rows"}
          </small>
        )}
        <div className="grow" />
        <a className="mini" href={target.url} download={target.name}>
          <Download />
          Download
        </a>
      </div>
      <div className="previewbody">
        {st.loading ? (
          <p className="hint">Loading…</p>
        ) : st.error ? (
          <p className="hint">{st.error}</p>
        ) : st.kind === "pdf" ? (
          <iframe title={target.name} src={st.url} />
        ) : st.kind === "image" ? (
          <div className="imgwrap">
            <img src={st.url} alt={target.name} />
          </div>
        ) : st.kind === "csv" ? (
          <table className="csv">
            <thead>
              <tr>
                <th className="idx" />
                {(st.rows[0] || []).map((h, i) => (
                  <th key={i}>{h}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {st.rows.slice(1).map((r, i) => (
                <tr key={i}>
                  <td className="idx">{i + 1}</td>
                  {r.map((c, j) => (
                    <td key={j}>{c}</td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        ) : st.kind === "text" ? (
          <pre className="plain">
            {st.text}
            {st.cut &&
              "\n… (preview truncated, download the file for the rest)"}
          </pre>
        ) : (
          <p className="hint">
            This looks like a binary file, so there is no preview. Use Download
            to get it.
          </p>
        )}
      </div>
    </div>
  );
}

function Editor({ value, onChange, onRun }) {
  const area = useRef<HTMLTextAreaElement>(null),
    shade = useRef<HTMLPreElement>(null),
    gutter = useRef<HTMLDivElement>(null);
  const lines = value.split("\n").length;
  const sync = () => {
    const a = area.current!;
    shade.current!.scrollTop = a.scrollTop;
    shade.current!.scrollLeft = a.scrollLeft;
    gutter.current!.scrollTop = a.scrollTop;
  };
  function keys(e: React.KeyboardEvent<HTMLTextAreaElement>) {
    if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
      e.preventDefault();
      onRun();
    } else if (e.key === "Tab") {
      e.preventDefault();
      const a = e.currentTarget;
      a.setRangeText("  ", a.selectionStart, a.selectionEnd, "end");
      onChange(a.value);
    }
  }
  return (
    <div className="editor">
      <div className="gutter" ref={gutter} aria-hidden>
        {Array.from({ length: lines }, (_, i) => (
          <div key={i}>{i + 1}</div>
        ))}
      </div>
      <div className="code">
        <pre ref={shade} aria-hidden>
          {highlight(value)}
          {"\n"}
        </pre>
        <textarea
          ref={area}
          aria-label="Orbiter commands"
          spellCheck={false}
          wrap="off"
          autoCapitalize="off"
          autoCorrect="off"
          value={value}
          placeholder='-v 2 -define S -set -here "2,3,5,7" -end&#10;-print_symbols'
          onChange={(e) => onChange(e.target.value)}
          onScroll={sync}
          onKeyDown={keys}
        />
      </div>
    </div>
  );
}

function Elapsed({ run }) {
  const [, tick] = useState(0);
  useEffect(() => {
    if (run?.state !== "running") return;
    const i = setInterval(() => tick((x) => x + 1), 1000);
    return () => clearInterval(i);
  }, [run?.state]);
  if (!run?.started) return null;
  const s = Math.max(
    0,
    (run.ended || Math.floor(Date.now() / 1000)) - run.started,
  );
  return (
    <span>{s < 60 ? s + "s" : Math.floor(s / 60) + "m " + (s % 60) + "s"}</span>
  );
}

function Output({ text, run, runs, onPick, onOpen }) {
  const box = useRef<HTMLPreElement>(null),
    stick = useRef(true),
    [open, setOpen] = useState(false),
    menu = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (stick.current && box.current)
      box.current.scrollTop = box.current.scrollHeight;
  }, [text]);
  useEffect(() => {
    if (!open) return;
    const out = (e: MouseEvent) =>
      menu.current &&
      !menu.current.contains(e.target as Node) &&
      setOpen(false);
    document.addEventListener("mousedown", out);
    return () => document.removeEventListener("mousedown", out);
  }, [open]);
  const active = run && ACTIVE.includes(run.state);
  const clean = text.replace(ansi, "");
  return (
    <section className="card output">
      <div className="panebar">
        <h2>
          <SquareTerminal />
          Output
        </h2>
        {run && (
          <>
            <span className={"pill " + run.state}>
              <i />
              {label(run.state)}
            </span>
            <small>
              Run #{run.id} · <Elapsed run={run} />
            </small>
          </>
        )}
        <div className="grow" />
        {run && !active && (
          <a
            className="mini"
            href={"/api/terminal?id=" + run.id}
            title="Download the full output"
          >
            <Download />
            Full log
          </a>
        )}
        <div className="filter" ref={menu}>
          <button
            type="button"
            className="mini"
            aria-expanded={open}
            disabled={!runs.length}
            onClick={() => setOpen(!open)}
          >
            <History />
            History
            <ChevronDown className="chev" />
          </button>
          {open && (
            <div className="menu runs">
              {runs.map((r) => (
                <button
                  type="button"
                  key={r.id}
                  className={"opt" + (run?.id === r.id ? " on" : "")}
                  onClick={() => {
                    onPick(r.id);
                    setOpen(false);
                  }}
                >
                  <span className={"dot " + r.state} />
                  <span className="grow">
                    Run #{r.id} · {label(r.state)}
                  </span>
                  <em>{ago(r.created)}</em>
                  {run?.id === r.id && <Check className="tick" />}
                </button>
              ))}
            </div>
          )}
        </div>
      </div>
      <pre
        className="term"
        ref={box}
        onScroll={() => {
          const b = box.current!;
          stick.current = b.scrollHeight - b.scrollTop - b.clientHeight < 28;
        }}
      >
        {clean ||
          (!run ? (
            <span className="hint">
              Press Run (or ⌘/Ctrl + Enter) to execute the commands. Output
              appears here while the run is in progress.
            </span>
          ) : run.state === "queued" ? (
            <span className="hint">Waiting for a free Orbiter worker…</span>
          ) : active ? (
            <span className="hint">Running…</span>
          ) : (
            <span className="hint">This run printed nothing.</span>
          ))}
        {active && <span className="cursor" />}
      </pre>
      {run &&
        (run.total >= LIVE_LIMIT ||
          (!active && (run.note || run.files?.length > 0))) && (
          <div className="results">
            {run.total >= LIVE_LIMIT && (
              <p className="muted">
                The portal shows the first 256 KB of the output.
                {active ? " The full log is available once the run ends." : ""}
              </p>
            )}
            {!active && run.note && <p>{run.note}</p>}
            {!active && run.files?.length > 0 && (
              <div className="row">
                <small>Results</small>
                {run.files.map((f) => (
                  <button
                    type="button"
                    className="chip"
                    key={f}
                    title="Preview"
                    onClick={() => onOpen(runTarget(run.id, f))}
                  >
                    <FileTypeIcon name={f} />
                    {f}
                  </button>
                ))}
              </div>
            )}
          </div>
        )}
    </section>
  );
}

// ---- Makefile targets ---------------------------------------------------
type Makefile = { name: string; targets: string[] | null; error: string };
const FILTER_FROM = 8;
const MAX_TARGETS = 200; // rows drawn at once; the filter reaches the rest
// Lets long names wrap after an underscore instead of anywhere.
const breakable = (name: string) =>
  name.split(/(?<=_)/).map((part, i) => (
    <React.Fragment key={i}>
      {part}
      <wbr />
    </React.Fragment>
  ));

function Targets({
  makefiles,
  busy,
  onRun,
  onInsert,
}: {
  makefiles: Makefile[];
  busy: boolean;
  onRun: (file: string, target: string) => void;
  onInsert: (line: string) => void;
}) {
  const [query, setQuery] = useState("");
  const total = makefiles.reduce((n, m) => n + (m.targets || []).length, 0);
  const filter = total > FILTER_FROM;
  const words = filter ? query.trim().toLowerCase() : "";
  let room = MAX_TARGETS,
    found = 0;
  const groups = makefiles.map((m) => {
    const hits = (m.targets || []).filter((t) =>
      t.toLowerCase().includes(words),
    );
    const shown = hits.slice(0, room);
    room -= shown.length;
    found += hits.length;
    return { ...m, shown };
  });
  const make = (file: string, target: string) =>
    makefiles.length < 2
      ? "MAKE " + target
      : `MAKE -f ${/^[\w.-]+$/.test(file) ? file : `"${file}"`} ${target}`;
  return (
    <section className="targets" aria-label="Makefile targets">
      <div className="panebar">
        <h2>
          <ListTree />
          Targets
        </h2>
        <small role="status">{words ? `${found} of ${total}` : total}</small>
        {filter && (
          <input
            type="search"
            aria-label="Filter targets"
            placeholder="Filter"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
        )}
      </div>
      <div className="targetlist">
        {groups.map((m) => (
          <div key={m.name} role="group" aria-label={"Targets of " + m.name}>
            {(makefiles.length > 1 || m.error) && (
              <div className="mkname">
                <b>{m.name}</b>
                {m.error && <span className="mkerror">{m.error}</span>}
              </div>
            )}
            {m.shown.map((t) => (
              <div className="target" key={t}>
                <span className="tname">{breakable(t)}</span>
                <button
                  type="button"
                  title="Add to the commands"
                  aria-label={`Add ${make(m.name, t)} to the commands`}
                  onClick={() => onInsert(make(m.name, t))}
                >
                  <ListPlus />
                </button>
                <button
                  type="button"
                  title="Run this target"
                  aria-label={"Run target " + t}
                  disabled={busy}
                  onClick={() => onRun(m.name, t)}
                >
                  <Play />
                </button>
              </div>
            ))}
          </div>
        ))}
        {words && !found && <p className="hint">No target matches.</p>}
        {!total && makefiles.every((m) => !m.error) && (
          <p className="hint">This makefile has no targets.</p>
        )}
        {found > MAX_TARGETS && (
          <p className="hint">
            Showing the first {MAX_TARGETS} of {found}. Use the filter to find
            the others.
          </p>
        )}
      </div>
    </section>
  );
}

function Files({
  files,
  results,
  runId,
  wsId,
  api,
  notify,
  reload,
  onOpen,
  onRemoved,
  active,
  children,
}) {
  const pick = useRef<HTMLInputElement>(null),
    [over, setOver] = useState(false),
    [busy, setBusy] = useState(false);
  const total = files.reduce((n, f) => n + f.size, 0);
  async function upload(list: FileList | File[]) {
    setBusy(true);
    try {
      for (const f of Array.from(list)) {
        if (f.size > MAX_BYTES) {
          notify(f.name + " is larger than 4 MB");
          continue;
        }
        const data: string = await new Promise((ok, bad) => {
          const r = new FileReader();
          r.onload = () => ok(String(r.result).split(",")[1] || "");
          r.onerror = () => bad(r.error);
          r.readAsDataURL(f);
        });
        try {
          await api("ws_upload", { id: wsId, name: f.name, data });
        } catch (e) {
          notify(e.message);
        }
      }
    } finally {
      setBusy(false);
      reload();
    }
  }
  return (
    <section
      className={"card files" + (over ? " over" : "")}
      onDragOver={(e) => {
        e.preventDefault();
        setOver(true);
      }}
      onDragLeave={() => setOver(false)}
      onDrop={(e) => {
        e.preventDefault();
        setOver(false);
        if (e.dataTransfer.files.length) upload(e.dataTransfer.files);
      }}
    >
      <div className="panebar">
        <h2>
          <FileIcon />
          Files
        </h2>
        <small title={size(total) + " used of 4 MB"}>
          {files.length}/{MAX_FILES}
        </small>
        <div className="grow" />
        <button
          type="button"
          className="mini"
          disabled={busy}
          title="Upload data files or a makefile"
          onClick={() => pick.current?.click()}
        >
          <Upload />
          Upload
        </button>
        <input
          ref={pick}
          type="file"
          multiple
          hidden
          onChange={(e) => {
            if (e.target.files?.length) upload(e.target.files);
            e.target.value = "";
          }}
        />
      </div>
      <div className="filelist">
        {files.map((f) => (
          <div
            className={
              "file" + (active === wsTarget(wsId, f.name).key ? " on" : "")
            }
            key={f.name}
            title="Click to preview"
            onClick={() => onOpen(wsTarget(wsId, f.name))}
          >
            <FileTypeIcon name={f.name} />
            <span className="fname">{f.name}</span>
            <small>{size(f.size)}</small>
            <a
              className="x"
              href={wsTarget(wsId, f.name).url}
              download={f.name}
              title="Download"
              aria-label={"Download " + f.name}
              onClick={(e) => e.stopPropagation()}
            >
              <Download />
            </a>
            <button
              type="button"
              aria-label={"Remove " + f.name}
              title="Remove"
              className="x"
              onClick={async (e) => {
                e.stopPropagation();
                try {
                  await api("ws_rmfile", { id: wsId, name: f.name });
                  onRemoved(wsTarget(wsId, f.name).key);
                  reload();
                } catch (e) {
                  notify(e.message);
                }
              }}
            >
              <Trash2 />
            </button>
          </div>
        ))}
        {!files.length && (
          <p className="hint">
            Drop data files or a makefile here, or use Upload. Up to {MAX_FILES}{" "}
            files, 4 MB in total. Click a file to preview it.
          </p>
        )}
        {results.length > 0 && (
          <>
            <div className="sect">Results · Run #{runId}</div>
            {results.map((name) => (
              <div
                className={
                  "file" + (active === runTarget(runId, name).key ? " on" : "")
                }
                key={name}
                title="Click to preview"
                onClick={() => onOpen(runTarget(runId, name))}
              >
                <FileTypeIcon name={name} />
                <span className="fname">{name}</span>
                <a
                  className="x"
                  href={runTarget(runId, name).url}
                  download={name}
                  title="Download"
                  aria-label={"Download " + name}
                  onClick={(e) => e.stopPropagation()}
                >
                  <Download />
                </a>
              </div>
            ))}
          </>
        )}
      </div>
      {children || (
        <p className="foot">
          Files are available by name in every run, next to the commands. Upload
          a makefile to run its targets.
        </p>
      )}
    </section>
  );
}

function SessionMenu({ list, cur, onPick }) {
  const [open, setOpen] = useState(false),
    box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const out = (e: MouseEvent) =>
      box.current && !box.current.contains(e.target as Node) && setOpen(false);
    document.addEventListener("mousedown", out);
    return () => document.removeEventListener("mousedown", out);
  }, [open]);
  return (
    <div className="filter all" ref={box}>
      <button
        type="button"
        className="mini"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        <LayoutList />
        All sessions
        <em>{list.length}</em>
      </button>
      {open && (
        <div className="menu runs">
          {list.map((s) => (
            <button
              type="button"
              key={s.id}
              className={"opt" + (s.id === cur ? " on" : "")}
              onClick={() => {
                onPick(s.id);
                setOpen(false);
              }}
            >
              <span className={"dot " + (s.last || "none")} />
              <span className="grow">{s.title}</span>
              <em>
                {s.runs} {s.runs === 1 ? "run" : "runs"} · {ago(s.updated)}
              </em>
              {s.id === cur && <Check className="tick" />}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

function Help({ engine, limits, onClose, onInsert }) {
  const [copied, setCopied] = useState("");
  useEffect(() => {
    const esc = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    document.addEventListener("keydown", esc);
    return () => document.removeEventListener("keydown", esc);
  }, []);
  const rows: [string, string][] = [
    ["Run time", "30 minutes per run, all steps together"],
    [
      "Resources",
      resources(limits) +
        " per run, no network" +
        (limits && limits.slots > 1
          ? `; up to ${limits.slots} runs at once across all users`
          : ""),
    ],
    ["Commands", "up to 256 KiB of text"],
    ["Files in", "up to 50 files, 4 MiB in total"],
    ["Files out", "up to 50 files, 100 MiB in total"],
    ["Runs", "one at a time per person, 100 per day"],
    ["Live output", "first 256 KB; Full log has everything"],
  ];
  return (
    <div className="shade" onClick={onClose}>
      <div
        className="drawer help"
        role="dialog"
        aria-label="Help and examples"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="row split">
          <h1>Using sessions</h1>
          <button className="mini" aria-label="Close" onClick={onClose}>
            <X />
          </button>
        </div>
        <p className={"engine " + (engine ? "up" : "down")}>
          <i />
          {engine
            ? "Orbiter worker connected"
            : "Orbiter worker offline. Runs wait until it starts."}
        </p>
        <h2>How it works</h2>
        <ol className="steps">
          <li>
            Write Orbiter commands in the <b>Commands</b> tab. Do not type the
            program name: <code>-v 2 -define S -set …</code> is enough.
          </li>
          <li>
            Press <b>Run</b> or <kbd>⌘/Ctrl</kbd> + <kbd>Enter</kbd>. Output
            streams live below. <b>Stop</b> cancels the run.
          </li>
          <li>
            A line that starts with <code>orbiter</code> begins a new step.
            Other lines continue the current step. Steps run in order in the
            same folder, so a step can read files an earlier step wrote.
          </li>
          <li>
            Upload data files in the <b>Files</b> panel and use them by name,
            for example <code>-csv_file_select_cols data.csv _out C0</code>.
          </li>
          <li>
            Files the commands create appear under <b>Results</b>. Click any
            file to preview it, or download it from the preview.
          </li>
          <li>
            Lines starting with <code>#</code> are comments.{" "}
            <code>ESTIMATE 3m</code> before the commands declares the expected
            run time. Sessions save automatically. Double-click a tab to rename
            it.
          </li>
        </ol>
        <h2>Labels and makefiles</h2>
        <section className="example">
          <b>Labels</b>
          <p>
            Give a long text a name on a line of its own, then write{" "}
            <code>$(NAME)</code> wherever you need it.
          </p>
          <pre>
            {'PRIMES="2,3,5,7,11,13"\n'}
            {"orbiter -v 2 -define S -set -here $(PRIMES) -end -print_symbols"}
          </pre>
        </section>
        <section className="example">
          <b>Makefiles</b>
          <p>
            Upload a makefile in the <b>Files</b> panel to see its targets. Run
            one from the list, or add it to your commands as a <code>MAKE</code>{" "}
            line. Running from the list leaves your commands as they are. If the
            session has several makefiles, name the file:{" "}
            <code>MAKE -f graphs.mk Hamming_3_2</code>.
          </p>
          <pre>MAKE Hamming_3_2</pre>
        </section>
        <h2>Limits</h2>
        <dl className="limits">
          {rows.map(([k, v]) => (
            <React.Fragment key={k}>
              <dt>{k}</dt>
              <dd>{v}</dd>
            </React.Fragment>
          ))}
        </dl>
        <h2>Examples</h2>
        {examples.map((ex) => (
          <section className="example" key={ex.name}>
            <b>{ex.title}</b>
            <p>
              {ex.description}
              {ex.file && (
                <>
                  {" "}
                  Upload <b>{ex.file.name}</b> in the Files panel first.
                </>
              )}
            </p>
            <pre>{ex.command}</pre>
            <div className="row">
              <button
                className="mini"
                onClick={() => onInsert(ex.command, true)}
              >
                Replace code
              </button>
              <button
                className="mini"
                onClick={() => onInsert(ex.command, false)}
              >
                Add as new step
              </button>
              <button
                className="mini"
                onClick={async () => {
                  try {
                    await navigator.clipboard.writeText(ex.command);
                    setCopied(ex.name);
                    setTimeout(() => setCopied(""), 1500);
                  } catch {}
                }}
              >
                <Copy />
                {copied === ex.name ? "Copied" : "Copy"}
              </button>
              {ex.file && <FileLink file={ex.file} />}
            </div>
          </section>
        ))}
      </div>
    </div>
  );
}

export default function Sessions({
  api,
  notify,
  engine,
  limits,
}: {
  api: Api;
  notify: (m: string) => void;
  engine: boolean;
  limits?: any;
}) {
  const [list, setList] = useState<any[] | null>(null),
    [cur, setCur] = useState(idFromHash),
    [ws, setWs] = useState<any>(null),
    [code, setCode] = useState(""),
    [title, setTitle] = useState(""),
    [files, setFiles] = useState<any[]>([]),
    [makefiles, setMakefiles] = useState<Makefile[]>([]),
    [runs, setRuns] = useState<any[]>([]),
    [runId, setRunId] = useState(0),
    [run, setRun] = useState<any>(null),
    [out, setOut] = useState(""),
    [saving, setSaving] = useState("saved"),
    [starting, setStarting] = useState(false),
    [tabs, setTabs] = useState<Target[]>([]),
    [view, setView] = useState("code"),
    [renaming, setRenaming] = useState(false),
    [help, setHelp] = useState(false);
  const offset = useRef(0);
  const dirty = !!ws && (code !== ws.code || title !== ws.title);
  const latest = useRef<any>({});
  latest.current = { cur, code, title, dirty };

  const loadList = async () => {
    try {
      setList(await api("workspaces"));
    } catch (e) {
      notify(e.message);
    }
  };
  const loadDetail = async (id: number, first = false) => {
    try {
      const d = await api("workspace?id=" + id);
      setFiles(d.files);
      setMakefiles(d.makefiles || []);
      setRuns(d.runs);
      if (first) {
        setWs(d);
        setCode(d.code);
        setTitle(d.title);
        setSaving("saved");
        setRun(null);
        setOut("");
        setTabs([]);
        setView("code");
        setRunId(d.runs[0]?.id || 0);
      }
    } catch (e) {
      notify(e.message);
      if (first) go(0, true);
    }
  };
  const save = async () => {
    const { cur, code, title } = latest.current;
    setSaving("saving");
    try {
      await api("ws_save", { id: cur, code, title });
      setWs((w) => (w && w.id === cur ? { ...w, code, title } : w));
      setSaving("saved");
      loadList();
    } catch (e) {
      setSaving("error");
      notify(e.message);
    }
  };
  function go(id: number, replace = false) {
    const hash = id ? "#/sessions/" + id : "#/sessions";
    if (location.hash !== hash)
      history[replace ? "replaceState" : "pushState"](null, "", hash);
    setCur(id);
  }
  async function open(id: number) {
    if (latest.current.dirty) await save();
    go(id);
  }
  async function create() {
    if (latest.current.dirty) await save();
    try {
      const r = await api("ws_new", {});
      await loadList();
      go(r.id);
    } catch (e) {
      notify(e.message);
    }
  }
  async function remove(id: number, name: string) {
    if (!confirm(`Delete "${name}" with its files and run history?`)) return;
    try {
      await api("ws_delete", { id });
      const rest = (list || []).filter((s) => s.id !== id);
      setList(rest);
      if (id === cur) go(rest[0]?.id || 0, true);
    } catch (e) {
      notify(e.message);
    }
  }

  useEffect(() => {
    loadList();
    const sync = () => setCur(idFromHash());
    addEventListener("popstate", sync);
    addEventListener("hashchange", sync);
    return () => {
      removeEventListener("popstate", sync);
      removeEventListener("hashchange", sync);
      const l = latest.current;
      if (l.dirty)
        api("ws_save", { id: l.cur, code: l.code, title: l.title }).catch(
          () => {},
        );
    };
  }, []);
  // Open the most recent session, or start the first one.
  useEffect(() => {
    if (list === null || cur) return;
    if (list.length) go(list[0].id, true);
    else create();
  }, [list, cur]);
  useEffect(() => {
    if (cur) loadDetail(cur, true);
  }, [cur]);
  // Autosave shortly after the last edit.
  useEffect(() => {
    if (!dirty) return;
    setSaving("dirty");
    const t = setTimeout(save, 800);
    return () => clearTimeout(t);
  }, [code, title]);
  // Follow a run: poll for new output until it has ended and been read.
  useEffect(() => {
    if (!runId) {
      setRun(null);
      setOut("");
      return;
    }
    let dead = false,
      timer: any;
    offset.current = 0;
    setOut("");
    const tick = async () => {
      try {
        const r = await api(`run?id=${runId}&from=${offset.current}`);
        if (dead) return;
        setOut((o) => (r.reset ? r.chunk : o + r.chunk));
        offset.current = r.next;
        setRun(r);
        const more = r.next < r.total;
        if (ACTIVE.includes(r.state) || more)
          timer = setTimeout(tick, more ? 40 : 600);
        else {
          loadDetail(latest.current.cur);
          loadList();
        }
      } catch {
        if (!dead) timer = setTimeout(tick, 2000);
      }
    };
    tick();
    return () => {
      dead = true;
      clearTimeout(timer);
    };
  }, [runId]);

  // Runs the editor code, or one makefile target without touching the code.
  async function start(make?: { file: string; target: string }) {
    setStarting(true);
    try {
      const r = await api("ws_run", { id: cur, ...(make || { code }) });
      if (!make) setWs((w) => (w ? { ...w, code } : w));
      await loadDetail(cur);
      setRunId(r.run);
    } catch (e) {
      notify(e.message);
    } finally {
      setStarting(false);
    }
  }
  function openFile(t: Target) {
    setTabs((l) => (l.some((x) => x.key === t.key) ? l : [...l, t]));
    setView(t.key);
  }
  function closeFile(key: string) {
    setTabs((l) => l.filter((x) => x.key !== key));
    setView((v) => (v === key ? "code" : v));
  }
  function insertExample(cmd: string, replace: boolean) {
    setCode((c) => {
      if (replace || !c.trim()) return cmd + "\n";
      // An option needs the program name to start a step of its own.
      const step = cmd.startsWith("-") ? "orbiter " + cmd : cmd;
      return c.replace(/\s*$/, "") + "\n" + step + "\n";
    });
    setView("code");
    setHelp(false);
  }
  async function stop() {
    try {
      await api("action", { id: runId, action: "cancel" });
    } catch (e) {
      notify(e.message);
    }
  }
  const active = starting || (run && ACTIVE.includes(run.state));

  return (
    <div className="sessions">
      <div className="tabs">
        <div className="tablist" role="tablist">
          {(list || []).map((s) => (
            <div
              key={s.id}
              role="tab"
              aria-selected={s.id === cur}
              tabIndex={0}
              className={"tab" + (s.id === cur ? " on" : "")}
              onClick={() => s.id !== cur && open(s.id)}
              onKeyDown={(e) => e.key === "Enter" && s.id !== cur && open(s.id)}
            >
              <span className={"dot " + (s.last || "none")} />
              {s.id === cur && renaming ? (
                <input
                  className="rename"
                  autoFocus
                  aria-label="Session name"
                  value={title}
                  maxLength={80}
                  onClick={(e) => e.stopPropagation()}
                  onChange={(e) => setTitle(e.target.value)}
                  onBlur={() => setRenaming(false)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" || e.key === "Escape")
                      setRenaming(false);
                  }}
                />
              ) : (
                <span
                  className="name"
                  title={s.id === cur ? "Double-click to rename" : undefined}
                  onDoubleClick={() => s.id === cur && setRenaming(true)}
                >
                  {s.id === cur ? title || s.title : s.title}
                </span>
              )}
              <button
                aria-label={"Delete " + s.title}
                title="Delete session"
                className="x"
                onClick={(e) => {
                  e.stopPropagation();
                  remove(s.id, s.title);
                }}
              >
                <X />
              </button>
            </div>
          ))}
        </div>
        <button
          className="mini add"
          onClick={create}
          title="New session"
          aria-label="New session"
        >
          <Plus />
        </button>
        <SessionMenu list={list || []} cur={cur} onPick={open} />
        <div className="grow" />
        <div className="actions2">
          <small className={"saved " + saving}>
            {saving === "saving"
              ? "Saving…"
              : saving === "dirty"
                ? "Unsaved"
                : saving === "error"
                  ? "Not saved"
                  : "Saved"}
          </small>
          <button
            className="helpbtn"
            onClick={() => setHelp(true)}
            title={
              (engine ? "Orbiter connected" : "Orbiter worker offline") +
              " · Help and examples"
            }
            aria-label="Help and examples"
          >
            <CircleHelp />
            <i className={engine ? "up" : "down"} />
          </button>
          {active && run && ACTIVE.includes(run.state) ? (
            <button className="stop" onClick={stop}>
              <Square />
              Stop
            </button>
          ) : (
            <button
              className="primary run"
              disabled={!ws || starting || !code.trim()}
              onClick={() => start()}
            >
              <Play />
              {starting ? "Starting…" : "Run"}
              <kbd>⌘↵</kbd>
            </button>
          )}
        </div>
      </div>
      <div className="work">
        <div className="ide">
          <section className="card codecard">
            <div className="panebar filetabs" role="tablist">
              <button
                role="tab"
                aria-selected={view === "code"}
                className={"ftab" + (view === "code" ? " on" : "")}
                onClick={() => setView("code")}
              >
                <SquareTerminal />
                Commands
              </button>
              {tabs.map((t) => (
                <div
                  key={t.key}
                  role="tab"
                  aria-selected={view === t.key}
                  className={"ftab" + (view === t.key ? " on" : "")}
                  onClick={() => setView(t.key)}
                  title={t.name}
                >
                  <FileTypeIcon name={t.name} />
                  <span className="name">{t.name}</span>
                  <button
                    aria-label={"Close " + t.name}
                    className="x"
                    onClick={(e) => {
                      e.stopPropagation();
                      closeFile(t.key);
                    }}
                  >
                    <X />
                  </button>
                </div>
              ))}
            </div>
            {view === "code" ? (
              <Editor
                value={code}
                onChange={setCode}
                onRun={() => !active && start()}
              />
            ) : (
              tabs.some((t) => t.key === view) && (
                <Preview target={tabs.find((t) => t.key === view)!} />
              )
            )}
          </section>
          <Files
            files={files}
            results={run && !ACTIVE.includes(run.state) ? run.files || [] : []}
            runId={run?.id}
            wsId={cur}
            api={api}
            notify={notify}
            reload={() => loadDetail(cur)}
            onOpen={openFile}
            onRemoved={closeFile}
            active={view}
          >
            {makefiles.length > 0 && (
              <Targets
                key={cur}
                makefiles={makefiles}
                busy={!!active}
                onRun={(file, target) => start({ file, target })}
                onInsert={(line) => {
                  insertExample(line, false);
                  notify("Added to the commands: " + line);
                }}
              />
            )}
          </Files>
          <Output
            text={out}
            run={run}
            runs={runs}
            onPick={(id: number) => setRunId(id)}
            onOpen={openFile}
          />
        </div>
      </div>
      {help && (
        <Help
          engine={engine}
          limits={limits}
          onClose={() => setHelp(false)}
          onInsert={insertExample}
        />
      )}
    </div>
  );
}

import React, { useEffect, useState } from "react";
import {
  ArrowUpRight,
  FileText,
  Mail,
  Paperclip,
  PenLine,
  SquareTerminal,
} from "lucide-react";
import { CopyButton, FileLink } from "./buttons";
import { examples, Example } from "./examples";
import { resources } from "./limits";

const block = (command: string) =>
  "BEGIN ORBITER\n" + command + "\nEND ORBITER";
const groups = [...new Set(examples.map((e) => e.group))];

const topics: [id: string, title: string][] = [
  ["start", "Quick start"],
  ["examples", "Examples"],
  ["labels", "Labels"],
  ["makefiles", "Makefiles"],
  ["files", "Steps and files"],
  ["results", "Results and PDFs"],
  ["replies", "Replies"],
  ["magma", "Magma"],
  ["limits", "Limits"],
  ["problems", "Problems"],
];
const showTopic = (id: string) =>
  document.getElementById("guide-" + id)?.scrollIntoView();

function Topic({ id, children }: { id: string; children: React.ReactNode }) {
  return (
    <section className="card topic" id={"guide-" + id}>
      <h2>{topics.find(([t]) => t === id)![1]}</h2>
      {children}
    </section>
  );
}

function Examples({ inbox, api, notify }) {
  const [current, setCurrent] = useState<Example>(examples[0]),
    [busy, setBusy] = useState(false);
  const { title, description, command, result, file } = current;
  const body = block(command);
  async function openSession() {
    setBusy(true);
    try {
      const { id } = await api("ws_new", { title });
      await api("ws_save", { id, code: command });
      if (file)
        await api("ws_upload", { id, name: file.name, data: btoa(file.text) });
      location.hash = "#/sessions/" + id;
    } catch (e) {
      notify(e.message);
      setBusy(false);
    }
  }
  return (
    <div className="gallery">
      <nav aria-label="Examples">
        {groups.map((group) => (
          <div key={group}>
            <small>{group}</small>
            {examples
              .filter((e) => e.group === group)
              .map((e) => (
                <button
                  key={e.name}
                  className={e === current ? "active" : ""}
                  aria-pressed={e === current}
                  onClick={() => setCurrent(e)}
                >
                  {e.name}
                </button>
              ))}
          </div>
        ))}
      </nav>
      <div>
        <h3>{title}</h3>
        <p>{description}</p>
        <pre>{body}</pre>
        {file && (
          <div className="attach">
            <Paperclip />
            <span>
              Attach <b>{file.name}</b> to the email.
            </span>
            <FileLink file={file} />
            <details>
              <summary>Show the file</summary>
              <pre>{file.text}</pre>
            </details>
          </div>
        )}
        <p>
          <b>You get</b> &nbsp;{result}
        </p>
        <div className="row">
          <a
            className="button primary"
            href={
              "mailto:" +
              inbox +
              "?subject=" +
              encodeURIComponent(title) +
              "&body=" +
              encodeURIComponent(body)
            }
          >
            Open email app <ArrowUpRight />
          </a>
          <CopyButton text={body} notify={notify} title="Copy message" />
          <button disabled={busy} onClick={openSession}>
            <SquareTerminal />
            Open in a new session
          </button>
        </div>
      </div>
    </div>
  );
}

export default function Guide({ data, api, notify }) {
  useEffect(() => {
    const show = () => showTopic(location.hash.split("/")[2]);
    show();
    addEventListener("hashchange", show);
    return () => removeEventListener("hashchange", show);
  }, []);
  return (
    <div className="manual">
      <h1>Submission guide</h1>
      <p>
        Send Orbiter commands by email and get the results back as files and
        PDFs. Labels, makefiles and all commands below work in{" "}
        <a href="#/sessions">Sessions</a> too, without the{" "}
        <code>BEGIN ORBITER</code> and <code>END ORBITER</code> lines.
      </p>
      <nav className="topics" aria-label="On this page">
        {topics.map(([id, title]) => (
          <a key={id} href={"#/guide/" + id} onClick={() => showTopic(id)}>
            {title}
          </a>
        ))}
      </nav>

      <Topic id="start">
        <ol className="trio">
          <li>
            <PenLine />
            <b>Write</b>
            <p>
              Put your commands between the lines <code>BEGIN ORBITER</code> and{" "}
              <code>END ORBITER</code>. The subject becomes the name of the job.
            </p>
          </li>
          <li>
            <Mail />
            <b>Send</b>
            <p>
              Send it as plain text from <b>{data.email}</b>. Attach the files
              that your commands read.
            </p>
          </li>
          <li>
            <FileText />
            <b>Receive</b>
            <p>
              The answer has the output, the files and a PDF of every TeX
              report. You also find it in <a href="#/jobs">Jobs</a>.
            </p>
          </li>
        </ol>
        <div className="address">
          <span>Send to</span>
          <b>{data.inbox}</b>
          <CopyButton text={data.inbox} notify={notify} />
        </div>
      </Topic>

      <Topic id="examples">
        <p>Choose one, send it as it is, or change it first.</p>
        <Examples inbox={data.inbox} api={api} notify={notify} />
      </Topic>

      <Topic id="labels">
        <p>
          A label gives a long text a short name. Define it on a line of its own
          and write <code>$(NAME)</code> where you need the text.
        </p>
        <pre>
          {block(
            'MY-SET="1, 2, 3, 5, 8, 13"   # a comment\norbiter -v 2 -define S -set -here $(MY-SET) -end -print_symbols',
          )}
        </pre>
        <ul>
          <li>
            Names may have letters, digits, <code>_</code>, <code>-</code> and{" "}
            <code>.</code>
          </li>
          <li>A label may use other labels, in any order.</li>
          <li>
            Put quotation marks around lists that contain spaces. To continue a
            long list on the next line, end the line with <code>\</code>
          </li>
          <li>
            If a label is defined twice, the last definition counts. If one is
            missing, the job does not start and the answer names it.
          </li>
        </ul>
      </Topic>

      <Topic id="makefiles">
        <p>
          You can use the makefile that you already have. Attach it and write{" "}
          <code>MAKE</code> with the name of a target.
        </p>
        <pre>{block("MAKE field_report")}</pre>
        <div className="uses">
          {[
            ["MAKE primes hamming", "Runs two targets, in this order."],
            [
              "Q=7\nMAKE field_report",
              "Replaces the value of Q in the makefile for this job.",
            ],
            [
              "MAKE -f graphs.mk hamming",
              "Says which file to use if you attach several.",
            ],
          ].map(([code, text]) => (
            <div key={code}>
              <pre>{code}</pre>
              <p>{text}</p>
            </div>
          ))}
        </div>
        <ul>
          <li>
            Call the file <code>makefile</code>, <code>Makefile</code> or{" "}
            <code>GNUmakefile</code>, or let the name end in <code>.mk</code> or{" "}
            <code>.makefile</code>
          </li>
          <li>Targets that a target depends on run first.</li>
          <li>
            Only lines that start with <code>$(ORBITER)</code> or{" "}
            <code>orbiter</code> run. <code>pdflatex</code>, <code>open</code>{" "}
            and <code>echo</code> lines are skipped, because PDFs are made
            automatically.
          </li>
          <li>
            A target with another command, such as <code>cp</code>, or with{" "}
            <code>&gt;</code> or <code>&amp;&amp;</code> is refused. The answer
            says which one.
          </li>
          <li>
            <b>In Sessions</b>, upload the makefile in the Files panel. Its
            targets appear in a list and you run them with one click.
          </li>
        </ul>
      </Topic>

      <Topic id="files">
        <p>
          A job can have several steps. Each line that starts with{" "}
          <code>orbiter</code> begins a new one, and other lines continue it.
          All steps share one folder, so a step can read what an earlier one
          wrote.
        </p>
        <pre>
          {block(
            "orbiter -v 2 -define G -graph -Hamming 3 2 -end\n  -with G -do -graph_theoretic_activity -export_csv -end\norbiter -v 2 -csv_file_select_cols Hamming_3_2.csv _one C0",
          )}
        </pre>
        <ul>
          <li>The first step that fails stops the job.</li>
          <li>
            Use attached files by their name. Put quotation marks around names
            and values that contain spaces.
          </li>
          <li>
            A line with only <code>---</code> also separates two steps.
          </li>
          <li>
            Orbiter runs offline, and no shell commands run. Programs such as
            GAP are not available.
          </li>
        </ul>
      </Topic>

      <Topic id="results">
        <ul>
          <li>
            Every TeX report that Orbiter writes is compiled to a <b>PDF</b> and
            attached. You do not need <code>pdflatex</code> lines.
          </li>
          <li>
            <b>If a step fails</b>, you still get the files and PDFs that were
            written before, and the log that shows the error.
          </li>
          <li>
            PDF, TeX, CSV, text and image files are attached, up to 20 MiB. All
            other files are in <a href="#/jobs">Jobs</a>, for 7 days.
          </li>
          <li>Everyone in To or CC of your message gets the answer too.</li>
        </ul>
      </Topic>

      <Topic id="replies">
        <p>
          <b>Reply</b> to a result with a new block to go on from there. The new
          job has all files of the earlier one: what you attached, what it
          wrote, and what you attach now.
        </p>
        <pre>
          {block("orbiter -v 2 -csv_file_select_cols Hamming_3_2.csv _one C0")}
        </pre>
        <ul>
          <li>
            Files carry over, objects do not. Repeat <code>-define G …</code> if
            you need G again.
          </li>
          <li>
            An attached makefile carries over too, so a reply can be just{" "}
            <code>MAKE hamming</code>
          </li>
          <li>Wait for the result before you reply.</li>
          <li>
            Write above the quoted text. If your mail app does not mark quotes
            with <code>&gt;</code>, delete them.
          </li>
          <li>
            This works for 7 days, with up to 50 files and 4 MiB. Files that do
            not fit are listed at the top of the output.
          </li>
        </ul>
      </Topic>

      <Topic id="magma">
        <p>
          Some Orbiter commands need Magma, for example{" "}
          <code>-conjugacy_classes_by_magma</code>. You do nothing special: the
          portal sends this part to a connected computer that has Magma and then
          continues your job.
        </p>
        <ul>
          <li>
            If no such computer is connected, the step stops with “This step
            needs Magma, but no Magma machine is connected right now.”
          </li>
          <li>
            The same question always gets the same stored answer, so later jobs
            are faster and the numbering of classes does not change.
          </li>
        </ul>
      </Topic>

      <Topic id="limits">
        <div className="scroll">
          <table>
            <thead>
              <tr>
                <th></th>
                <th>Email</th>
                <th>Sessions</th>
              </tr>
            </thead>
            <tbody>
              {[
                [
                  "Jobs",
                  "10 per 24 hours, 2 waiting",
                  "100 per 24 hours, 1 at a time",
                ],
                ["Input files", "8 files, 4 MiB", "50 files, 4 MiB"],
                ["Result files", "50 files, 100 MiB", "50 files, 100 MiB"],
                ["Time for all steps and PDFs", "30 minutes", "30 minutes"],
                ["Text of a job", "256 KiB", "256 KiB"],
                ["Results are kept", "7 days", "7 days"],
              ].map((row) => (
                <tr key={row[0]}>
                  {row.map((cell, i) => (
                    <td key={i}>{cell}</td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        <p>
          Each job has {resources(data.limits)}. If you know how long a job
          takes, write <code>ESTIMATE 3m</code> before the first command.
          Estimates above 30 minutes are refused, and so is an unchanged copy of
          a job that ran out of time in the past 7 days.
        </p>
      </Topic>

      <Topic id="problems">
        <dl className="faq">
          {[
            [
              "The label $(…) is not defined",
              "Check the spelling, also capital letters. Define the label on a line of its own.",
            ],
            [
              "There is no target … in makefile",
              "The answer lists the targets of the file. Copy the name from there.",
            ],
            [
              "MAKE … needs a makefile",
              "Attach the makefile, and check its name. Browsers and mail apps may turn it into makefile.txt or makefile (1). Rename it, or give it a name that ends in .mk",
            ],
            [
              "The command “cp …” cannot be run",
              "The target uses a shell command. Remove the line, or run its orbiter commands directly.",
            ],
            [
              "Orbiter step … exited with status …",
              "Orbiter stopped with an error. The last lines of the output usually say why.",
            ],
            [
              "No answer at all",
              "Send from the address above, directly to the address of the portal, with one block per message and BEGIN ORBITER and END ORBITER on lines of their own.",
            ],
          ].map(([problem, help]) => (
            <React.Fragment key={problem}>
              <dt>{problem}</dt>
              <dd>{help}</dd>
            </React.Fragment>
          ))}
        </dl>
      </Topic>
    </div>
  );
}

import React from "react";
import { Copy, Download } from "lucide-react";
import type { ExampleFile } from "./examples";

export function CopyButton({
  text,
  notify,
  title = "Copy",
}: {
  text: string;
  notify: (m: string) => void;
  title?: string;
}) {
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

export function FileLink({ file }: { file: ExampleFile }) {
  return (
    <a
      className="button"
      download={file.name}
      href={
        "data:application/octet-stream;charset=utf-8," +
        encodeURIComponent(file.text)
      }
    >
      <Download />
      Download {file.name}
    </a>
  );
}

import { useMemo, type CSSProperties, type ReactNode } from "react";
import { common, createLowlight } from "lowlight";
import "./file-source.css";

const highlighter = createLowlight(common);
const commonNames: ReadonlyMap<string, string> = new Map([
  [".bashrc", "bash"],
  [".zshrc", "bash"],
  ["zsh", "bash"],
  ["jsonc", "json"],
  ["plist", "xml"],
]);

type Token = ReturnType<typeof highlighter.highlight>["children"][number];

function sourceLines(name: string, text: string): ReactNode[][] {
  const source = text.replace(/\r\n?/g, "\n");
  const filename = name.toLowerCase();
  const extension = filename.slice(filename.lastIndexOf(".") + 1);
  const language = commonNames.get(filename) ?? commonNames.get(extension) ?? extension;
  if (!highlighter.registered(language)) return source.split("\n").map((line) => [line]);

  // Tokenize the full file so strings and comments can span multiple lines.
  const lines: ReactNode[][] = [[]];
  const append = (tokens: Token[], inheritedClass = "") => {
    for (const token of tokens) {
      if (token.type === "element") {
        const classes = token.properties.className;
        const className = Array.isArray(classes) ? classes.join(" ") : "";
        append(token.children, (inheritedClass + " " + className).trim());
      } else if (token.type === "text") {
        token.value.split("\n").forEach((part, index) => {
          if (index > 0) lines.push([]);
          if (!part) return;
          const line = lines[lines.length - 1];
          line.push(inheritedClass ? <span key={line.length} className={inheritedClass}>{part}</span> : part);
        });
      }
    }
  };
  append(highlighter.highlight(language, source).children);
  return lines;
}

export default function FileSource({ name, text }: { name: string; text: string }) {
  const lines = useMemo(() => sourceLines(name, text), [name, text]);
  const gutter = `${String(lines.length).length}ch`;
  return <pre className="file-text" style={{ "--file-line-digits": gutter } as CSSProperties}>
    <code>{lines.map((line, index) => <span className="file-line" key={index}>
      <span className="file-line-number" data-line={index + 1} aria-hidden="true" />
      {line}{index + 1 < lines.length && "\n"}
    </span>)}</code>
  </pre>;
}

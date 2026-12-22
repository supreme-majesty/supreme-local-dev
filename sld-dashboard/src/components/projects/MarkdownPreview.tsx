import { Fragment, type ReactNode } from "react";

/**
 * Clean, zero-dependency, XSS-safe Markdown preview renderer for the Files tab.
 * Supports headings, paragraphs, bold/italic/strike, inline code, fenced code blocks,
 * links, blockquotes, lists, tables, and horizontal rules.
 */

function renderInline(text: string): ReactNode[] {
  const tokens: ReactNode[] = [];
  // Matches `code`, **bold**, *italic*, ~~strike~~, [label](url)
  const re = /(`[^`]+`|\*\*[^*]+\*\*|__[^_]+__|~~[^~]+~~|\*[^*\n]+\*|\[([^\]]+)\]\(([^)\s]+)\))/g;
  let last = 0;
  let m: RegExpExecArray | null;
  let idx = 0;

  while ((m = re.exec(text)) !== null) {
    if (m.index > last) {
      tokens.push(<Fragment key={idx++}>{text.slice(last, m.index)}</Fragment>);
    }
    const raw = m[0];
    if (raw.startsWith("`") && raw.endsWith("`")) {
      tokens.push(
        <code
          key={idx++}
          className="rounded bg-[var(--muted)] px-1.5 py-0.5 font-mono text-[12px] text-blue-300"
        >
          {raw.slice(1, -1)}
        </code>,
      );
    } else if ((raw.startsWith("**") && raw.endsWith("**")) || (raw.startsWith("__") && raw.endsWith("__"))) {
      tokens.push(
        <strong key={idx++} className="font-semibold text-[var(--foreground)]">
          {renderInline(raw.slice(2, -2))}
        </strong>,
      );
    } else if (raw.startsWith("~~") && raw.endsWith("~~")) {
      tokens.push(
        <del key={idx++} className="opacity-70">
          {renderInline(raw.slice(2, -2))}
        </del>,
      );
    } else if (raw.startsWith("*") && raw.endsWith("*")) {
      tokens.push(
        <em key={idx++} className="italic">
          {renderInline(raw.slice(1, -1))}
        </em>,
      );
    } else if (m[2] !== undefined && m[3] !== undefined) {
      const href = m[3];
      const safe = /^https?:\/\/|^mailto:|^#|\//.test(href);
      tokens.push(
        safe ? (
          <a
            key={idx++}
            href={href}
            target={href.startsWith("http") ? "_blank" : undefined}
            rel={href.startsWith("http") ? "noopener noreferrer" : undefined}
            className="text-blue-400 underline underline-offset-2 hover:text-blue-300"
          >
            {m[2]}
          </a>
        ) : (
          <span key={idx++}>{m[2]}</span>
        ),
      );
    }
    last = m.index + raw.length;
  }

  if (last < text.length) {
    tokens.push(<Fragment key={idx++}>{text.slice(last)}</Fragment>);
  }
  return tokens;
}

export function MarkdownPreview({ content }: { content: string }) {
  const lines = content.replace(/\r\n/g, "\n").split("\n");
  const blocks: ReactNode[] = [];
  let i = 0;
  let key = 0;

  while (i < lines.length) {
    const line = lines[i];

    // Blank line
    if (!line.trim()) {
      i++;
      continue;
    }

    // Fenced code block
    const fence = line.match(/^```(\w*)/);
    if (fence) {
      const lang = fence[1];
      const codeLines: string[] = [];
      i++;
      while (i < lines.length && !lines[i].startsWith("```")) {
        codeLines.push(lines[i]);
        i++;
      }
      if (i < lines.length) i++;
      blocks.push(
        <div key={key++} className="my-3 overflow-hidden rounded-lg border border-[var(--border)] bg-[#090d16]">
          {lang && (
            <div className="border-b border-[var(--border)]/60 px-3 py-1 font-mono text-[10px] uppercase tracking-wider text-[var(--muted-foreground)]">
              {lang}
            </div>
          )}
          <pre className="overflow-x-auto p-3 font-mono text-xs leading-relaxed text-slate-200">
            <code>{codeLines.join("\n")}</code>
          </pre>
        </div>,
      );
      continue;
    }

    // Horizontal rule
    if (/^(-{3,}|\*{3,}|_{3,})$/.test(line.trim())) {
      blocks.push(<hr key={key++} className="my-4 border-[var(--border)]" />);
      i++;
      continue;
    }

    // Headings
    const hm = line.match(/^(#{1,6})\s+(.+)$/);
    if (hm) {
      const level = hm[1].length;
      const cls =
        level === 1
          ? "mt-5 mb-3 pb-1.5 border-b border-[var(--border)] text-xl font-bold text-[var(--foreground)]"
          : level === 2
            ? "mt-5 mb-2 pb-1 border-b border-[var(--border)]/60 text-lg font-semibold text-[var(--foreground)]"
            : level === 3
              ? "mt-4 mb-2 text-base font-semibold text-[var(--foreground)]"
              : "mt-3 mb-1.5 text-sm font-semibold text-[var(--foreground)]";
      blocks.push(
        <div key={key++} className={cls}>
          {renderInline(hm[2])}
        </div>,
      );
      i++;
      continue;
    }

    // Blockquote
    if (line.trimStart().startsWith(">")) {
      const qLines: string[] = [];
      while (i < lines.length && lines[i].trimStart().startsWith(">")) {
        qLines.push(lines[i].trimStart().replace(/^>\s?/, ""));
        i++;
      }
      blocks.push(
        <blockquote
          key={key++}
          className="my-3 border-l-2 border-blue-400/70 bg-blue-500/5 pl-3 pr-2 py-1.5 text-sm text-[var(--muted-foreground)]"
        >
          {qLines.map((ql, idx) => (
            <p key={idx}>{renderInline(ql)}</p>
          ))}
        </blockquote>,
      );
      continue;
    }

    // GFM Table
    if (
      line.includes("|") &&
      i + 1 < lines.length &&
      /^\s*\|?[\s:-]+\|[\s|:-]*$/.test(lines[i + 1])
    ) {
      const splitRow = (row: string) =>
        row
          .trim()
          .replace(/^\||\|$/g, "")
          .split("|")
          .map((c) => c.trim());
      const headers = splitRow(line);
      i += 2;
      const rows: string[][] = [];
      while (i < lines.length && lines[i].includes("|") && lines[i].trim() !== "") {
        rows.push(splitRow(lines[i]));
        i++;
      }
      blocks.push(
        <div key={key++} className="my-3 overflow-x-auto rounded-lg border border-[var(--border)]">
          <table className="w-full text-left text-xs">
            <thead className="bg-[var(--muted)]/50 text-[var(--foreground)]">
              <tr>
                {headers.map((h, ci) => (
                  <th key={ci} className="border-b border-[var(--border)] px-3 py-2 font-semibold">
                    {renderInline(h)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--border)]/60">
              {rows.map((r, ri) => (
                <tr key={ri}>
                  {headers.map((_, ci) => (
                    <td key={ci} className="px-3 py-1.5 text-[var(--foreground)]/90">
                      {renderInline(r[ci] ?? "")}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>,
      );
      continue;
    }

    // Unordered or ordered list
    if (/^\s*([-*+]|\d+\.)\s+/.test(line)) {
      const ordered = /^\s*\d+\.\s+/.test(line);
      const items: string[] = [];
      while (i < lines.length && /^\s*([-*+]|\d+\.)\s+/.test(lines[i])) {
        items.push(lines[i].replace(/^\s*([-*+]|\d+\.)\s+/, ""));
        i++;
      }
      const Tag = ordered ? "ol" : "ul";
      blocks.push(
        <Tag
          key={key++}
          className={ordered ? "my-2 list-decimal pl-5 space-y-1 text-sm" : "my-2 list-disc pl-5 space-y-1 text-sm"}
        >
          {items.map((it, idx) => (
            <li key={idx} className="text-[var(--foreground)]/90">
              {renderInline(it)}
            </li>
          ))}
        </Tag>,
      );
      continue;
    }

    // Paragraph
    const para: string[] = [];
    while (
      i < lines.length &&
      lines[i].trim() !== "" &&
      !lines[i].startsWith("```") &&
      !/^#{1,6}\s/.test(lines[i]) &&
      !lines[i].trimStart().startsWith(">") &&
      !/^\s*([-*+]|\d+\.)\s+/.test(lines[i])
    ) {
      para.push(lines[i]);
      i++;
    }
    blocks.push(
      <p key={key++} className="my-2.5 text-sm leading-relaxed text-[var(--foreground)]/90">
        {renderInline(para.join(" "))}
      </p>,
    );
  }

  return (
    <div className="h-full overflow-y-auto px-6 py-4 text-[var(--foreground)]">
      {blocks.length > 0 ? (
        <div className="mx-auto max-w-3xl">{blocks}</div>
      ) : (
        <p className="text-xs text-[var(--muted-foreground)]">Empty Markdown document.</p>
      )}
    </div>
  );
}


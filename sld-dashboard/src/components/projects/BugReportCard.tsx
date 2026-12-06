import { useState } from "react";
import { Bug, Check, Copy, Download, ExternalLink, FileCode2, ShieldCheck } from "lucide-react";
import { v2, type ProjectView } from "@/api/v2";

export function BugReportCard({ project }: { project: ProjectView }) {
  const [copied, setCopied] = useState(false);

  const cliCmd = `sld bug-report ${project.id} -o ${project.id}-bug-report.html`;

  const copyCli = () => {
    navigator.clipboard?.writeText(cliCmd).then(() => {
      setCopied(true);
      setTimeout(() => setCopied(false), 1800);
    }).catch(() => undefined);
  };

  return (
    <section className="rounded-lg border border-[var(--border)] bg-[var(--card)] p-4 space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Bug size={16} className="text-amber-400" />
          <h2 className="text-sm font-semibold text-[var(--foreground)]">Shareable Bug-Report Bundle</h2>
          <span className="inline-flex items-center gap-1 rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[10px] font-medium text-emerald-300">
            <ShieldCheck size={11} /> Secrets Redacted
          </span>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <a
            href={v2.projectBugReportUrl(project.id, "html", false)}
            target="_blank"
            rel="noreferrer"
            className="inline-flex items-center gap-1.5 rounded-lg border border-[var(--border)] bg-[var(--background)] px-3 py-1.5 text-xs font-medium text-[var(--foreground)] hover:bg-[var(--card-hover)] transition-colors"
          >
            <ExternalLink size={13} /> Preview HTML
          </a>
          <a
            href={v2.projectBugReportUrl(project.id, "html", true)}
            download
            className="inline-flex items-center gap-1.5 rounded-lg border border-amber-500/40 bg-amber-500/15 px-3 py-1.5 text-xs font-medium text-amber-200 hover:bg-amber-500/25 transition-colors"
          >
            <Download size={13} /> Download HTML
          </a>
          <a
            href={v2.projectBugReportUrl(project.id, "json", true)}
            download
            className="inline-flex items-center gap-1.5 rounded-lg border border-[var(--border)] bg-[var(--background)] px-3 py-1.5 text-xs font-medium text-[var(--foreground)] hover:bg-[var(--card-hover)] transition-colors"
          >
            <FileCode2 size={13} /> Download JSON
          </a>
        </div>
      </div>

      <p className="text-xs text-[var(--muted-foreground)]">
        Exports one self-contained, redacted diagnostic report combining container health, recent ANSI-stripped logs,{" "}
        <code className="font-mono">.env</code> parity diff, failed jobs, SQL N+1 profiler findings, active chaos rules, and
        matching OpenTelemetry traces — ready to attach to GitHub Issues, Linear, or Slack.
      </p>

      <div className="flex items-center justify-between gap-2 rounded-lg border border-[var(--border)] bg-[var(--background)]/60 px-3 py-1.5 text-[11px] font-mono text-[var(--muted-foreground)]">
        <span className="truncate">{cliCmd}</span>
        <button
          type="button"
          onClick={copyCli}
          className="inline-flex items-center gap-1 shrink-0 text-[var(--foreground)] hover:text-cyan-300 transition-colors"
          title="Copy CLI command"
        >
          {copied ? <Check size={12} className="text-emerald-400" /> : <Copy size={12} />}
          {copied ? "Copied" : "Copy"}
        </button>
      </div>
    </section>
  );
}


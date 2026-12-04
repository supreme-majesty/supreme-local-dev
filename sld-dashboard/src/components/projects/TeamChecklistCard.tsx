import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { AlertTriangle, Check, CheckCircle2, ClipboardList, Copy, Info } from "lucide-react";
import { v2, type ProjectView } from "@/api/v2";
import { Button } from "@/components/ui/Button";

export function TeamChecklistCard({ project }: { project: ProjectView }) {
  const [copied, setCopied] = useState(false);
  const { data } = useQuery({
    queryKey: ["v2", "checklist", project.id],
    queryFn: () => v2.checklist(project.id),
    enabled: Boolean(project.id),
  });

  if (!data) return null;

  const copyMarkdown = async () => {
    try {
      await navigator.clipboard.writeText(data.markdown);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      /* ignore clipboard error */
    }
  };

  const allReady = data.ready_count === data.total_count;

  return (
    <div className="rounded-lg border border-[var(--border)] bg-[var(--card)] p-4 space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <h2 className="text-xs font-semibold uppercase tracking-wide text-[var(--muted-foreground)] flex items-center gap-1.5">
            <ClipboardList size={13} /> Team Portability &amp; Readiness
          </h2>
          <span
            className={`text-[11px] px-2 py-0.5 rounded-full border ${
              allReady
                ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-400"
                : "border-amber-500/30 bg-amber-500/10 text-amber-300"
            }`}
          >
            {data.ready_count}/{data.total_count} ready
          </span>
        </div>
        <Button size="sm" variant="ghost" onClick={copyMarkdown} title="Copy Markdown setup checklist for README / PRs">
          {copied ? <Check size={13} className="text-emerald-400" /> : <Copy size={13} />}
          {copied ? "Copied setup guide" : "Copy setup Markdown"}
        </Button>
      </div>

      <ul className="divide-y divide-[var(--border)] text-xs">
        {data.items.map((item) => (
          <li key={item.id} className="flex items-start gap-2.5 py-2 first:pt-0 last:pb-0">
            {item.status === "pass" ? (
              <CheckCircle2 size={14} className="text-emerald-400 shrink-0 mt-0.5" />
            ) : item.status === "warn" ? (
              <AlertTriangle size={14} className="text-amber-400 shrink-0 mt-0.5" />
            ) : (
              <Info size={14} className="text-blue-400 shrink-0 mt-0.5" />
            )}
            <div className="min-w-0">
              <div className="font-medium text-[var(--foreground)]">{item.title}</div>
              <div className="text-[var(--muted-foreground)]">{item.detail}</div>
            </div>
          </li>
        ))}
      </ul>
    </div>
  );
}


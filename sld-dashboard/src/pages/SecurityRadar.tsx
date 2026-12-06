import { useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import {
  AlertOctagon,
  AlertTriangle,
  Box,
  CheckCircle2,
  GitBranch,
  Globe,
  KeyRound,
  Package,
  RefreshCw,
  Shield,
  ShieldAlert,
  ShieldCheck,
} from "lucide-react";
import { v2, type SecurityFinding } from "@/api/v2";
import { Button } from "@/components/ui/Button";
import { cn } from "@/lib/utils";

const sevBadge: Record<SecurityFinding["severity"], string> = {
  critical: "border-red-500/40 bg-red-500/15 text-red-300",
  high: "border-orange-500/40 bg-orange-500/15 text-orange-300",
  medium: "border-amber-500/40 bg-amber-500/15 text-amber-300",
  low: "border-blue-500/40 bg-blue-500/15 text-blue-300",
  info: "border-slate-500/40 bg-slate-500/15 text-slate-300",
};

function categoryIcon(cat: SecurityFinding["category"]) {
  switch (cat) {
    case "secrets":
      return KeyRound;
    case "container":
      return Box;
    case "dependencies":
      return Package;
    case "git":
      return GitBranch;
    default:
      return Shield;
  }
}

export default function SecurityRadar() {
  const [onlineCVE, setOnlineCVE] = useState(false);
  const [sevFilter, setSevFilter] = useState<string>("all");
  const [catFilter, setCatFilter] = useState<string>("all");

  const { data, isLoading, isError, error, isFetching, refetch } = useQuery({
    queryKey: ["v2", "security-radar", onlineCVE],
    queryFn: () => v2.securityRadar({ online: onlineCVE }),
  });

  const findings = useMemo(() => {
    return (data?.findings ?? []).filter((f) => {
      if (sevFilter !== "all" && f.severity !== sevFilter) return false;
      if (catFilter !== "all" && f.category !== catFilter) return false;
      return true;
    });
  }, [data, sevFilter, catFilter]);

  const summary = data?.summary;
  const score = summary?.score ?? 100;
  const scoreColor =
    score >= 85 ? "text-emerald-400" : score >= 60 ? "text-amber-400" : "text-red-400";

  return (
    <div className="space-y-5 max-w-6xl">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold text-[var(--foreground)] flex items-center gap-2">
            <ShieldAlert size={22} className="text-emerald-400" /> Container &amp; Dependency Security Radar
          </h1>
          <p className="text-sm text-[var(--muted-foreground)]">
            Audits exposed secrets, <code className="font-mono">.gitignore</code> hygiene, privileged/EOL containers, 0.0.0.0 DB bindings, and lockfile CVEs.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Button
            size="sm"
            variant={onlineCVE ? "primary" : "outline"}
            loading={isFetching && onlineCVE}
            onClick={() => {
              if (onlineCVE) {
                refetch();
              } else {
                setOnlineCVE(true);
              }
            }}
          >
            <Globe size={13} /> Deep CVE Scan (OSV.dev)
          </Button>
          <Button
            size="sm"
            variant="outline"
            loading={isFetching && !onlineCVE}
            onClick={() => {
              if (!onlineCVE) {
                refetch();
              } else {
                setOnlineCVE(false);
              }
            }}
          >
            <RefreshCw size={13} /> Local Audit
          </Button>
        </div>
      </div>

      {isError && (
        <div className="rounded-lg border border-red-500/30 bg-red-500/10 px-3 py-2 text-xs text-red-300 flex items-center justify-between gap-2">
          <span>Failed to run security scan: {(error as Error)?.message || "unknown error"}</span>
          <button type="button" onClick={() => refetch()} className="underline">Retry</button>
        </div>
      )}

      {data?.osv_warning && (
        <div className="rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-200 flex items-center gap-2">
          <AlertTriangle size={14} className="shrink-0" /> {data.osv_warning}
        </div>
      )}

      {summary && (
        <div className="grid grid-cols-2 sm:grid-cols-6 gap-3">
          <div className="col-span-2 rounded-xl border border-[var(--border)] bg-[var(--card)] p-4 flex items-center justify-between">
            <div>
              <div className="text-xs text-[var(--muted-foreground)] uppercase tracking-wide font-semibold">
                Security Score
              </div>
              <div className={cn("text-3xl font-bold font-mono mt-1", scoreColor)}>
                {score}
                <span className="text-sm text-[var(--muted-foreground)] font-normal"> / 100</span>
              </div>
              <div className="text-[11px] text-[var(--muted-foreground)] mt-1">
                {summary.projects_scanned} projects · {summary.containers_scanned} containers · {summary.packages_scanned} pkgs
              </div>
            </div>
            {score >= 85 ? (
              <ShieldCheck size={36} className="text-emerald-400/80" />
            ) : (
              <AlertOctagon size={36} className={score >= 60 ? "text-amber-400/80" : "text-red-400/80"} />
            )}
          </div>

          {(
            [
              ["Critical", summary.critical, "text-red-400", "critical"],
              ["High", summary.high, "text-orange-400", "high"],
              ["Medium", summary.medium, "text-amber-400", "medium"],
              ["Low", summary.low, "text-blue-400", "low"],
            ] as const
          ).map(([label, count, color, key]) => (
            <button
              key={key}
              type="button"
              onClick={() => setSevFilter((cur) => (cur === key ? "all" : key))}
              className={cn(
                "rounded-xl border bg-[var(--card)] p-4 text-left transition-colors",
                sevFilter === key ? "border-[var(--primary)] ring-1 ring-[var(--primary)]" : "border-[var(--border)] hover:bg-[var(--card-hover)]",
              )}
            >
              <div className="text-xs text-[var(--muted-foreground)]">{label}</div>
              <div className={cn("text-2xl font-bold font-mono mt-1", count > 0 ? color : "text-[var(--foreground)]")}>
                {count}
              </div>
            </button>
          ))}
        </div>
      )}

      <div className="flex flex-wrap items-center gap-2 text-xs">
        <span className="text-[var(--muted-foreground)]">Category:</span>
        {["all", "secrets", "git", "container", "runtime", "dependencies"].map((c) => (
          <button
            key={c}
            type="button"
            onClick={() => setCatFilter(c)}
            className={cn(
              "rounded-full border px-2.5 py-1 capitalize transition-colors",
              catFilter === c
                ? "border-[var(--primary)] bg-[var(--primary)]/15 text-[var(--foreground)] font-medium"
                : "border-[var(--border)] bg-[var(--card)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
            )}
          >
            {c}
          </button>
        ))}
        {sevFilter !== "all" && (
          <button
            type="button"
            onClick={() => setSevFilter("all")}
            className="ml-auto text-blue-400 hover:underline"
          >
            Clear severity filter ({sevFilter})
          </button>
        )}
      </div>

      {isLoading ? (
        <p className="text-sm text-[var(--muted-foreground)]">Scanning workspace projects and containers…</p>
      ) : findings.length === 0 ? (
        <div className="rounded-xl border border-emerald-500/30 bg-emerald-500/5 p-8 text-center space-y-2">
          <CheckCircle2 size={28} className="mx-auto text-emerald-400" />
          <div className="text-sm font-semibold text-[var(--foreground)]">No security findings match your filters</div>
          <p className="text-xs text-[var(--muted-foreground)]">
            {onlineCVE
              ? "Local hygiene checks and live OSV.dev CVE lookup came back clean."
              : "Run Deep CVE Scan (OSV.dev) to check lockfile packages against live vulnerability advisories."}
          </p>
        </div>
      ) : (
        <div className="space-y-2.5">
          {findings.map((f) => {
            const Icon = categoryIcon(f.category);
            return (
              <div
                key={f.id}
                className="rounded-xl border border-[var(--border)] bg-[var(--card)] p-4 space-y-2"
              >
                <div className="flex flex-wrap items-start justify-between gap-2">
                  <div className="flex flex-wrap items-center gap-2">
                    <span
                      className={cn(
                        "inline-flex items-center rounded-full border px-2 py-0.5 text-[10px] font-semibold uppercase tracking-wide",
                        sevBadge[f.severity],
                      )}
                    >
                      {f.severity}
                    </span>
                    <span className="inline-flex items-center gap-1 rounded border border-[var(--border)] bg-[var(--background)] px-2 py-0.5 text-[10px] font-mono text-[var(--muted-foreground)] capitalize">
                      <Icon size={11} /> {f.category}
                    </span>
                    {f.cve && (
                      <span className="rounded border border-red-500/30 bg-red-500/10 px-2 py-0.5 text-[10px] font-mono text-red-300">
                        {f.cve}
                      </span>
                    )}
                    <h3 className="text-sm font-semibold text-[var(--foreground)]">{f.title}</h3>
                  </div>

                  {f.project_id && (
                    <Link
                      to={`/projects/${encodeURIComponent(f.project_id)}`}
                      className="text-xs text-blue-400 hover:underline shrink-0"
                    >
                      {f.project_name || f.project_id} →
                    </Link>
                  )}
                </div>

                <div className="text-xs font-mono text-[var(--muted-foreground)]">{f.target}</div>
                <p className="text-xs text-[var(--foreground)]/90">{f.detail}</p>
                <div className="rounded-lg border border-[var(--border)] bg-[var(--background)]/60 px-3 py-2 text-xs text-emerald-300/90">
                  <strong>Fix:</strong> {f.remediation}
                </div>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}


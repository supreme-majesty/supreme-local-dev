import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import {
  Stethoscope,
  CheckCircle,
  XCircle,
  AlertTriangle,
  RefreshCw,
  Wrench,
  Terminal,
  Download,
  Loader2,
} from "lucide-react";
import {
  Card,
  CardHeader,
  CardTitle,
  CardDescription,
  CardContent,
} from "@/components/ui/Card";
import { Button } from "@/components/ui/Button";
import { useHealthChecks } from "@/hooks/use-daemon";
import { v2 } from "@/api/v2";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

function stamp(): string {
  return new Date().toLocaleTimeString(undefined, { hour12: false });
}

export default function Doctor() {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();
  const { data: healthChecks = [], refetch, isFetching } = useHealthChecks();
  const [logs, setLogs] = useState<string[]>([]);
  const [fixingAction, setFixingAction] = useState<string | null>(null);

  const appendLogs = (lines: string[]) => {
    setLogs((prev) => [...prev, ...lines.map((l) => `[${stamp()}] ${l}`)].slice(-200));
  };

  const handleRunDoctor = async () => {
    appendLogs(["[info] Running live system health checks…"]);
    const res = await refetch();
    const checks = res.data ?? [];
    if (checks.length === 0) {
      appendLogs(["[warn] No health checks returned."]);
      return;
    }
    appendLogs(
      checks.map((c) => {
        const tag = c.status === "pass" ? "[ok]" : c.status === "warn" ? "[warn]" : "[fail]";
        return `${tag} ${c.name}: ${c.message}`;
      }),
    );
  };

  const handleFix = async (action: string, label: string) => {
    setFixingAction(action);
    appendLogs([`[fix] Running auto-fix (${label})…`]);
    try {
      const res = await v2.doctorFix(action);
      if (res.steps?.length) {
        appendLogs(res.steps.map((s) => `[ok] ${s}`));
      }
      if (res.checks) {
        queryClient.setQueryData(["health"], res.checks);
      }
      await refetch();
      if (!res.ok) {
        const msg = res.error || "Auto-fix reported an error";
        appendLogs([`[fail] ${label}: ${msg}`]);
        toastError("Auto-fix failed", msg);
      } else {
        success("Auto-fix completed", label);
      }
    } catch (err) {
      const msg = (err as Error).message;
      appendLogs([`[fail] ${label}: ${msg}`]);
      toastError("Auto-fix failed", msg);
      await refetch();
    } finally {
      setFixingAction(null);
    }
  };

  const passCount = healthChecks.filter((c) => c.status === "pass").length;
  const failCount = healthChecks.filter((c) => c.status === "fail").length;
  const warnCount = healthChecks.filter((c) => c.status === "warn").length;
  const fixableCount = healthChecks.filter((c) => c.fixable && c.status !== "pass").length;

  const statusIcon = {
    pass: <CheckCircle size={18} className="text-green-400" />,
    fail: <XCircle size={18} className="text-red-400" />,
    warn: <AlertTriangle size={18} className="text-amber-400" />,
  };

  const statusBg = {
    pass: "bg-green-500/10 border-green-500/20",
    fail: "bg-red-500/10 border-red-500/20",
    warn: "bg-amber-500/10 border-amber-500/20",
  };

  return (
    <div className="space-y-6 animate-fade-in">
      {/* Page Header */}
      <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-4">
        <div>
          <h1 className="text-2xl font-bold gradient-text">Doctor</h1>
          <p className="text-[var(--muted-foreground)]">
            System health checks, one-click auto-fix, and redacted diagnostics export
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <a
            href={v2.doctorDiagnosticsUrl()}
            className="inline-flex items-center gap-2 h-9 px-3.5 rounded-lg border border-[var(--border)] bg-[var(--card)] text-sm font-medium text-[var(--foreground)] hover:bg-[var(--card-hover)] transition-colors"
            title="Download a secret-redacted JSON bundle for troubleshooting"
          >
            <Download size={15} />
            Export Diagnostics
          </a>
          {fixableCount > 0 && (
            <Button
              variant="secondary"
              disabled={fixingAction !== null}
              onClick={() => handleFix("all", "Fix All")}
            >
              {fixingAction === "all" ? <Loader2 size={15} className="animate-spin" /> : <Wrench size={15} />}
              Fix All ({fixableCount})
            </Button>
          )}
          <Button
            variant="primary"
            onClick={handleRunDoctor}
            loading={isFetching}
          >
            <RefreshCw size={16} />
            Run Diagnostics
          </Button>
        </div>
      </div>

      {/* Summary Cards */}
      <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
        <Card className="!p-4">
          <div className="flex items-center gap-3">
            <div className="p-2 rounded-lg bg-green-500/10">
              <CheckCircle size={24} className="text-green-400" />
            </div>
            <div>
              <p className="text-2xl font-bold text-[var(--foreground)]">
                {passCount}
              </p>
              <p className="text-sm text-[var(--muted-foreground)]">Passed</p>
            </div>
          </div>
        </Card>
        <Card className="!p-4">
          <div className="flex items-center gap-3">
            <div className="p-2 rounded-lg bg-amber-500/10">
              <AlertTriangle size={24} className="text-amber-400" />
            </div>
            <div>
              <p className="text-2xl font-bold text-[var(--foreground)]">
                {warnCount}
              </p>
              <p className="text-sm text-[var(--muted-foreground)]">Warnings</p>
            </div>
          </div>
        </Card>
        <Card className="!p-4">
          <div className="flex items-center gap-3">
            <div className="p-2 rounded-lg bg-red-500/10">
              <XCircle size={24} className="text-red-400" />
            </div>
            <div>
              <p className="text-2xl font-bold text-[var(--foreground)]">
                {failCount}
              </p>
              <p className="text-sm text-[var(--muted-foreground)]">Failed</p>
            </div>
          </div>
        </Card>
      </div>

      {/* Health Checks */}
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between">
            <div>
              <CardTitle>Health Checks</CardTitle>
              <CardDescription>Live checks against Docker, Router, DNS, TLS, and Auto-Wake</CardDescription>
            </div>
            <Stethoscope className="h-4 w-4 text-[var(--muted-foreground)]" />
          </div>
        </CardHeader>
        <CardContent>
          <div className="space-y-3">
            {healthChecks.map((check, index) => {
              const action = check.fix_action || "all";
              const isFixingThis = fixingAction === action || fixingAction === "all";
              return (
                <div
                  key={index}
                  className={cn(
                    "flex items-center justify-between gap-4 p-4 rounded-lg border",
                    statusBg[check.status],
                  )}
                >
                  <div className="flex items-center gap-3 min-w-0">
                    {statusIcon[check.status]}
                    <div className="min-w-0">
                      <p className="font-medium text-[var(--foreground)]">
                        {check.name}
                      </p>
                      <p className="text-sm text-[var(--muted-foreground)] break-words">
                        {check.message}
                      </p>
                    </div>
                  </div>
                  {check.fixable && check.status !== "pass" && (
                    <Button
                      variant="secondary"
                      size="sm"
                      disabled={fixingAction !== null}
                      onClick={() => handleFix(action, check.name)}
                    >
                      {isFixingThis ? <Loader2 size={14} className="animate-spin" /> : <Wrench size={14} />}
                      Fix
                    </Button>
                  )}
                </div>
              );
            })}
          </div>
        </CardContent>
      </Card>

      {/* Diagnostic Log */}
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between">
            <div>
              <CardTitle>Diagnostic Log</CardTitle>
              <CardDescription>
                Live output from health checks and auto-fix runs
              </CardDescription>
            </div>
            <Terminal className="h-4 w-4 text-[var(--muted-foreground)]" />
          </div>
        </CardHeader>
        <CardContent>
          <div className="bg-[var(--background)] border border-[var(--border)] rounded-lg p-4 font-mono text-xs space-y-1 max-h-64 overflow-y-auto">
            {logs.length === 0 ? (
              <p className="text-[var(--muted-foreground)]">
                Click &quot;Run Diagnostics&quot; or &quot;Fix&quot; to stream real check output here.
              </p>
            ) : (
              logs.map((line, i) => (
                <div
                  key={i}
                  className={cn(
                    line.includes("[fail]")
                      ? "text-red-400"
                      : line.includes("[warn]")
                        ? "text-amber-400"
                        : line.includes("[ok]")
                          ? "text-emerald-400"
                          : "text-[var(--muted-foreground)]",
                  )}
                >
                  {line}
                </div>
              ))
            )}
          </div>
        </CardContent>
      </Card>
    </div>
  );
}

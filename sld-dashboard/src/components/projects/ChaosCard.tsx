import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Flame, Loader2, ShieldOff, Zap } from "lucide-react";
import { v2, type ProjectView } from "@/api/v2";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

const PRESETS = [
  { label: "Slow 3G (+800ms)", delay: 800, jitter: 250, rate: 0, status: 503 },
  { label: "Flaky API (20% 503)", delay: 150, jitter: 100, rate: 20, status: 503 },
  { label: "Rate Limit (30% 429)", delay: 50, jitter: 50, rate: 30, status: 429 },
  { label: "Severe Outage (100% 500)", delay: 0, jitter: 0, rate: 100, status: 500 },
];

export function ChaosCard({ project }: { project: ProjectView }) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();

  const { data: rule } = useQuery({
    queryKey: ["v2", "chaos", project.id],
    queryFn: () => v2.projectChaos(project.id),
    refetchInterval: 15000,
  });

  const [delayMs, setDelayMs] = useState(500);
  const [jitterMs, setJitterMs] = useState(100);
  const [errorRate, setErrorRate] = useState(0);
  const [errorStatus, setErrorStatus] = useState(503);
  const [durationMin, setDurationMin] = useState(15);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (rule?.enabled) {
      setDelayMs(rule.delay_ms);
      setJitterMs(rule.jitter_ms);
      setErrorRate(rule.error_rate);
      setErrorStatus(rule.error_status || 503);
    }
  }, [rule?.enabled, rule?.delay_ms, rule?.jitter_ms, rule?.error_rate, rule?.error_status]);

  const apply = async (enabled: boolean) => {
    setSaving(true);
    try {
      const updated = await v2.setProjectChaos(project.id, {
        enabled,
        delay_ms: delayMs,
        jitter_ms: jitterMs,
        error_rate: errorRate,
        error_status: errorStatus,
        duration_minutes: durationMin,
      });
      queryClient.setQueryData(["v2", "chaos", project.id], updated);
      queryClient.invalidateQueries({ queryKey: ["v2", "chaos"] });
      if (enabled) {
        success("Chaos simulator enabled", `+${delayMs}ms delay, ${errorRate}% HTTP ${errorStatus} (auto-off in ${durationMin}m)`);
      } else {
        success("Chaos simulator disabled", "Traffic is routing directly again.");
      }
    } catch (e) {
      toastError("Could not update chaos settings", (e as Error).message);
    } finally {
      setSaving(false);
    }
  };

  const active = Boolean(rule?.enabled);
  const isRunning = project.status === "running" || project.status === "partial";

  return (
    <div
      className={cn(
        "rounded-xl border p-4 space-y-3",
        active ? "border-amber-500/50 bg-amber-500/5" : "border-[var(--border)] bg-[var(--card)]",
      )}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Flame size={16} className={active ? "text-amber-400" : "text-[var(--muted-foreground)]"} />
          <div>
            <h3 className="text-sm font-semibold text-[var(--foreground)] flex items-center gap-2">
              Fault &amp; Latency Simulator (Chaos Proxy)
              {active && (
                <span className="px-2 py-0.5 rounded-full text-[10px] font-bold uppercase bg-amber-500/20 text-amber-300">
                  Active
                </span>
              )}
            </h3>
            <p className="text-xs text-[var(--muted-foreground)]">
              Inject artificial network delay or random HTTP errors on this project&apos;s routed domains without changing app code
            </p>
          </div>
        </div>

        <div className="flex items-center gap-2">
          {active ? (
            <button
              type="button"
              disabled={saving}
              onClick={() => apply(false)}
              className="flex items-center gap-1.5 h-8 px-3 rounded-lg bg-red-500/15 text-red-400 border border-red-500/30 text-xs font-semibold hover:bg-red-500/25"
            >
              {saving ? <Loader2 size={13} className="animate-spin" /> : <ShieldOff size={13} />}
              Disable Chaos
            </button>
          ) : (
            <button
              type="button"
              disabled={saving || !isRunning}
              onClick={() => apply(true)}
              className="flex items-center gap-1.5 h-8 px-3 rounded-lg bg-amber-500 text-slate-950 text-xs font-semibold hover:opacity-90 disabled:opacity-50"
              title={isRunning ? "Enable fault/latency injection" : "Start this project first"}
            >
              {saving ? <Loader2 size={13} className="animate-spin" /> : <Zap size={13} />}
              Enable Chaos
            </button>
          )}
        </div>
      </div>

      {/* Presets */}
      <div className="flex flex-wrap items-center gap-1.5">
        {PRESETS.map((p) => (
          <button
            key={p.label}
            type="button"
            onClick={() => {
              setDelayMs(p.delay);
              setJitterMs(p.jitter);
              setErrorRate(p.rate);
              setErrorStatus(p.status);
            }}
            className="px-2.5 py-1 rounded-md border border-[var(--border)] bg-[var(--background)] text-[11px] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
          >
            {p.label}
          </button>
        ))}
      </div>

      {/* Controls */}
      <div className="grid grid-cols-2 md:grid-cols-5 gap-3 text-xs">
        <label className="space-y-1">
          <span className="text-[var(--muted-foreground)]">Delay (ms)</span>
          <input
            type="number"
            min={0}
            max={5000}
            step={50}
            value={delayMs}
            onChange={(e) => setDelayMs(Number(e.target.value))}
            className="w-full h-8 px-2.5 rounded-md bg-[var(--background)] border border-[var(--border)] font-mono"
          />
        </label>
        <label className="space-y-1">
          <span className="text-[var(--muted-foreground)]">Jitter (±ms)</span>
          <input
            type="number"
            min={0}
            max={2000}
            step={50}
            value={jitterMs}
            onChange={(e) => setJitterMs(Number(e.target.value))}
            className="w-full h-8 px-2.5 rounded-md bg-[var(--background)] border border-[var(--border)] font-mono"
          />
        </label>
        <label className="space-y-1">
          <span className="text-[var(--muted-foreground)]">Error Rate (%)</span>
          <input
            type="number"
            min={0}
            max={100}
            value={errorRate}
            onChange={(e) => setErrorRate(Number(e.target.value))}
            className="w-full h-8 px-2.5 rounded-md bg-[var(--background)] border border-[var(--border)] font-mono"
          />
        </label>
        <label className="space-y-1">
          <span className="text-[var(--muted-foreground)]">Error Status</span>
          <select
            value={errorStatus}
            onChange={(e) => setErrorStatus(Number(e.target.value))}
            className="w-full h-8 px-2 rounded-md bg-[var(--background)] border border-[var(--border)] font-mono"
          >
            <option value={503}>503 Unavailable</option>
            <option value={500}>500 Server Error</option>
            <option value={502}>502 Bad Gateway</option>
            <option value={429}>429 Rate Limited</option>
          </select>
        </label>
        <label className="space-y-1">
          <span className="text-[var(--muted-foreground)]">Auto-Expire</span>
          <select
            value={durationMin}
            onChange={(e) => setDurationMin(Number(e.target.value))}
            className="w-full h-8 px-2 rounded-md bg-[var(--background)] border border-[var(--border)] font-mono"
          >
            <option value={5}>5 minutes</option>
            <option value={15}>15 minutes</option>
            <option value={30}>30 minutes</option>
            <option value={60}>1 hour</option>
          </select>
        </label>
      </div>

      {active && rule?.expires_at && (
        <div className="flex items-center justify-between text-xs text-amber-300 pt-1">
          <span>
            Intercepting {rule.hosts?.join(", ")} · auto-disables at{" "}
            {new Date(rule.expires_at).toLocaleTimeString()}
          </span>
          <button
            type="button"
            disabled={saving}
            onClick={() => apply(true)}
            className="underline hover:text-amber-200"
          >
            Apply updated settings
          </button>
        </div>
      )}
    </div>
  );
}


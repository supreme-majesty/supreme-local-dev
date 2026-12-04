import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Zap } from "lucide-react";
import { v2, type AutomationSettings as Settings } from "@/api/v2";
import { useToast } from "@/hooks/useToast";

type ToggleKey = "auto_setup" | "restore_running" | "autostart_all" | "auto_wake";

const sleepChoices = [
  { value: 0, label: "Off" },
  { value: 15, label: "15 minutes" },
  { value: 30, label: "30 minutes" },
  { value: 60, label: "1 hour" },
  { value: 120, label: "2 hours" },
  { value: 240, label: "4 hours" },
];

const options: { key: ToggleKey; title: string; description: string; warn?: string }[] = [
  {
    key: "auto_setup",
    title: "Set up new projects automatically",
    description: "Projects found in the workspace get their .sld/config.yaml written right away. Nothing is started by this.",
  },
  {
    key: "restore_running",
    title: "Restart what was running",
    description: "After a reboot or when SLD restarts, the projects that were running are started again.",
  },
  {
    key: "autostart_all",
    title: "Start every project with SLD",
    description: "All set-up projects start whenever SLD starts, one after another.",
    warn: "Running many stacks at once needs a lot of memory.",
  },
  {
    key: "auto_wake",
    title: "Auto-wake stopped projects on HTTP request",
    description:
      "Installs low-priority Traefik fallback routes so opening a stopped or auto-slept project's URL starts its containers automatically and reloads once ready.",
  },
];

/** Global automation switches; per-project "Auto start" lives on the Projects page. */
export function AutomationSettings() {
  const queryClient = useQueryClient();
  const { error: toastError } = useToast();
  const { data } = useQuery({ queryKey: ["v2", "settings"], queryFn: v2.settings });

  const save = async (patch: Partial<Settings>) => {
    try {
      const updated = await v2.updateSettings(patch);
      queryClient.setQueryData(["v2", "settings"], updated);
      return true;
    } catch (e) {
      toastError("Could not save setting", (e as Error).message);
      return false;
    }
  };

  const toggle = async (key: ToggleKey, value: boolean) => {
    if ((await save({ [key]: value })) && key === "auto_setup" && value) {
      queryClient.invalidateQueries({ queryKey: ["v2", "projects"] });
    }
  };

  const sleepMinutes = data?.auto_sleep_minutes ?? 0;
  // Keep a custom value (set through the API) selectable.
  const choices = sleepChoices.some((c) => c.value === sleepMinutes)
    ? sleepChoices
    : [...sleepChoices, { value: sleepMinutes, label: `${sleepMinutes} minutes` }];

  return (
    <div className="rounded-lg border border-[var(--border)] bg-[var(--card)]">
      <div className="flex items-center gap-2 px-4 py-3 border-b border-[var(--border)]">
        <Zap size={16} className="text-blue-400" />
        <h2 className="text-sm font-semibold text-[var(--foreground)]">Automation</h2>
      </div>
      <div className="divide-y divide-[var(--border)]">
        {options.map((o) => (
          <label key={o.key} className="flex items-start justify-between gap-4 px-4 py-3 cursor-pointer">
            <span>
              <span className="block text-sm font-medium text-[var(--foreground)]">{o.title}</span>
              <span className="block text-xs text-[var(--muted-foreground)]">{o.description}</span>
              {o.warn && data?.[o.key] && <span className="block text-xs text-amber-400 mt-0.5">{o.warn}</span>}
            </span>
            <input
              type="checkbox"
              className="mt-1 h-4 w-4 accent-[var(--primary)]"
              checked={Boolean(data?.[o.key])}
              disabled={!data}
              onChange={(e) => toggle(o.key, e.target.checked)}
            />
          </label>
        ))}
        <div className="flex items-start justify-between gap-4 px-4 py-3">
          <label htmlFor="auto-sleep" className="cursor-pointer">
            <span className="block text-sm font-medium text-[var(--foreground)]">Auto-sleep idle projects</span>
            <span className="block text-xs text-[var(--muted-foreground)]">
              Stops a running project when none of its domains got a request through the router for this long, to
              free memory. Start it again from Projects. Mark projects that only run workers as{" "}
              <span className="text-[var(--foreground)]">Never sleep</span>.
            </span>
            {sleepMinutes > 0 && data && !data.traffic_watch && (
              <span className="block text-xs text-amber-400 mt-0.5">
                Router traffic is not being followed right now (X-Ray unavailable), so nothing will be put to sleep.
              </span>
            )}
          </label>
          <select
            id="auto-sleep"
            value={sleepMinutes}
            disabled={!data}
            onChange={(e) => save({ auto_sleep_minutes: Number(e.target.value) })}
            className="h-8 rounded-md border border-[var(--border)] bg-[var(--background)] px-2 text-sm text-[var(--foreground)]"
          >
            {choices.map((c) => (
              <option key={c.value} value={c.value}>
                {c.label}
              </option>
            ))}
          </select>
        </div>
        <p className="px-4 py-3 text-xs text-[var(--muted-foreground)]">
          To start only some projects with SLD, use <span className="text-[var(--foreground)]">Auto start</span> on the
          Projects page. Projects start one at a time; each appears there as a normal start with its output.
        </p>
      </div>
    </div>
  );
}

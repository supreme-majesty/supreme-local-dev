import { useEffect, useMemo, useRef, useState } from "react";
import { useNavigate } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Bell, AlertCircle, AlertTriangle, Info, CheckCheck, Trash2, ExternalLink } from "lucide-react";
import { v2, type AlertItem } from "@/api/v2";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

function timeAgo(iso: string): string {
  const diff = Math.max(0, Math.floor((Date.now() - new Date(iso).getTime()) / 1000));
  if (diff < 60) return `${diff}s ago`;
  if (diff < 3600) return `${Math.floor(diff / 60)}m ago`;
  if (diff < 86400) return `${Math.floor(diff / 3600)}h ago`;
  return `${Math.floor(diff / 86400)}d ago`;
}

function severityIcon(severity: AlertItem["severity"]) {
  switch (severity) {
    case "error":
      return <AlertCircle size={15} className="text-red-400 shrink-0 mt-0.5" />;
    case "warning":
      return <AlertTriangle size={15} className="text-amber-400 shrink-0 mt-0.5" />;
    default:
      return <Info size={15} className="text-blue-400 shrink-0 mt-0.5" />;
  }
}

export function AlertCenter() {
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { error: toastError } = useToast();
  const [open, setOpen] = useState(false);
  const [browserNotify, setBrowserNotify] = useState(
    () =>
      typeof window !== "undefined" &&
      localStorage.getItem("sld_browser_alerts") === "1" &&
      (typeof Notification === "undefined" || Notification.permission === "granted"),
  );
  const lastSeenIdRef = useRef<string | null>(null);
  const rootRef = useRef<HTMLDivElement>(null);

  const { data } = useQuery({
    queryKey: ["v2", "alerts"],
    queryFn: v2.alerts,
    refetchInterval: 10000,
  });

  const alerts = useMemo(() => data?.alerts ?? [], [data?.alerts]);
  const unread = data?.unread ?? 0;

  // Fire optional native Browser Notification when a new error/warning arrives.
  useEffect(() => {
    if (alerts.length === 0) return;
    const newest = alerts[0];
    if (lastSeenIdRef.current === null) {
      lastSeenIdRef.current = newest.id;
      return;
    }
    if (newest.id !== lastSeenIdRef.current) {
      lastSeenIdRef.current = newest.id;
      if (
        browserNotify &&
        !newest.read &&
        (newest.severity === "error" || newest.severity === "warning") &&
        typeof Notification !== "undefined" &&
        Notification.permission === "granted"
      ) {
        new Notification(`SLD: ${newest.title}`, { body: newest.message });
      }
    }
  }, [alerts, browserNotify]);

  // Close popover on outside click or Escape.
  useEffect(() => {
    if (!open) return;
    const onDocClick = (e: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setOpen(false);
    };
    document.addEventListener("mousedown", onDocClick);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDocClick);
      document.removeEventListener("keydown", onKey);
    };
  }, [open]);

  const toggleBrowserNotify = async () => {
    if (!browserNotify) {
      if (typeof Notification === "undefined") return;
      if (Notification.permission === "denied") {
        toastError("Browser notifications blocked", "Enable notifications for this site in your browser settings.");
        return;
      }
      if (Notification.permission === "default") {
        const perm = await Notification.requestPermission();
        if (perm !== "granted") return;
      }
      localStorage.setItem("sld_browser_alerts", "1");
      setBrowserNotify(true);
    } else {
      localStorage.removeItem("sld_browser_alerts");
      setBrowserNotify(false);
    }
  };

  const handleMarkAllRead = async () => {
    try {
      const res = await v2.markAlertsRead();
      queryClient.setQueryData(["v2", "alerts"], res);
    } catch {
      /* ignore transient error */
    }
  };

  const handleClear = async () => {
    try {
      const res = await v2.clearAlerts();
      queryClient.setQueryData(["v2", "alerts"], res);
    } catch {
      /* ignore transient error */
    }
  };

  const handleItemClick = async (item: AlertItem) => {
    if (!item.read) {
      try {
        const res = await v2.markAlertsRead(item.id);
        queryClient.setQueryData(["v2", "alerts"], res);
      } catch {
        /* ignore transient error */
      }
    }
    if (item.link) {
      setOpen(false);
      navigate(item.link);
    }
  };

  return (
    <div ref={rootRef} className="relative">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        className={cn(
          "p-2 rounded-lg relative",
          "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
          "hover:bg-[var(--card-hover)] transition-all duration-200",
          open && "bg-[var(--card-hover)] text-[var(--foreground)]",
        )}
        title="Activity & Health Alerts"
        aria-label="Activity & Health Alerts"
      >
        <Bell size={20} />
        {unread > 0 && (
          <span className="absolute -top-0.5 -right-0.5 min-w-[18px] h-[18px] px-1 rounded-full bg-red-500 text-white text-[10px] font-bold flex items-center justify-center leading-none">
            {unread > 99 ? "99+" : unread}
          </span>
        )}
      </button>

      {open && (
        <div className="absolute right-0 mt-2 w-96 max-w-[92vw] rounded-xl border border-[var(--border)] bg-[var(--card)] shadow-2xl overflow-hidden z-50">
          <div className="flex items-center justify-between px-3.5 py-2.5 border-b border-[var(--border)] bg-[var(--background)]/50">
            <div className="flex items-center gap-2">
              <span className="text-xs font-semibold text-[var(--foreground)]">Activity &amp; Alerts</span>
              {unread > 0 && (
                <span className="px-1.5 py-0.5 rounded-full bg-red-500/15 text-red-400 text-[10px] font-semibold">
                  {unread} new
                </span>
              )}
            </div>
            <div className="flex items-center gap-1">
              {typeof Notification !== "undefined" && (
                <button
                  type="button"
                  onClick={toggleBrowserNotify}
                  className={cn(
                    "px-2 py-1 rounded text-[11px] border transition-colors",
                    browserNotify
                      ? "bg-emerald-500/15 text-emerald-400 border-emerald-500/30"
                      : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                  )}
                  title="Toggle desktop browser notifications for warnings & errors"
                >
                  {browserNotify ? "Desktop On" : "Desktop Off"}
                </button>
              )}
              {unread > 0 && (
                <button
                  type="button"
                  onClick={handleMarkAllRead}
                  className="p-1.5 rounded text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--muted)]"
                  title="Mark all read"
                >
                  <CheckCheck size={14} />
                </button>
              )}
              {alerts.length > 0 && (
                <button
                  type="button"
                  onClick={handleClear}
                  className="p-1.5 rounded text-[var(--muted-foreground)] hover:text-red-400 hover:bg-red-500/10"
                  title="Clear all"
                >
                  <Trash2 size={14} />
                </button>
              )}
            </div>
          </div>

          <div className="max-h-96 overflow-y-auto divide-y divide-[var(--border)]/50">
            {alerts.length === 0 ? (
              <div className="px-4 py-8 text-center text-xs text-[var(--muted-foreground)]">
                All quiet — container crashes, port conflicts, scheduled job errors, and auto-sleep/wake events appear
                here.
              </div>
            ) : (
              alerts.map((item) => (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => handleItemClick(item)}
                  className={cn(
                    "w-full text-left flex items-start gap-2.5 px-3.5 py-2.5 transition-colors hover:bg-[var(--muted)]/50",
                    !item.read && "bg-[var(--primary)]/5",
                  )}
                >
                  {severityIcon(item.severity)}
                  <div className="flex-1 min-w-0">
                    <div className="flex items-center justify-between gap-2">
                      <span className={cn("text-xs font-medium truncate", !item.read ? "text-[var(--foreground)]" : "text-[var(--muted-foreground)]")}>
                        {item.title}
                      </span>
                      <span className="text-[10px] text-[var(--muted-foreground)] shrink-0">
                        {timeAgo(item.time)}
                      </span>
                    </div>
                    {item.message && (
                      <p className="text-[11px] text-[var(--muted-foreground)] mt-0.5 line-clamp-2">{item.message}</p>
                    )}
                    {item.link && (
                      <span className="inline-flex items-center gap-1 text-[10px] text-[var(--primary)] mt-1">
                        Inspect <ExternalLink size={10} />
                      </span>
                    )}
                  </div>
                </button>
              ))
            )}
          </div>
        </div>
      )}
    </div>
  );
}


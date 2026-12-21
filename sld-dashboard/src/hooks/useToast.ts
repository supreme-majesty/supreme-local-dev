import { useCallback } from "react";
import { useAppStore } from "@/stores/useAppStore";

type ToastType = "success" | "error" | "info" | "warning";

interface ToastOptions {
  title: string;
  description?: string;
  variant?: "default" | "destructive" | "success";
}

export function useToast() {
  const toasts = useAppStore((s) => s.toasts);
  const addToast = useAppStore((s) => s.addToast);
  const removeToast = useAppStore((s) => s.removeToast);

  const toast = useCallback(
    (args: ToastOptions | ToastType, title?: string, description?: string) => {
      if (typeof args === "string") {
        addToast({ type: args, title: title!, description });
      } else {
        let type: ToastType = "info";
        if (args.variant === "destructive") type = "error";
        if (args.variant === "success") type = "success";

        addToast({ type, title: args.title, description: args.description });
      }
    },
    [addToast],
  );

  const success = useCallback(
    (title: string, description?: string) => toast("success", title, description),
    [toast],
  );
  const error = useCallback(
    (title: string, description?: string) => toast("error", title, description),
    [toast],
  );
  const info = useCallback(
    (title: string, description?: string) => toast("info", title, description),
    [toast],
  );
  const warning = useCallback(
    (title: string, description?: string) => toast("warning", title, description),
    [toast],
  );

  return {
    toasts,
    toast,
    success,
    error,
    info,
    warning,
    dismiss: removeToast,
  };
}

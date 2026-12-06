import { lazy, Suspense } from "react";
import { BrowserRouter, Routes, Route, Navigate } from "react-router-dom";
import { AppShell } from "@/components/layout/AppShell";
import { ErrorBoundary } from "@/components/common/ErrorBoundary";
import { AuthGate } from "@/components/auth/AuthGate";
import { QueryClientProvider } from "@tanstack/react-query";
import { queryClient } from "@/lib/react-query";
import { HealerNotification } from "@/components/dashboard/HealerNotification";

const Dashboard = lazy(() => import("@/pages/Dashboard"));
const ProjectsV2 = lazy(() => import("@/pages/ProjectsV2"));
const ProjectDetail = lazy(() => import("@/pages/ProjectDetail"));
const Domains = lazy(() => import("@/pages/Domains"));
const Database = lazy(() => import("@/pages/Database"));
const RedisBrowser = lazy(() => import("@/pages/RedisBrowser"));
const StorageBrowser = lazy(() => import("@/pages/StorageBrowser"));
const Plugins = lazy(() => import("@/pages/Plugins"));
const Settings = lazy(() => import("@/pages/Settings"));
const Doctor = lazy(() => import("@/pages/Doctor"));
const XRay = lazy(() => import("@/pages/XRay"));
const Share = lazy(() => import("@/pages/Share"));
const Mail = lazy(() => import("@/pages/Mail"));
const Logs = lazy(() => import("@/pages/Logs"));
const SystemStatus = lazy(() => import("@/pages/SystemStatus"));
const Topology = lazy(() => import("@/pages/Topology"));
const SecurityRadar = lazy(() => import("@/pages/SecurityRadar"));
const Setup = lazy(() => import("@/pages/Setup"));

function RouteFallback() {
  return (
    <div className="flex items-center justify-center h-64">
      <div className="animate-spin rounded-full h-8 w-8 border-b-2 border-[var(--primary)]" />
    </div>
  );
}

function App() {
  return (
    <QueryClientProvider client={queryClient}>
      <ErrorBoundary>
        <AuthGate>
          <HealerNotification />
          <BrowserRouter>
            <Suspense fallback={<RouteFallback />}>
              <Routes>
                <Route element={<AppShell />}>
                  <Route path="/" element={<Dashboard />} />
                  <Route path="/projects" element={<ProjectsV2 />} />
                  <Route path="/projects/:id" element={<ProjectDetail />} />
                  <Route path="/sites" element={<Navigate to="/projects" replace />} />
                  <Route path="/domains" element={<Domains />} />
                  <Route path="/database" element={<Database />} />
                  <Route path="/redis" element={<RedisBrowser />} />
                  <Route path="/storage" element={<StorageBrowser />} />
                  <Route path="/plugins" element={<Plugins />} />
                  <Route path="/xray" element={<XRay />} />
                  <Route path="/topology" element={<Topology />} />
                  <Route path="/security" element={<SecurityRadar />} />
                  <Route path="/share" element={<Share />} />
                  <Route path="/mail" element={<Mail />} />
                  <Route path="/logs" element={<Logs />} />
                  <Route path="/system" element={<SystemStatus />} />
                  <Route path="/settings" element={<Settings />} />
                  <Route path="/doctor" element={<Doctor />} />
                  <Route path="/setup" element={<Setup />} />

                  {/* Fallback */}
                  <Route path="*" element={<Navigate to="/" replace />} />
                </Route>
              </Routes>
            </Suspense>
          </BrowserRouter>
        </AuthGate>
      </ErrorBoundary>
    </QueryClientProvider>
  );
}

export default App;

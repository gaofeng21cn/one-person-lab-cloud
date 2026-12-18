import { Suspense, lazy } from "react";
import { useConsoleController } from "./app/use-console-controller.ts";
import type { PublicConsoleRoute } from "./app/console-router.ts";
import { ConfirmDialogHost } from "./components/ui/index.ts";
import { ForbiddenPage, LoginPage, LogoutRecovery, NotFoundPage, PublicHome, SessionRecovery } from "./pages/PublicPages.tsx";

const ConsoleShell = lazy(() => import("./layout/ConsoleShell.tsx").then((m) => ({ default: m.ConsoleShell })));
const AdminPages = lazy(() => import("./pages/AdminPages.tsx").then((m) => ({ default: m.AdminPages })));
const CustomerPages = lazy(() => import("./pages/CustomerPages.tsx").then((m) => ({ default: m.CustomerPages })));

function ConsoleLoadingFallback() {
  return (
    <main className="message-page" aria-busy="true">
      <section className="status-card">
        <span className="status-card__icon" aria-hidden="true">
          <span className="spinner" />
        </span>
        <p>正在加载控制台…</p>
      </section>
    </main>
  );
}

function assertNever(value: never): never {
  throw new Error(`Unhandled Console route: ${JSON.stringify(value)}`);
}

function PublicPage({ controller, route }: { controller: ReturnType<typeof useConsoleController>; route: PublicConsoleRoute }) {
  switch (route.kind) {
    case "public.home":
      return <PublicHome controller={controller} />;
    case "public.login":
      return <LoginPage controller={controller} />;
    case "public.forbidden":
      return <ForbiddenPage controller={controller} />;
    default:
      return assertNever(route);
  }
}

export default function App() {
  const controller = useConsoleController();

  const renderSurface = () => {
    if (controller.authStatus === "logout_pending" || controller.authStatus === "logout_unconfirmed") {
      return <LogoutRecovery controller={controller} />;
    }
    if (!controller.route) return <NotFoundPage controller={controller} />;
    if (controller.route.surface === "public") return <PublicPage controller={controller} route={controller.route} />;
    if (controller.authStatus !== "ready" || !controller.session) return <SessionRecovery controller={controller} />;

    switch (controller.route.surface) {
      case "customer":
        return (
          <Suspense fallback={<ConsoleLoadingFallback />}>
            <ConsoleShell controller={controller}>
              <CustomerPages controller={controller} route={controller.route} />
            </ConsoleShell>
          </Suspense>
        );
      case "admin":
        return (
          <Suspense fallback={<ConsoleLoadingFallback />}>
            <ConsoleShell controller={controller}>
              <AdminPages controller={controller} route={controller.route} />
            </ConsoleShell>
          </Suspense>
        );
      default:
        return assertNever(controller.route);
    }
  };

  return (
    <>
      {renderSurface()}
      <ConfirmDialogHost />
    </>
  );
}

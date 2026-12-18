import { useEffect, useState, type ComponentType } from "react";
import { useConsoleController } from "./app/use-console-controller.ts";
import type { PublicConsoleRoute } from "./app/console-router.ts";
import { ConfirmDialogHost } from "./components/ui/index.ts";
import { ForbiddenPage, LoginPage, LogoutRecovery, NotFoundPage, PublicHome, SessionRecovery } from "./pages/PublicPages.tsx";

type ConsoleShellProps = Parameters<typeof import("./layout/ConsoleShell.tsx")["ConsoleShell"]>[0];
type AdminPagesProps = Parameters<typeof import("./pages/AdminPages.tsx")["AdminPages"]>[0];
type CustomerPagesProps = Parameters<typeof import("./pages/CustomerPages.tsx")["CustomerPages"]>[0];

interface LazyModule<P> {
  load: () => Promise<ComponentType<P>>;
  component?: ComponentType<P>;
  pending?: Promise<ComponentType<P>>;
}

function createLazyModule<P>(load: () => Promise<ComponentType<P>>): LazyModule<P> {
  return { load };
}

function startLazyLoad<P>(mod: LazyModule<P>): Promise<ComponentType<P>> {
  if (mod.component) return Promise.resolve(mod.component);
  if (!mod.pending) {
    mod.pending = mod.load().then(
      (component) => {
        mod.component = component;
        mod.pending = undefined;
        return component;
      },
      (error) => {
        mod.pending = undefined;
        throw error;
      }
    );
  }
  return mod.pending;
}

const lazyConsoleShell = createLazyModule<ConsoleShellProps>(() => import("./layout/ConsoleShell.tsx").then((m) => m.ConsoleShell));
const lazyAdminPages = createLazyModule<AdminPagesProps>(() => import("./pages/AdminPages.tsx").then((m) => m.AdminPages));
const lazyCustomerPages = createLazyModule<CustomerPagesProps>(() => import("./pages/CustomerPages.tsx").then((m) => m.CustomerPages));

function LazyConsoleSurface<PageProps extends object>({
  controller,
  pageMod,
  pageProps
}: {
  controller: ReturnType<typeof useConsoleController>;
  pageMod: LazyModule<PageProps>;
  pageProps: PageProps;
}) {
  const [, setLoadTick] = useState(0);
  const [loadError, setLoadError] = useState<unknown>(null);
  const Shell = lazyConsoleShell.component;
  const Page = pageMod.component;
  const ready = Boolean(Shell && Page);

  useEffect(() => {
    if (ready) return;
    let active = true;
    Promise.all([startLazyLoad(lazyConsoleShell), startLazyLoad(pageMod)]).then(
      () => {
        if (active) setLoadTick((tick) => tick + 1);
      },
      (error) => {
        if (active) setLoadError(error);
      }
    );
    return () => {
      active = false;
    };
  }, [ready, pageMod]);

  if (loadError) throw loadError;
  if (!Shell || !Page) return <ConsoleLoadingFallback />;
  return (
    <Shell controller={controller}>
      <Page {...pageProps} />
    </Shell>
  );
}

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
  const surface = controller.route?.surface;

  useEffect(() => {
    if (surface === "customer") {
      void Promise.all([startLazyLoad(lazyConsoleShell), startLazyLoad(lazyCustomerPages)]).catch(() => {});
    } else if (surface === "admin") {
      void Promise.all([startLazyLoad(lazyConsoleShell), startLazyLoad(lazyAdminPages)]).catch(() => {});
    }
  }, [surface]);

  const renderSurface = () => {
    if (controller.authStatus === "logout_pending" || controller.authStatus === "logout_unconfirmed") {
      return <LogoutRecovery controller={controller} />;
    }
    if (!controller.route) return <NotFoundPage controller={controller} />;
    if (controller.route.surface === "public") return <PublicPage controller={controller} route={controller.route} />;
    if (controller.authStatus !== "ready" || !controller.session) return <SessionRecovery controller={controller} />;

    switch (controller.route.surface) {
      case "customer":
        return <LazyConsoleSurface controller={controller} pageMod={lazyCustomerPages} pageProps={{ controller, route: controller.route }} />;
      case "admin":
        return <LazyConsoleSurface controller={controller} pageMod={lazyAdminPages} pageProps={{ controller, route: controller.route }} />;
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

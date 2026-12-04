import { chromium, type Browser, type BrowserContextOptions, type LaunchOptions } from "playwright";

/*
 * 浏览器启动的唯一入口。
 *
 * 统一使用本机已安装的 Google Chrome（channel: "chrome"），不再依赖
 * Playwright 捆绑下载的 Chromium。捆绑副本会在每次启动时把自己注册进
 * macOS LaunchServices，导致 Finder「打开方式」菜单里堆积大量
 * “Google Chrome for Testing” 条目，并额外占用约 550 MB 磁盘。
 *
 * 需要切换浏览器时只改这里，不要在各个测试里直接调用 chromium.launch()。
 */
async function launchSandboxBrowser(options: LaunchOptions = {}): Promise<Browser> {
  const launchOne = () => chromium.launch({
    ...options,
    args: ["--single-process", "--no-zygote", "--disable-gpu", ...(options.args ?? [])]
  });
  const children = new Set<Browser>();
  const primary = await launchOne();
  children.add(primary);
  let usedPrimary = false;

  const takeChild = async () => {
    if (!usedPrimary && primary.isConnected()) {
      usedPrimary = true;
      return primary;
    }
    const child = await launchOne();
    children.add(child);
    return child;
  };

  return new Proxy(primary, {
    get(target, prop, receiver) {
      if (prop === "newContext") {
        return async (ctxOptions?: BrowserContextOptions) => {
          const child = await takeChild();
          const ctx = await child.newContext(ctxOptions);
          const origClose = ctx.close.bind(ctx);
          ctx.close = async (reason) => {
            try {
              await origClose(reason);
            } finally {
              children.delete(child);
              await child.close().catch(() => {});
            }
          };
          return ctx;
        };
      }
      if (prop === "newPage") {
        return async (ctxOptions?: BrowserContextOptions) => {
          const child = await takeChild();
          const page = await child.newPage(ctxOptions);
          const origClose = page.close.bind(page);
          page.close = async (closeOpts) => {
            try {
              await origClose(closeOpts);
            } finally {
              children.delete(child);
              await child.close().catch(() => {});
            }
          };
          return page;
        };
      }
      if (prop === "close") {
        return async () => {
          const all = [...children];
          children.clear();
          await Promise.allSettled(all.map((b) => b.close()));
        };
      }
      const value = Reflect.get(target, prop, receiver);
      return typeof value === "function" ? value.bind(target) : value;
    }
  });
}

export function launchBrowser(options: LaunchOptions = {}): Promise<Browser> {
  if (process.env.OPL_SANDBOX_BROWSER === "1") {
    return launchSandboxBrowser(options);
  }
  return chromium.launch({ channel: "chrome", ...options });
}

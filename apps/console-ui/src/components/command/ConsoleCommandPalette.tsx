import {
  Activity,
  Bot,
  Building2,
  CircleDollarSign,
  CornerDownLeft,
  Database,
  HardDrive,
  LayoutDashboard,
  Megaphone,
  Moon,
  ReceiptText,
  RefreshCw,
  Search,
  Server,
  ShieldCheck,
  Sun,
  UserRound,
  UsersRound,
  X
} from "lucide-react";
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentType,
  type KeyboardEvent as ReactKeyboardEvent
} from "react";

import type { ConsoleNavigationItem } from "../../console-model.ts";
import type { ConsoleController } from "../../app/use-console-controller.ts";

const iconMap: Record<string, ComponentType<{ size?: number; "aria-hidden"?: boolean }>> = {
  Activity,
  Bot,
  Building2,
  CircleDollarSign,
  Database,
  HardDrive,
  LayoutDashboard,
  Megaphone,
  ReceiptText,
  Server,
  ShieldCheck,
  UserRound,
  UsersRound
};

interface CommandEntry {
  id: string;
  group: string;
  label: string;
  hint: string;
  keywords: string;
  icon: ComponentType<{ size?: number; "aria-hidden"?: boolean }>;
  run: () => void;
}

export interface ConsoleCommandPaletteProps {
  open: boolean;
  onClose: () => void;
  controller: ConsoleController;
  customerItems: ConsoleNavigationItem[];
  adminItems: ConsoleNavigationItem[];
  isOperator: boolean;
  onOpenAccount: () => void;
}

function toggleExplicitOplTheme(): void {
  if (typeof document === "undefined") return;
  const current = document.documentElement.getAttribute("data-theme") === "dark" ? "dark" : "light";
  const next = current === "dark" ? "light" : "dark";
  document.documentElement.setAttribute("data-theme", next);
  try {
    window.localStorage.setItem("opl-theme", next);
  } catch {
    /* ignore storage limits */
  }
  window.dispatchEvent(new CustomEvent("opl-theme-change", { detail: { theme: next } }));
}

export function ConsoleCommandPalette({
  open,
  onClose,
  controller,
  customerItems,
  adminItems,
  isOperator,
  onOpenAccount
}: ConsoleCommandPaletteProps) {
  const dialogRef = useRef<HTMLDialogElement | null>(null);
  const inputRef = useRef<HTMLInputElement | null>(null);
  const [query, setQuery] = useState("");
  const [activeIndex, setActiveIndex] = useState(0);

  const entries = useMemo<CommandEntry[]>(() => {
    const list: CommandEntry[] = [];
    for (const item of customerItems) {
      const Icon = iconMap[item.icon] || LayoutDashboard;
      list.push({
        id: `nav:${item.id}`,
        group: "控制台导航",
        label: item.label,
        hint: item.path,
        keywords: `${item.label} ${item.path} ${item.id}`,
        icon: Icon,
        run: () => controller.navigate(item.path)
      });
    }
    if (isOperator) {
      for (const item of adminItems) {
        const Icon = iconMap[item.icon] || ShieldCheck;
        list.push({
          id: `admin:${item.id}`,
          group: "平台管理",
          label: item.label,
          hint: item.path,
          keywords: `${item.label} ${item.path} ${item.id} 管理 admin`,
          icon: Icon,
          run: () => controller.navigate(item.path)
        });
      }
    }
    const isDark = typeof document !== "undefined" && document.documentElement.getAttribute("data-theme") === "dark";
    list.push(
      {
        id: "action:refresh",
        group: "快捷操作",
        label: "刷新当前页面数据",
        hint: "重新同步状态",
        keywords: "刷新 refresh reload 同步",
        icon: RefreshCw,
        run: () => { void controller.refreshCurrentPage(); }
      },
      {
        id: "action:account",
        group: "快捷操作",
        label: "打开账号信息与通行密钥",
        hint: "通知邮箱 · Passkey",
        keywords: "账号 邮箱 通行密钥 passkey account",
        icon: UserRound,
        run: () => onOpenAccount()
      },
      {
        id: "action:theme",
        group: "快捷操作",
        label: isDark ? "切换为浅色外观" : "切换为深色外观",
        hint: "跨站点同步",
        keywords: "主题 深色 浅色 外观 dark light theme",
        icon: isDark ? Sun : Moon,
        run: () => toggleExplicitOplTheme()
      }
    );
    return list;
  }, [customerItems, adminItems, isOperator, controller, onOpenAccount, open]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return entries;
    return entries.filter((entry) =>
      entry.label.toLowerCase().includes(q) || entry.keywords.toLowerCase().includes(q)
    );
  }, [entries, query]);

  useEffect(() => {
    setActiveIndex(0);
  }, [query, open]);

  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) return;
    if (open) {
      setQuery("");
      setActiveIndex(0);
      if (!dialog.open) dialog.showModal();
      requestAnimationFrame(() => inputRef.current?.focus());
    } else if (dialog.open) {
      dialog.close();
    }
  }, [open]);

  const executeEntry = useCallback((entry: CommandEntry | undefined) => {
    if (!entry) return;
    onClose();
    entry.run();
  }, [onClose]);

  const handleKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    if (event.key === "ArrowDown") {
      event.preventDefault();
      setActiveIndex((idx) => (filtered.length ? (idx + 1) % filtered.length : 0));
    } else if (event.key === "ArrowUp") {
      event.preventDefault();
      setActiveIndex((idx) => (filtered.length ? (idx - 1 + filtered.length) % filtered.length : 0));
    } else if (event.key === "Enter" && filtered.length > 0) {
      event.preventDefault();
      executeEntry(filtered[activeIndex] ?? filtered[0]);
    }
  };

  const groups = useMemo(() => {
    const bucket = new Map<string, Array<{ entry: CommandEntry; flatIndex: number }>>();
    filtered.forEach((entry, flatIndex) => {
      const arr = bucket.get(entry.group) ?? [];
      arr.push({ entry, flatIndex });
      bucket.set(entry.group, arr);
    });
    return Array.from(bucket.entries());
  }, [filtered]);

  return (
    <dialog
      aria-label="控制台快速命令面板"
      className="opl-cmdk-dialog"
      onCancel={(event) => {
        event.preventDefault();
        onClose();
      }}
      onClick={(event) => {
        if (event.target === dialogRef.current) onClose();
      }}
      onClose={onClose}
      ref={dialogRef}
    >
      <div className="opl-cmdk-surface" onKeyDown={handleKeyDown}>
        <div className="opl-cmdk-search">
          <Search aria-hidden size={17} />
          <input
            aria-label="搜索页面或操作"
            autoComplete="off"
            onChange={(event) => setQuery(event.target.value)}
            placeholder="跳转到页面或执行快捷操作…"
            ref={inputRef}
            spellCheck={false}
            type="search"
            value={query}
          />
          <button
            aria-label="关闭命令面板"
            className="opl-cmdk-close"
            onClick={onClose}
            type="button"
          >
            <X aria-hidden size={16} />
          </button>
        </div>

        <div className="opl-cmdk-list" role="listbox" aria-label="匹配结果">
          {groups.length === 0 ? (
            <div className="opl-cmdk-empty">未找到匹配的页面或操作</div>
          ) : (
            groups.map(([groupName, items]) => (
              <div className="opl-cmdk-group" key={groupName}>
                <div className="opl-cmdk-group-title">{groupName}</div>
                {items.map(({ entry, flatIndex }) => {
                  const Icon = entry.icon;
                  const selected = flatIndex === activeIndex;
                  return (
                    <button
                      aria-selected={selected}
                      className={selected ? "opl-cmdk-item is-active" : "opl-cmdk-item"}
                      key={entry.id}
                      onClick={() => executeEntry(entry)}
                      onMouseEnter={() => setActiveIndex(flatIndex)}
                      role="option"
                      type="button"
                    >
                      <span className="opl-cmdk-item-main">
                        <Icon aria-hidden size={16} />
                        <span>{entry.label}</span>
                      </span>
                      <span className="opl-cmdk-item-hint">
                        <span>{entry.hint}</span>
                        {selected ? <CornerDownLeft aria-hidden size={14} /> : null}
                      </span>
                    </button>
                  );
                })}
              </div>
            ))
          )}
        </div>
      </div>
    </dialog>
  );
}

import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  FileSpreadsheet,
  LayoutDashboard,
  Moon,
  PanelLeft,
  Plus,
  RefreshCw,
  Settings as SettingsIcon,
  Sun,
  Timer,
} from 'lucide-react';
import { api } from './api';
import { ActivitySettingsPage } from './components/ActivitySettingsPage';
import { BatchDraftsPage } from './components/BatchDraftsPage';
import { DeviceDetailModal } from './components/DeviceDetailDrawer';
import { DeviceEditModal } from './components/DeviceEditModal';
import { IdleRankingPage } from './components/IdleRankingPage';
import { OverviewPage } from './components/OverviewPage';
import { UpdateModal } from './components/UpdateModal';
import { ModalDialog } from './components/ui';
import type { BootstrapPayload, DeviceInput, DeviceStatus, DeviceView, HealthStatus, UpdateStatus } from './types';
import { cn, formatPollingSummary, formatProxyRoute, formatRelativeTime } from './utils';

type Page = 'overview' | 'idle' | 'batch' | 'settings';

function readPageFromHash(): Page {
  const hash = window.location.hash.replace(/^#\/?/, '').toLowerCase();
  if (hash === 'idle') return 'idle';
  if (hash === 'batch') return 'batch';
  if (hash === 'settings' || hash === 'activity') return 'settings';
  return 'overview';
}

export function App() {
  const [page, setPage] = useState<Page>(readPageFromHash);
  const [collapsed, setCollapsed] = useState(false);
  const [data, setData] = useState<BootstrapPayload | null>(null);
  const [loading, setLoading] = useState(true);
  const [sseConnected, setSseConnected] = useState(false);
  const [selectedDeviceID, setSelectedDeviceID] = useState<string | null>(null);
  const [editingDevice, setEditingDevice] = useState<DeviceView | null>(null);
  const [toast, setToast] = useState<{ msg: string; isError?: boolean } | null>(null);
  const [idleRefreshTick, setIdleRefreshTick] = useState(0);
  const [updateModalOpen, setUpdateModalOpen] = useState(false);
  const [checkingUpdate, setCheckingUpdate] = useState(false);
  const [applyingUpdate, setApplyingUpdate] = useState(false);
  const [reconnectingAfterUpdate, setReconnectingAfterUpdate] = useState(false);
  const [refreshProgress, setRefreshProgress] = useState<{ completed: number; total: number } | null>(null);

  const [addOpen, setAddOpen] = useState(false);
  const [newDev, setNewDev] = useState<DeviceInput>({
    name: '',
    host: '',
    port: 22,
    username: 'root',
    keyPath: '',
    group: '',
    notes: '',
    enabled: true,
  });

  const notify = useCallback((msg: string, isError = false) => {
    setToast({ msg, isError });
    setTimeout(() => setToast((cur) => (cur?.msg === msg ? null : cur)), 3800);
  }, []);

  const reload = useCallback(async (passive = false) => {
    try {
      const boot = await api.bootstrap({ passive });
      boot.bootstrap.devices = boot.bootstrap.devices ?? [];
      boot.bootstrap.keys = boot.bootstrap.keys ?? [];
      boot.bootstrap.activity = boot.bootstrap.activity ?? [];
      boot.drafts = boot.drafts ?? [];
      setData(boot);
      if (boot.health.refreshing && boot.health.refreshTotal && boot.health.refreshTotal > 0) {
        setRefreshProgress({
          completed: boot.health.refreshDone ?? 0,
          total: boot.health.refreshTotal,
        });
      } else if (!boot.health.refreshing) {
        setRefreshProgress(null);
      }
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), true);
    } finally {
      setLoading(false);
    }
  }, [notify]);

  useEffect(() => {
    void reload(false);
  }, [reload]);

  useEffect(() => {
    const onHash = () => setPage(readPageFromHash());
    window.addEventListener('hashchange', onHash);
    return () => window.removeEventListener('hashchange', onHash);
  }, []);

  useEffect(() => {
    const es = new EventSource('/api/events');
    es.addEventListener('connected', () => setSseConnected(true));
    const refreshHandler = () => void reload(true);
    const idleAndReloadHandler = () => {
      void reload(true);
      setIdleRefreshTick((v) => v + 1);
    };
    es.addEventListener('refresh_start', () => {
      setRefreshProgress(null);
      setData((prev) =>
        prev
          ? {
              ...prev,
              health: {
                ...prev.health,
                refreshing: true,
                refreshDone: 0,
                refreshTotal: 0,
              },
            }
          : prev,
      );
    });
    es.addEventListener('devices_progress', (ev) => {
      try {
        const payload = JSON.parse((ev as MessageEvent<string>).data) as {
          completed?: number;
          total?: number;
          statuses?: DeviceStatus[];
        };
        const completed = payload.completed ?? 0;
        const total = payload.total ?? 0;
        if (total > 0) {
          setRefreshProgress({ completed, total });
        }
        const byID = new Map<string, DeviceStatus>();
        for (const st of payload.statuses ?? []) {
          if (st?.id) byID.set(st.id, st);
        }
        setData((prev) => {
          if (!prev) return prev;
          const devices =
            byID.size === 0
              ? prev.bootstrap.devices
              : prev.bootstrap.devices.map((dv) => {
                  const st = byID.get(dv.device.id);
                  if (!st) return dv;
                  return {
                    ...dv,
                    status: st,
                    device: {
                      ...dv.device,
                      last_state: st.state,
                      last_seen_at: st.online ? st.checkedAt : dv.device.last_seen_at,
                      last_error: st.online ? '' : (st.error ?? ''),
                    },
                  };
                });
          return {
            ...prev,
            bootstrap: {
              ...prev.bootstrap,
              devices,
            },
            health: {
              ...prev.health,
              refreshing: true,
              refreshDone: completed,
              refreshTotal: total,
            },
          };
        });
      } catch {
        // Ignore malformed progress SSE payload.
      }
    });
    es.addEventListener('refresh_done', () => {
      setRefreshProgress(null);
      idleAndReloadHandler();
    });
    es.addEventListener('device_updated', idleAndReloadHandler);
    es.addEventListener('draft_updated', refreshHandler);
    es.addEventListener('settings_updated', idleAndReloadHandler);
    es.addEventListener('scheduler_updated', (ev) => {
      try {
        const patch = JSON.parse((ev as MessageEvent<string>).data) as Partial<HealthStatus>;
        setData((prev) =>
          prev
            ? {
                ...prev,
                health: {
                  ...prev.health,
                  ...patch,
                },
              }
            : prev,
        );
      } catch {
        // Ignore malformed scheduler SSE payload.
      }
    });
    es.addEventListener('update_status', (ev) => {
      try {
        const nextUpdate = JSON.parse((ev as MessageEvent<string>).data) as UpdateStatus;
        setData((prev) => (prev ? { ...prev, update: nextUpdate } : prev));
      } catch {
        // Ignore malformed update SSE payload.
      }
    });
    es.onerror = () => setSseConnected(false);
    return () => es.close();
  }, [reload]);

  const lastPingAtRef = useRef(0);
  useEffect(() => {
    const sendForegroundPing = async () => {
      if (document.visibilityState !== 'visible') return;
      const now = Date.now();
      if (now - lastPingAtRef.current < 5000) return;
      lastPingAtRef.current = now;
      try {
        const health = await api.pingActivity();
        setData((prev) => (prev ? { ...prev, health } : prev));
      } catch {
        // Ignore transient network errors when daemon restarts or stops.
      }
    };

    const onVisibilityChange = () => {
      if (document.visibilityState === 'visible') {
        void sendForegroundPing();
      }
    };
    const onFocus = () => {
      void sendForegroundPing();
    };

    document.addEventListener('visibilitychange', onVisibilityChange);
    window.addEventListener('focus', onFocus);
    const timer = window.setInterval(() => {
      if (document.visibilityState === 'visible') {
        void sendForegroundPing();
      }
    }, 2 * 60 * 1000);

    return () => {
      document.removeEventListener('visibilitychange', onVisibilityChange);
      window.removeEventListener('focus', onFocus);
      window.clearInterval(timer);
    };
  }, []);

  const theme = data?.bootstrap.settings.theme ?? 'auto';
  useEffect(() => {
    const root = document.documentElement;
    const apply = (dark: boolean) => root.classList.toggle('dark', dark);
    if (theme === 'dark') {
      apply(true);
      return;
    }
    if (theme === 'light') {
      apply(false);
      return;
    }
    const mq = window.matchMedia('(prefers-color-scheme: dark)');
    apply(mq.matches);
    const handler = (e: MediaQueryListEvent) => apply(e.matches);
    mq.addEventListener('change', handler);
    return () => mq.removeEventListener('change', handler);
  }, [theme]);

  const navigate = (p: Page) => {
    setPage(p);
    window.location.hash = `#/${p}`;
  };

  const toggleTheme = async () => {
    if (!data) return;
    const isCurrentlyDark = document.documentElement.classList.contains('dark');
    const next = isCurrentlyDark ? 'light' : 'dark';
    document.documentElement.classList.toggle('dark', next === 'dark');
    setData((prev) =>
      prev
        ? {
            ...prev,
            bootstrap: {
              ...prev.bootstrap,
              settings: { ...prev.bootstrap.settings, theme: next },
            },
          }
        : prev,
    );
    try {
      await api.saveSettings({ ...data.bootstrap.settings, theme: next });
      await reload();
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), true);
    }
  };

  const selectedDevice = useMemo(
    () => data?.bootstrap.devices.find((d) => d.device.id === selectedDeviceID) ?? null,
    [data, selectedDeviceID],
  );

  const navGroups: Array<{
    group: string;
    items: Array<{ id: Page; label: string; icon: typeof LayoutDashboard; badge?: number }>;
  }> = [
    {
      group: '监控',
      items: [
        { id: 'overview', label: '运行态势', icon: LayoutDashboard },
        { id: 'idle', label: '空闲排行', icon: Timer },
      ],
    },
    {
      group: '接入',
      items: [
        {
          id: 'batch',
          label: '批量导入',
          icon: FileSpreadsheet,
          badge: data?.drafts.length || undefined,
        },
      ],
    },
    {
      group: '系统',
      items: [{ id: 'settings', label: '活动与设置', icon: SettingsIcon }],
    },
  ];

  const flatNavItems = navGroups.flatMap((g) => g.items);

  const pageTitles: Record<Page, string> = {
    overview: '运行态势',
    idle: '空闲排行',
    batch: '批量导入',
    settings: '活动与设置',
  };

  const refreshing = Boolean(data?.health.refreshing);
  const updateStatus = data?.update;
  const hasVisibleUpdate = Boolean(
    updateStatus?.release?.updateAvailable &&
      updateStatus.release.latestVersion !== updateStatus.ignoredVersion,
  );

  const handleCheckUpdate = useCallback(async () => {
    setCheckingUpdate(true);
    try {
      const next = await api.checkUpdate();
      setData((prev) => (prev ? { ...prev, update: next } : prev));
      const routeText = formatProxyRoute(next.lastProxyRoute, next.lastProxyUrl);
      if (next.release?.updateAvailable) {
        setUpdateModalOpen(true);
      } else {
        notify(
          routeText
            ? `当前已是最新版本 v${next.currentVersion}（${routeText}）`
            : `当前已是最新版本 v${next.currentVersion}`,
        );
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      notify(msg, true);
      api
        .updateStatus()
        .then((st) => setData((prev) => (prev ? { ...prev, update: st } : prev)))
        .catch(() => {});
      setUpdateModalOpen(true);
    } finally {
      setCheckingUpdate(false);
    }
  }, [notify]);

  const handleApplyUpdate = useCallback(async () => {
    const prevStartedAt = data?.health.startedAt;
    const prevVersion = data?.health.version;
    setApplyingUpdate(true);
    try {
      const next = await api.applyUpdate();
      setData((prev) => (prev ? { ...prev, update: next } : prev));
      setReconnectingAfterUpdate(true);
      const deadline = Date.now() + 45000;
      while (Date.now() < deadline) {
        await new Promise((r) => window.setTimeout(r, 1200));
        try {
          const res = await fetch('/api/health', { cache: 'no-store' });
          if (res.ok) {
            const payload = (await res.json()) as { ok?: boolean; data?: HealthStatus };
            const h = payload?.data;
            if (h && ((prevStartedAt && h.startedAt !== prevStartedAt) || (prevVersion && h.version !== prevVersion))) {
              window.location.reload();
              return;
            }
          }
        } catch {
          // Daemon is restarting; keep polling until it comes back up.
        }
      }
      setReconnectingAfterUpdate(false);
      notify('后台仍在重启中，请稍后刷新页面', true);
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), true);
    } finally {
      setApplyingUpdate(false);
    }
  }, [data?.health.startedAt, data?.health.version, notify]);

  const handleIgnoreUpdate = useCallback(
    async (version: string) => {
      try {
        const next = await api.ignoreUpdate(version);
        setData((prev) => (prev ? { ...prev, update: next } : prev));
        setUpdateModalOpen(false);
        notify(`已忽略 v${version}，下次检查新版本时再提示`);
      } catch (err) {
        notify(err instanceof Error ? err.message : String(err), true);
      }
    },
    [notify],
  );

  const handleClearIgnoredVersion = useCallback(async () => {
    try {
      const next = await api.ignoreUpdate('');
      setData((prev) => (prev ? { ...prev, update: next } : prev));
      notify('已恢复新版本提醒');
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), true);
    }
  }, [notify]);

  return (
    <div className="flex min-h-screen bg-[var(--bg-canvas)] text-[var(--text-primary)]">
      {/* Sticky Left Sidebar (Desktop) */}
      <aside
        className={cn(
          'sticky top-0 hidden h-screen shrink-0 flex-col border-r border-[var(--border-hairline)] bg-[var(--bg-sidebar)] transition-[width] duration-200 md:flex',
          collapsed ? 'w-[60px]' : 'w-[220px]',
        )}
      >
        {/* Brand */}
        <div
          className={cn(
            'flex h-14 shrink-0 items-center border-b border-[var(--border-hairline)]',
            collapsed ? 'justify-center px-0' : 'px-4',
          )}
        >
          <button
            type="button"
            onClick={() => setUpdateModalOpen(true)}
            title={
              hasVisibleUpdate && updateStatus?.release
                ? `发现新版本 v${updateStatus.release.latestVersion}（点击查看更新内容）`
                : '查看版本与更新说明'
            }
            className="group flex w-full items-center gap-2.5 overflow-hidden rounded-md py-1 text-left transition hover:opacity-90"
          >
            <div className="relative shrink-0">
              <svg viewBox="0 0 28 28" className="h-7 w-7 shrink-0">
                <rect width="28" height="28" rx="7" className="fill-zinc-900 dark:fill-zinc-100" />
                <rect x="6" y="6" width="6.5" height="6.5" rx="1.5" className="fill-white/95 dark:fill-zinc-900/95" />
                <rect x="15.5" y="6" width="6.5" height="6.5" rx="1.5" className="fill-white/75 dark:fill-zinc-900/75" />
                <rect x="6" y="15.5" width="6.5" height="6.5" rx="1.5" className="fill-white/50 dark:fill-zinc-900/45" />
                <rect x="15.5" y="15.5" width="6.5" height="6.5" rx="1.5" className="fill-white/50 dark:fill-zinc-900/45" />
              </svg>
              {collapsed && hasVisibleUpdate && (
                <span className="absolute -right-0.5 -top-0.5 h-2.5 w-2.5 rounded-full bg-[var(--ok-dot)] ring-2 ring-[var(--bg-sidebar)]" />
              )}
            </div>
            {!collapsed && (
              <div className="flex min-w-0 flex-1 flex-col justify-center">
                <div className="truncate text-[15px] font-semibold leading-none tracking-tight">NPUDash</div>
                <div className="mt-1 flex items-center gap-1.5 text-xs leading-none text-[var(--text-muted)] tabular-nums">
                  <span>{data ? `v${data.bootstrap.version}` : '连接中...'}</span>
                  {hasVisibleUpdate && (
                    <span className="inline-flex items-center gap-1 rounded-full border border-[var(--ok-border)] bg-[var(--ok-bg)] px-1.5 py-0.5 text-xs font-medium leading-none text-[var(--ok-fg)]">
                      <span className="h-1.5 w-1.5 rounded-full bg-[var(--ok-dot)]" />
                      新版本
                    </span>
                  )}
                </div>
              </div>
            )}
          </button>
        </div>

        {/* Navigation */}
        {collapsed ? (
          <div className="flex flex-1 flex-col items-center gap-1.5 overflow-y-auto py-3">
            {flatNavItems.map((item) => {
              const Icon = item.icon;
              const active = page === item.id;
              return (
                <button
                  key={item.id}
                  onClick={() => navigate(item.id)}
                  title={item.label}
                  className={cn(
                    'flex h-9 w-9 items-center justify-center rounded-md transition',
                    active
                      ? 'bg-[var(--bg-surface)] text-[var(--text-primary)] shadow-2xs ring-1 ring-[var(--border-hairline)]'
                      : 'text-[var(--text-muted)] hover:bg-[var(--bg-subtle)] hover:text-[var(--text-primary)]',
                  )}
                >
                  <Icon
                    className={cn(
                      'h-4 w-4 shrink-0',
                      active ? 'text-[var(--text-primary)]' : 'text-[var(--text-muted)]',
                    )}
                  />
                </button>
              );
            })}
          </div>
        ) : (
          <div className="flex-1 space-y-4 overflow-y-auto px-2.5 py-3.5">
            {navGroups.map((g) => (
              <div key={g.group}>
                <div className="mb-1.5 px-2.5 text-xs font-semibold uppercase tracking-wider text-[var(--text-muted)]">
                  {g.group}
                </div>
                <div className="space-y-0.5">
                  {g.items.map((item) => {
                    const Icon = item.icon;
                    const active = page === item.id;
                    return (
                      <button
                        key={item.id}
                        onClick={() => navigate(item.id)}
                        className={cn(
                          'flex h-9 w-full items-center gap-2.5 rounded-md px-2.5 text-sm font-medium transition',
                          active
                            ? 'bg-[var(--bg-surface)] text-[var(--text-primary)] shadow-2xs ring-1 ring-[var(--border-hairline)]'
                            : 'text-[var(--text-muted)] hover:bg-[var(--bg-subtle)] hover:text-[var(--text-primary)]',
                        )}
                      >
                        <Icon
                          className={cn(
                            'h-4 w-4 shrink-0',
                            active ? 'text-[var(--text-primary)]' : 'text-[var(--text-muted)]',
                          )}
                        />
                        <span className="flex-1 text-left">{item.label}</span>
                        {item.badge !== undefined && (
                          <span className="rounded-full bg-[var(--bg-subtle)] px-1.5 py-0.5 text-xs font-semibold tabular-nums text-[var(--text-primary)]">
                            {item.badge}
                          </span>
                        )}
                      </button>
                    );
                  })}
                </div>
              </div>
            ))}
          </div>
        )}
      </aside>

      {/* Workspace Column */}
      <div className="flex min-w-0 flex-1 flex-col">
        {/* Top Header */}
        <header className="sticky top-0 z-30 bg-[var(--bg-canvas)]/92 backdrop-blur-md">
          <div className="flex h-14 w-full items-center justify-between gap-4 border-b border-[var(--border-hairline)] px-4 sm:px-6">
            <div className="flex min-w-0 items-center gap-2.5">
              <button
                onClick={() => setCollapsed((v) => !v)}
                className="hidden h-8 w-8 shrink-0 items-center justify-center rounded-md text-[var(--text-muted)] transition hover:bg-[var(--bg-subtle)] hover:text-[var(--text-primary)] md:inline-flex"
                title={collapsed ? '展开侧栏' : '收起侧栏'}
              >
                <PanelLeft className="h-4 w-4" />
              </button>
              <span className="hidden h-4 w-px bg-[var(--border-hairline)] md:inline-block" />
              <h1 className="truncate text-lg font-semibold tracking-tight">{pageTitles[page]}</h1>
            </div>

            <div className="flex shrink-0 items-center gap-2">
              {data?.health.lastRefreshAt && (
                <span className="hidden text-[13px] text-[var(--text-muted)] tabular-nums sm:inline">
                  更新于 {formatRelativeTime(data.health.lastRefreshAt)}
                </span>
              )}
              <span
                title={`后台巡检策略：${formatPollingSummary(data?.health)}`}
                className="inline-flex h-8 items-center gap-2 rounded-full border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-2.5 text-[13px] font-medium whitespace-nowrap text-[var(--text-muted)]"
              >
                <span className="relative flex h-2 w-2 items-center justify-center">
                  {sseConnected && (
                    <span className="animate-live-ring absolute inset-0 rounded-full bg-[var(--ok-dot)]" />
                  )}
                  <span
                    className={cn(
                      'relative h-2 w-2 rounded-full transition-colors duration-200',
                      sseConnected
                        ? cn('bg-[var(--ok-dot)]', refreshing && 'animate-pulse')
                        : 'bg-zinc-400 dark:bg-zinc-500',
                    )}
                  />
                </span>
                {refreshing
                  ? refreshProgress && refreshProgress.total > 0
                    ? `巡检中 ${refreshProgress.completed}/${refreshProgress.total}`
                    : '巡检中'
                  : sseConnected
                    ? '实时同步'
                    : '已断开'}
              </span>

              <button
                onClick={async () => {
                  await api.refreshAll(false);
                  notify('已触发全量巡检');
                }}
                disabled={refreshing}
                className="inline-flex h-9 items-center gap-1.5 rounded-md border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-3 text-sm font-medium whitespace-nowrap text-[var(--text-primary)] transition hover:bg-[var(--bg-subtle)] active:scale-[0.97] disabled:cursor-default disabled:bg-[var(--bg-subtle)] disabled:text-[var(--text-muted)] disabled:active:scale-100"
              >
                <RefreshCw className={cn('h-3.5 w-3.5', refreshing && 'animate-spin')} />
                <span className="hidden sm:inline">
                  {refreshing
                    ? refreshProgress && refreshProgress.total > 0
                      ? `巡检中 ${refreshProgress.completed}/${refreshProgress.total}`
                      : '巡检中…'
                    : '全量巡检'}
                </span>
              </button>

              <button
                onClick={() => setAddOpen(true)}
                className="inline-flex h-9 items-center gap-1.5 rounded-md bg-zinc-900 px-3 text-sm font-medium whitespace-nowrap text-white transition hover:bg-zinc-800 active:scale-[0.97] dark:bg-zinc-100 dark:text-zinc-950 dark:hover:bg-white"
              >
                <Plus className="h-3.5 w-3.5" />
                <span className="hidden sm:inline">添加设备</span>
              </button>

              <button
                onClick={() => void toggleTheme()}
                className="group flex h-9 w-9 items-center justify-center rounded-md border border-[var(--border-hairline)] bg-[var(--bg-surface)] text-[var(--text-muted)] transition hover:bg-[var(--bg-subtle)] hover:text-[var(--text-primary)] active:scale-[0.95]"
                title="切换浅色 / 深色主题"
              >
                {theme === 'dark' ? (
                  <Sun className="h-4 w-4 transition-transform duration-200 group-hover:rotate-12" />
                ) : (
                  <Moon className="h-4 w-4 transition-transform duration-200 group-hover:-rotate-12" />
                )}
              </button>
            </div>
          </div>

          {/* Mobile Nav */}
          <div className="flex gap-1 overflow-x-auto border-b border-[var(--border-hairline)] px-4 py-1.5 md:hidden">
            {flatNavItems.map((item) => (
              <button
                key={item.id}
                onClick={() => navigate(item.id)}
                className={cn(
                  'shrink-0 rounded-md px-2.5 py-1 text-sm font-medium transition',
                  page === item.id
                    ? 'bg-zinc-900 text-white dark:bg-zinc-100 dark:text-zinc-950'
                    : 'text-[var(--text-muted)]',
                )}
              >
                {item.label}
              </button>
            ))}
          </div>

          {refreshing && (
            <div className="pointer-events-none absolute inset-x-0 bottom-0 h-[2px] overflow-hidden">
              <div className="animate-scan-beam h-full w-1/3 rounded-full bg-[var(--ok-dot)]/75" />
            </div>
          )}
        </header>

        {/* Main Content */}
        <main className="w-full flex-1 px-5 py-5 sm:px-6">
          {loading || !data ? (
            <div className="flex items-center justify-center py-28 text-sm text-[var(--text-muted)]">
              <RefreshCw className="mr-2 h-4 w-4 animate-spin" />
              正在加载集群状态...
            </div>
          ) : (
            <div key={page} className="animate-page-enter">
              {page === 'overview' ? (
                <OverviewPage
                  devices={data.bootstrap.devices}
                  keys={data.bootstrap.keys}
                  activity={data.bootstrap.activity}
                  homeDir={data.bootstrap.homeDir}
                  onRefreshOne={async (id) => {
                    try {
                      await api.refreshDevice(id);
                      await reload();
                      notify('单机巡检完成');
                    } catch (err) {
                      notify(err instanceof Error ? err.message : String(err), true);
                    }
                  }}
                  onSelectDevice={(id) => setSelectedDeviceID(id)}
                  onEditDevice={(dv) => setEditingDevice(dv)}
                  onAddDevice={() => setAddOpen(true)}
                  onOpenBatch={() => navigate('batch')}
                  onOpenIdle={() => navigate('idle')}
                  onReload={() => void reload()}
                  onNotify={notify}
                />
              ) : page === 'idle' ? (
                <IdleRankingPage
                  refreshTick={idleRefreshTick}
                  homeDir={data.bootstrap.homeDir}
                  onSelectDevice={(id) => setSelectedDeviceID(id)}
                />
              ) : page === 'batch' ? (
                <BatchDraftsPage
                  keys={data.bootstrap.keys}
                  drafts={data.drafts}
                  onReload={() => void reload()}
                  onNotify={notify}
                />
              ) : (
                <ActivitySettingsPage
                  settings={data.bootstrap.settings}
                  keys={data.bootstrap.keys}
                  activity={data.bootstrap.activity}
                  health={data.health}
                  configPath={data.bootstrap.configPath}
                  updateStatus={updateStatus}
                  checkingUpdate={checkingUpdate}
                  onCheckUpdate={() => void handleCheckUpdate()}
                  onOpenUpdateModal={() => setUpdateModalOpen(true)}
                  onClearIgnoredVersion={() => void handleClearIgnoredVersion()}
                  onSaved={() => void reload()}
                  onNotify={notify}
                />
              )}
            </div>
          )}
        </main>
      </div>

      {/* Right Slide-Over Device Detail Drawer */}
      <DeviceDetailModal
        device={selectedDevice}
        keys={data?.bootstrap.keys ?? []}
        open={Boolean(selectedDevice)}
        onClose={() => setSelectedDeviceID(null)}
        onEdit={(dv) => setEditingDevice(dv)}
        onChanged={() => void reload()}
        onNotify={notify}
      />

      {/* Edit Single Device Modal */}
      <DeviceEditModal
        device={editingDevice}
        keys={data?.bootstrap.keys ?? []}
        open={Boolean(editingDevice)}
        onClose={() => setEditingDevice(null)}
        onSaved={() => void reload()}
        onNotify={notify}
      />

      {/* Add Single Device Modal */}
      <ModalDialog
        open={addOpen}
        onOpenChange={setAddOpen}
        title="添加单台 NPU 设备"
        description="保存后可验证免密；多台设备请前往「批量导入」"
        maxWidth="max-w-lg"
      >
        <div className="grid grid-cols-1 gap-3 text-sm sm:grid-cols-2">
          <div>
            <label className="font-medium text-[var(--text-primary)]">主机 / IP *</label>
            <input
              value={newDev.host}
              onChange={(e) => setNewDev({ ...newDev, host: e.target.value })}
              placeholder="10.0.0.10"
              className="mt-1 h-9 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 font-mono text-sm focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
            />
          </div>
          <div>
            <label className="font-medium text-[var(--text-primary)]">名称</label>
            <input
              value={newDev.name}
              onChange={(e) => setNewDev({ ...newDev, name: e.target.value })}
              placeholder="留空默认使用 IP"
              className="mt-1 h-9 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 text-sm focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
            />
          </div>
          <div>
            <label className="font-medium text-[var(--text-primary)]">用户名</label>
            <input
              value={newDev.username}
              onChange={(e) => setNewDev({ ...newDev, username: e.target.value })}
              className="mt-1 h-9 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 text-sm focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
            />
          </div>
          <div>
            <label className="font-medium text-[var(--text-primary)]">端口</label>
            <input
              type="number"
              value={newDev.port}
              onChange={(e) => setNewDev({ ...newDev, port: Number(e.target.value) || 22 })}
              className="mt-1 h-9 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 text-sm tabular-nums focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
            />
          </div>
          <div className="sm:col-span-2">
            <label className="font-medium text-[var(--text-primary)]">标签 / 分组（逗号分隔）</label>
            <input
              value={newDev.group}
              onChange={(e) => setNewDev({ ...newDev, group: e.target.value })}
              placeholder="例如 train, a3"
              className="mt-1 h-9 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 text-sm focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
            />
          </div>
        </div>
        <div className="mt-5 flex justify-end gap-2">
          <button
            onClick={() => setAddOpen(false)}
            className="rounded-md border border-[var(--border-hairline)] px-3.5 py-1.5 text-sm font-medium text-[var(--text-muted)] hover:bg-[var(--bg-subtle)]"
          >
            取消
          </button>
          <button
            onClick={async () => {
              try {
                const saved = await api.saveDevice(newDev);
                setAddOpen(false);
                setNewDev({ name: '', host: '', port: 22, username: 'root', keyPath: '', group: '', notes: '', enabled: true });
                await reload();
                setSelectedDeviceID(saved.device.id);
                notify(`已添加 ${saved.device.name}`);
              } catch (err) {
                notify(err instanceof Error ? err.message : String(err), true);
              }
            }}
            className="rounded-md bg-zinc-900 px-4 py-1.5 text-sm font-medium text-white hover:bg-zinc-800 dark:bg-zinc-100 dark:text-zinc-950 dark:hover:bg-white"
          >
            保存设备
          </button>
        </div>
      </ModalDialog>

      {/* Release Notes & Update Dialog */}
      <UpdateModal
        open={updateModalOpen}
        onOpenChange={setUpdateModalOpen}
        status={updateStatus}
        checking={checkingUpdate}
        applying={applyingUpdate}
        reconnecting={reconnectingAfterUpdate}
        onCheck={() => void handleCheckUpdate()}
        onApply={() => void handleApplyUpdate()}
        onIgnore={(v) => void handleIgnoreUpdate(v)}
      />

      {/* Toast */}
      {toast && (
        <div
          key={toast.msg}
          className={cn(
            'animate-toast-in fixed bottom-5 right-5 z-50 rounded-lg border px-3.5 py-2 text-sm font-medium shadow-xl backdrop-blur-md',
            toast.isError
              ? 'border-red-500/30 bg-red-950/95 text-red-100'
              : 'border-zinc-700 bg-zinc-900/95 text-zinc-100',
          )}
        >
          {toast.msg}
        </div>
      )}
    </div>
  );
}

export default App;

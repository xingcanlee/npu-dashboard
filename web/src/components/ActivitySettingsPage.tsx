import { useEffect, useMemo, useState } from 'react';
import { Copy, FileText, KeyRound, RefreshCw, Save, Terminal } from 'lucide-react';
import { api } from '../api';
import type { Activity, HealthStatus, Settings, SSHKey, UpdateStatus } from '../types';
import { collapseActivities, formatPollingDuration, formatPollingSummary, formatProxyRoute, formatRelativeTime } from '../utils';
import { BaseSelect, type SelectOption } from './ui';

const ACTIVE_INTERVAL_OPTIONS: SelectOption[] = [
  { value: '15', label: '15 秒' },
  { value: '30', label: '30 秒（默认）' },
  { value: '60', label: '1 分钟' },
  { value: '120', label: '2 分钟' },
  { value: '300', label: '5 分钟' },
  { value: '600', label: '10 分钟' },
];

const IDLE_AFTER_OPTIONS: SelectOption[] = [
  { value: '5', label: '5 分钟' },
  { value: '15', label: '15 分钟（默认）' },
  { value: '30', label: '30 分钟' },
  { value: '60', label: '1 小时' },
];

const IDLE_REFRESH_OPTIONS: SelectOption[] = [
  { value: '900', label: '15 分钟' },
  { value: '1800', label: '30 分钟' },
  { value: '3600', label: '1 小时（默认）' },
  { value: '7200', label: '2 小时' },
  { value: '21600', label: '6 小时' },
  { value: '-1', label: '暂停自动巡检' },
  { value: '-2', label: '不降频（保持活跃频率）' },
];

const UPDATE_POLICY_OPTIONS: SelectOption[] = [
  { value: 'notify', label: '自动检查并提示（推荐）' },
  { value: 'auto', label: '空闲时自动更新' },
  { value: 'manual', label: '仅手动检查' },
];

const UPDATE_PROXY_OPTIONS: SelectOption[] = [
  { value: 'auto', label: '自动（默认）' },
  { value: 'system', label: '使用系统代理' },
  { value: 'direct', label: '不使用代理' },
];

const CONCURRENCY_OPTIONS: SelectOption[] = [
  { value: '4', label: '4 路' },
  { value: '8', label: '8 路' },
  { value: '16', label: '16 路（默认）' },
  { value: '24', label: '24 路' },
  { value: '32', label: '32 路' },
  { value: '48', label: '48 路' },
  { value: '64', label: '64 路' },
];

export function ActivitySettingsPage({
  settings,
  keys,
  activity,
  health,
  configPath,
  updateStatus,
  checkingUpdate,
  onCheckUpdate,
  onOpenUpdateModal,
  onClearIgnoredVersion,
  onSaved,
  onNotify,
}: {
  settings: Settings;
  keys: SSHKey[];
  activity: Activity[];
  health: HealthStatus;
  configPath: string;
  updateStatus?: UpdateStatus;
  checkingUpdate: boolean;
  onCheckUpdate: () => void;
  onOpenUpdateModal: () => void;
  onClearIgnoredVersion: () => void;
  onSaved: () => void;
  onNotify: (msg: string, isError?: boolean) => void;
}) {
  const [form, setForm] = useState<Settings>(settings);
  const [dirty, setDirty] = useState(false);
  const [saving, setSaving] = useState(false);
  const settingsSig = useMemo(() => JSON.stringify(settings), [settings]);

  useEffect(() => {
    if (!dirty) {
      setForm(settings);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [settingsSig, dirty]);

  const updateForm = (patch: Partial<Settings>) => {
    setDirty(true);
    setForm((prev) => ({ ...prev, ...patch }));
  };

  const collapsedActivity = useMemo(() => collapseActivities(activity), [activity]);

  const activeRefreshValue = String(form.refreshSeconds || 30);
  const activeRefreshOptions = useMemo(() => {
    if (ACTIVE_INTERVAL_OPTIONS.some((o) => o.value === activeRefreshValue)) {
      return ACTIVE_INTERVAL_OPTIONS;
    }
    return [{ value: activeRefreshValue, label: `${formatPollingDuration(Number(activeRefreshValue))}（当前）` }, ...ACTIVE_INTERVAL_OPTIONS];
  }, [activeRefreshValue]);

  const idleAfterValue = String(form.idleAfterMinutes || 15);
  const idleAfterOptions = useMemo(() => {
    if (IDLE_AFTER_OPTIONS.some((o) => o.value === idleAfterValue)) {
      return IDLE_AFTER_OPTIONS;
    }
    return [{ value: idleAfterValue, label: `${idleAfterValue} 分钟（当前）` }, ...IDLE_AFTER_OPTIONS];
  }, [idleAfterValue]);

  const idleRefreshRaw = form.idleRefreshSeconds ?? 3600;
  const idleRefreshValue = String(idleRefreshRaw === 0 ? 3600 : idleRefreshRaw);
  const idleRefreshOptions = useMemo(() => {
    if (IDLE_REFRESH_OPTIONS.some((o) => o.value === idleRefreshValue)) {
      return IDLE_REFRESH_OPTIONS;
    }
    return [{ value: idleRefreshValue, label: `${formatPollingDuration(Number(idleRefreshValue))}（当前）` }, ...IDLE_REFRESH_OPTIONS];
  }, [idleRefreshValue]);

  const idleBackoffDisabled = idleRefreshValue === '-2';

  const maxConcurrencyValue = String(form.maxConcurrency || 16);
  const maxConcurrencyOptions = useMemo(() => {
    if (CONCURRENCY_OPTIONS.some((o) => o.value === maxConcurrencyValue)) {
      return CONCURRENCY_OPTIONS;
    }
    return [{ value: maxConcurrencyValue, label: `${maxConcurrencyValue} 路（当前）` }, ...CONCURRENCY_OPTIONS];
  }, [maxConcurrencyValue]);

  const updateProxyValue = form.updateProxy || 'auto';
  const proxyDescription =
    updateProxyValue === 'system'
      ? '按当前 Windows 用户的系统代理和绕过规则连接；检查版本、下载更新包和校验文件共用此设置。'
      : updateProxyValue === 'direct'
        ? '始终直连，不使用任何环境变量或系统代理；检查版本、下载更新包和校验文件共用此设置。'
        : '优先使用环境变量中的代理规则并遵守 NO_PROXY；未配置时使用 Windows 系统代理，否则直连。检查版本、下载更新包和校验文件共用此设置。';
  const proxyRouteText = formatProxyRoute(updateStatus?.lastProxyRoute, updateStatus?.lastProxyUrl);

  const handleSave = async () => {
    setSaving(true);
    try {
      await api.saveSettings(form);
      setDirty(false);
      onSaved();
      onNotify('偏好设置已保存');
    } catch (err) {
      onNotify(err instanceof Error ? err.message : String(err), true);
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
      {/* Settings */}
      <div className="space-y-4 rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
        <h2 className="text-base font-semibold">偏好设置与后台服务</h2>
        <div className="space-y-3 text-sm">
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label className="font-medium">活跃巡检间隔</label>
              <div className="mt-1">
                <BaseSelect
                  className="w-full"
                  value={activeRefreshValue}
                  onValueChange={(v) => updateForm({ refreshSeconds: Number(v) || 30 })}
                  options={activeRefreshOptions}
                />
              </div>
            </div>
            <div>
              <label className="font-medium">监听端口（默认 47821）</label>
              <input
                type="number"
                min={1024}
                max={65535}
                value={form.port || ''}
                placeholder="47821"
                onChange={(e) => {
                  const v = e.target.value.trim();
                  updateForm({ port: v === '' ? 0 : Number(v) || 0 });
                }}
                className="mt-1 h-9 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 text-sm tabular-nums focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
              />
            </div>
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label className="font-medium">长时间未用判定</label>
              <div className="mt-1">
                <BaseSelect
                  className="w-full"
                  disabled={idleBackoffDisabled}
                  value={idleAfterValue}
                  onValueChange={(v) => updateForm({ idleAfterMinutes: Number(v) || 15 })}
                  options={idleAfterOptions}
                />
              </div>
            </div>
            <div>
              <label className="font-medium">未用时巡检间隔</label>
              <div className="mt-1">
                <BaseSelect
                  className="w-full"
                  value={idleRefreshValue}
                  onValueChange={(v) => updateForm({ idleRefreshSeconds: Number(v) || 3600 })}
                  options={idleRefreshOptions}
                />
              </div>
            </div>
          </div>
          <p className="-mt-1 text-[13px] text-[var(--text-muted)]">
            网页切到后台、关闭或无 CLI 调用超过设定时长后自动降频；重新打开页面或执行命令时自动唤醒并刷新。
          </p>

          <div>
            <label className="font-medium">我的任务识别关键词（逗号分隔）</label>
            <input
              value={form.myKeywords}
              onChange={(e) => updateForm({ myKeywords: e.target.value })}
              placeholder="例如: alice, l00800873, my_exp"
              className="mt-1 h-9 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 text-sm focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
            />
            <p className="mt-1 text-[13px] text-[var(--text-muted)]">
              匹配到的进程/容器会标记为“我的”，且不会打断连续空闲统计。
            </p>
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label className="font-medium">外观主题</label>
              <div className="mt-1">
                <BaseSelect
                  className="w-full"
                  value={form.theme || 'auto'}
                  onValueChange={(v) => updateForm({ theme: v })}
                  options={[
                    { value: 'auto', label: '跟随系统' },
                    { value: 'light', label: '浅色 (纯白)' },
                    { value: 'dark', label: '深色 (石墨黑)' },
                  ]}
                />
              </div>
            </div>
            <div>
              <label className="font-medium">默认 SSH 私钥</label>
              <div className="mt-1">
                <BaseSelect
                  className="w-full"
                  value={form.defaultKeyPath || ''}
                  onValueChange={(v) => updateForm({ defaultKeyPath: v })}
                  options={[
                    { value: '', label: '自动探测' },
                    ...keys.filter((k) => k.exists && !k.encrypted).map((k) => ({ value: k.path, label: k.name })),
                  ]}
                />
              </div>
            </div>
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label className="font-medium">版本更新策略</label>
              <div className="mt-1">
                <BaseSelect
                  className="w-full"
                  value={form.updatePolicy || 'notify'}
                  onValueChange={(v) => updateForm({ updatePolicy: v })}
                  options={UPDATE_POLICY_OPTIONS}
                />
              </div>
            </div>
            <div>
              <label className="font-medium">最大并发巡检数</label>
              <div className="mt-1">
                <BaseSelect
                  className="w-full"
                  value={maxConcurrencyValue}
                  onValueChange={(v) => updateForm({ maxConcurrency: Number(v) || 16 })}
                  options={maxConcurrencyOptions}
                />
              </div>
            </div>
          </div>
          <p className="-mt-1 text-[13px] text-[var(--text-muted)]">
            版本检查默认每隔 6 小时静默运行一次；并发数控制全量巡检与批量操作同时连接的主机上限（1–64）。
          </p>

          <div>
            <label className="font-medium">代理配置</label>
            <div className="mt-1">
              <BaseSelect
                className="w-full"
                value={updateProxyValue}
                onValueChange={(v) => updateForm({ updateProxy: v })}
                options={UPDATE_PROXY_OPTIONS}
              />
            </div>
            <p className="mt-1 text-[13px] text-[var(--text-muted)]">{proxyDescription}</p>
          </div>

          <div className="pt-1">
            <button
              disabled={saving}
              onClick={() => void handleSave()}
              className="inline-flex h-9 items-center gap-1.5 rounded-md bg-zinc-900 px-4 text-sm font-medium text-white transition hover:bg-zinc-800 active:scale-[0.97] disabled:opacity-50 dark:bg-zinc-100 dark:text-zinc-950 dark:hover:bg-white"
            >
              <Save className="h-3.5 w-3.5" />
              保存设置
            </button>
          </div>
        </div>

        {/* Version & Self-Update */}
        <div className="space-y-2.5 border-t border-[var(--border-hairline)] pt-4 text-[13px]">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="text-sm font-semibold text-[var(--text-muted)]">版本与更新</div>
            <div className="flex items-center gap-2">
              {updateStatus?.release && (
                <button
                  onClick={onOpenUpdateModal}
                  className="inline-flex h-8 items-center gap-1 rounded-md border border-[var(--border-hairline)] px-2.5 text-[13px] font-medium text-[var(--text-primary)] transition hover:bg-[var(--bg-subtle)]"
                >
                  <FileText className="h-3.5 w-3.5" />
                  查看更新内容
                </button>
              )}
              <button
                disabled={checkingUpdate}
                onClick={onCheckUpdate}
                className="inline-flex h-8 items-center gap-1.5 rounded-md border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-3 text-[13px] font-medium text-[var(--text-primary)] transition hover:bg-[var(--bg-subtle)] disabled:opacity-50"
              >
                <RefreshCw className={checkingUpdate ? 'h-3.5 w-3.5 animate-spin' : 'h-3.5 w-3.5'} />
                检查更新
              </button>
            </div>
          </div>
          <div className="space-y-1 rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] p-3 text-[13px]">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="font-mono font-medium text-[var(--text-primary)]">
                当前版本 v{updateStatus?.currentVersion || health.version}
              </span>
              {updateStatus?.release?.updateAvailable ? (
                <button
                  onClick={onOpenUpdateModal}
                  className="inline-flex items-center gap-1.5 rounded-full border border-[var(--ok-border)] bg-[var(--ok-bg)] px-2.5 py-0.5 text-xs font-semibold text-[var(--ok-fg)] transition hover:opacity-90"
                >
                  <span className="h-1.5 w-1.5 rounded-full bg-[var(--ok-dot)]" />
                  新版本 v{updateStatus.release.latestVersion}
                </button>
              ) : updateStatus?.state === 'error' ? (
                <span className="text-xs text-red-600 dark:text-red-400">检查失败</span>
              ) : updateStatus?.release ? (
                <span className="text-xs text-[var(--text-muted)]">已是最新版本</span>
              ) : (
                <span className="text-xs text-[var(--text-muted)]">尚未检查</span>
              )}
            </div>
            <div className="flex flex-wrap items-center justify-between gap-2 text-[var(--text-muted)]">
              <span className="break-all">
                {updateStatus?.lastError
                  ? updateStatus.lastError
                  : `上次检查: ${formatRelativeTime(updateStatus?.lastCheckedAt)}`}
              </span>
              {updateStatus?.ignoredVersion && (
                <span className="inline-flex items-center gap-1.5">
                  已忽略 v{updateStatus.ignoredVersion}
                  <button
                    onClick={onClearIgnoredVersion}
                    className="text-[var(--text-primary)] underline underline-offset-2 hover:opacity-80"
                  >
                    恢复提示
                  </button>
                </span>
              )}
            </div>
            {proxyRouteText && (
              <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-[var(--text-muted)]">
                <span>本次连接方式: {proxyRouteText}</span>
                {updateStatus?.lastError && updateStatus?.lastCheckedAt && (
                  <span>上次检查: {formatRelativeTime(updateStatus.lastCheckedAt)}</span>
                )}
              </div>
            )}
          </div>
        </div>

        {/* Daemon & Skill Info */}
        <div className="space-y-2 border-t border-[var(--border-hairline)] pt-4 text-[13px]">
          <div className="text-sm font-semibold text-[var(--text-muted)]">CLI 与 Agent Skill 信息</div>
          <div className="space-y-1 rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] p-3 font-mono text-[13px] text-[var(--text-muted)]">
            <div>Daemon: PID {health.pid} · http://{health.addr} · v{health.version}</div>
            <div>Polling: {formatPollingSummary(health)}</div>
            <div className="break-all">Config: {configPath}</div>
          </div>
          <div className="flex items-center justify-between rounded-md border border-[var(--border-hairline)] px-3 py-2">
            <span className="flex items-center gap-1.5 font-mono text-[13px]">
              <Terminal className="h-3.5 w-3.5 text-[var(--text-muted)]" />
              npudash install --yes
            </span>
            <button
              onClick={() => {
                navigator.clipboard.writeText('npudash install --yes');
                onNotify('已复制安装命令');
              }}
              className="inline-flex items-center gap-1 text-[13px] text-[var(--text-muted)] hover:text-[var(--text-primary)] hover:underline"
            >
              <Copy className="h-3 w-3" /> 复制
            </button>
          </div>
        </div>

        {/* Local Keys */}
        <div className="space-y-2 border-t border-[var(--border-hairline)] pt-4 text-[13px]">
          <div className="flex items-center gap-1.5 text-sm font-semibold text-[var(--text-muted)]">
            <KeyRound className="h-3.5 w-3.5" /> 本地可用 SSH 密钥 ({keys.length})
          </div>
          <div className="max-h-40 space-y-1.5 overflow-y-auto pr-2">
            {keys.map((k) => (
              <div
                key={k.path}
                className="flex items-center justify-between rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 py-1.5 text-[13px]"
              >
                <span className="font-medium">{k.name}</span>
                <span className="font-mono text-[var(--text-muted)]">{k.encrypted ? '已加密(不支持)' : k.type}</span>
              </div>
            ))}
          </div>
        </div>
      </div>

      {/* Activity */}
      <div className="rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
        <h2 className="text-base font-semibold">活动与审计记录</h2>
        <div className="mt-3 max-h-[560px] divide-y divide-[var(--border-hairline)] overflow-y-auto pr-3">
          {collapsedActivity.length === 0 ? (
            <div className="py-12 text-center text-sm text-[var(--text-muted)]">暂无活动记录</div>
          ) : (
            collapsedActivity.map((ev) => (
              <div key={ev.id} className="py-2.5 text-sm">
                <div className="flex items-center justify-between gap-2">
                  <span className="flex min-w-0 items-center gap-2 font-medium">
                    <span className="truncate">
                      {ev.deviceName ? `${ev.deviceName} · ` : ''}
                      {ev.message}
                    </span>
                    {ev.count > 1 && (
                      <span className="shrink-0 rounded bg-[var(--bg-subtle)] px-1.5 py-0.5 text-xs tabular-nums text-[var(--text-muted)]">
                        ×{ev.count}
                      </span>
                    )}
                  </span>
                  <span className="shrink-0 text-[13px] text-[var(--text-muted)]">{formatRelativeTime(ev.time)}</span>
                </div>
                <div className="mt-0.5 text-xs uppercase tracking-wide text-[var(--text-muted)]">{ev.kind}</div>
              </div>
            ))
          )}
        </div>
      </div>
    </div>
  );
}

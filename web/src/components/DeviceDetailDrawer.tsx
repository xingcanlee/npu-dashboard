import { useEffect, useState } from 'react';
import {
  AlertTriangle,
  Copy,
  KeyRound,
  Pencil,
  RefreshCw,
  ShieldAlert,
  ShieldCheck,
  Terminal,
  Trash2,
} from 'lucide-react';
import { api } from '../api';
import type { DeviceView, SSHKey } from '../types';
import { cn, formatDuration, formatGBNumber, formatRelativeTime } from '../utils';
import { BaseSelect, BaseSwitch, SlideDrawer, StatusBadge } from './ui';

export function DeviceDetailModal({
  device,
  keys,
  open,
  onClose,
  onEdit,
  onChanged,
  onNotify,
}: {
  device: DeviceView | null;
  keys: SSHKey[];
  open: boolean;
  onClose: () => void;
  onEdit: (device: DeviceView) => void;
  onChanged: () => void;
  onNotify: (msg: string, isError?: boolean) => void;
}) {
  const [busy, setBusy] = useState(false);
  const [setupOpen, setSetupOpen] = useState(false);
  const [password, setPassword] = useState('');
  const [selectedKey, setSelectedKey] = useState('');
  const [confirmResetHostkey, setConfirmResetHostkey] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);

  useEffect(() => {
    setConfirmDelete(false);
    setConfirmResetHostkey(false);
    setSetupOpen(false);
    setPassword('');
  }, [device?.device.id, open]);

  if (!device) return null;
  const d = device.device;
  const st = device.status;
  const badgeState = !d.enabled ? 'disabled' : (st?.state ?? d.last_state ?? 'offline');

  const runAction = async (fn: () => Promise<void>) => {
    setBusy(true);
    try {
      await fn();
      onChanged();
    } catch (err) {
      onNotify(err instanceof Error ? err.message : String(err), true);
    } finally {
      setBusy(false);
    }
  };

  return (
    <SlideDrawer
      open={open}
      onOpenChange={(o) => !o && onClose()}
      title={d.name}
      description={`${d.username}@${d.host}:${d.port}${d.group ? ` · 标签 ${d.group}` : ''}`}
      headerExtra={<StatusBadge state={badgeState} />}
    >
      <div className="space-y-5">
        {/* Action Bar */}
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-canvas)] p-3">
          <div className="flex flex-wrap items-center gap-2.5 text-[13px] text-[var(--text-muted)]">
            <span className="tabular-nums">最近检查: {formatRelativeTime(st?.checkedAt ?? d.last_seen_at)}</span>
            {st?.idleSeconds ? (
              <span className="rounded bg-[var(--ok-bg)] px-2 py-0.5 text-[13px] font-medium text-[var(--ok-fg)]">
                连续空闲 {formatDuration(st.idleSeconds)}
              </span>
            ) : null}
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <BaseSwitch
              checked={d.enabled}
              label="启用巡检"
              onCheckedChange={(checked) =>
                void runAction(async () => {
                  await api.setEnabled(d.id, checked);
                  onNotify(checked ? '已启用定时巡检' : '已停用定时巡检');
                })
              }
            />
            <button
              disabled={busy}
              onClick={() =>
                void runAction(async () => {
                  await api.refreshDevice(d.id);
                  onNotify('已完成单机巡检');
                })
              }
              className="inline-flex items-center gap-1 rounded-md border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-sm font-medium hover:bg-[var(--bg-subtle)]"
            >
              <RefreshCw className={cn('h-3.5 w-3.5', busy && 'animate-spin')} />
              刷新
            </button>
            <button
              disabled={busy}
              onClick={() =>
                void runAction(async () => {
                  const res = await api.verifyDevice(d.id);
                  onNotify(res.message);
                })
              }
              className="inline-flex items-center gap-1 rounded-md border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-sm font-medium hover:bg-[var(--bg-subtle)]"
            >
              <ShieldCheck className="h-3.5 w-3.5 text-[var(--ok-fg)]" />
              验证免密
            </button>
            {!d.ssh_profile?.alias && (
              <button
                onClick={() => {
                  setSelectedKey(d.key_path || keys.find((k) => k.exists && !k.encrypted)?.path || '');
                  setSetupOpen((v) => !v);
                }}
                className="inline-flex items-center gap-1 rounded-md bg-zinc-900 px-2.5 py-1.5 text-sm font-medium text-white hover:bg-zinc-800 dark:bg-zinc-100 dark:text-zinc-950 dark:hover:bg-white"
              >
                <KeyRound className="h-3.5 w-3.5" />
                配置免密
              </button>
            )}
            <button
              disabled={busy}
              onClick={() => onEdit(device)}
              className="inline-flex items-center gap-1 rounded-md border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-sm font-medium hover:bg-[var(--bg-subtle)]"
            >
              <Pencil className="h-3.5 w-3.5" />
              编辑
            </button>
            <button
              disabled={busy}
              onClick={() => setConfirmDelete((v) => !v)}
              className="inline-flex items-center gap-1 rounded-md border border-red-500/25 bg-red-500/10 px-2.5 py-1.5 text-sm font-medium text-red-700 hover:bg-red-500/15 dark:text-red-300"
            >
              <Trash2 className="h-3.5 w-3.5" />
              移除
            </button>
          </div>
        </div>

        {/* Delete Confirmation */}
        {confirmDelete && (
          <div className="flex flex-wrap items-center justify-between gap-3 rounded-[10px] border border-red-500/30 bg-red-500/[0.08] px-4 py-3 text-sm text-red-700 dark:text-red-300">
            <span>
              确认移除设备 <strong>{d.name}</strong> ({d.host})？将从监控列表移除。
            </span>
            <div className="flex items-center gap-2">
              <button
                onClick={() => setConfirmDelete(false)}
                className="rounded-md border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-2.5 py-1 text-[13px] font-medium text-[var(--text-primary)] hover:bg-[var(--bg-subtle)]"
              >
                取消
              </button>
              <button
                disabled={busy}
                onClick={() =>
                  void runAction(async () => {
                    await api.deleteDevice(d.id);
                    onNotify(`已移除设备 ${d.name}`);
                    onClose();
                  })
                }
                className="rounded-md bg-red-600 px-3 py-1 text-[13px] font-medium text-white hover:bg-red-700 disabled:opacity-50"
              >
                确认移除
              </button>
            </div>
          </div>
        )}

        {/* Error & Hostkey Reset Alert */}
        {(st?.error || d.last_error) && (
          <div className="rounded-[10px] border border-amber-500/35 bg-amber-500/10 p-3.5 text-sm text-amber-700 dark:text-amber-300">
            <div className="flex items-start justify-between gap-3">
              <div className="flex items-start gap-2">
                <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
                <div>
                  <div className="font-medium">{st?.error || d.last_error}</div>
                  {d.host_key_fingerprint && (
                    <div className="mt-1 font-mono text-[13px] opacity-80">已记录指纹: {d.host_key_fingerprint}</div>
                  )}
                </div>
              </div>
              {st?.errorKind === 'hostkey' && !confirmResetHostkey && (
                <button
                  onClick={() => setConfirmResetHostkey(true)}
                  className="shrink-0 rounded-md border border-amber-600/40 px-2.5 py-1 text-[13px] font-medium hover:bg-amber-500/15"
                >
                  重置指纹…
                </button>
              )}
            </div>
            {confirmResetHostkey && (
              <div className="mt-2.5 flex items-center justify-between border-t border-amber-500/25 pt-2.5">
                <span className="flex items-center gap-1.5 text-[13px]">
                  <ShieldAlert className="h-3.5 w-3.5" />
                  请确认该设备确实重装或更换过 IP，再清除旧主机指纹。
                </span>
                <div className="flex gap-2">
                  <button
                    onClick={() => setConfirmResetHostkey(false)}
                    className="rounded px-2 py-1 text-[13px] hover:bg-amber-500/15"
                  >
                    取消
                  </button>
                  <button
                    disabled={busy}
                    onClick={() =>
                      void runAction(async () => {
                        await api.resetHostkey(d.id);
                        setConfirmResetHostkey(false);
                        onNotify('已清除主机指纹，请重新验证免密');
                      })
                    }
                    className="rounded bg-amber-600 px-2.5 py-1 text-[13px] font-medium text-white hover:opacity-90"
                  >
                    确认清除指纹
                  </button>
                </div>
              </div>
            )}
          </div>
        )}

        {/* Inline One-Time Password Setup */}
        {setupOpen && (
          <div className="rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-canvas)] p-4">
            <div className="text-sm font-semibold">单次密码写入 SSH 公钥</div>
            <p className="mt-1 text-[13px] text-[var(--text-muted)]">
              密码仅用于本次写入 <code className="font-mono">~/.ssh/authorized_keys</code>，不会落盘或进入日志。
            </p>
            <div className="mt-3 grid grid-cols-1 gap-3 sm:grid-cols-3">
              <BaseSelect
                value={selectedKey}
                onValueChange={setSelectedKey}
                placeholder="自动选择或新建密钥"
                options={[
                  { value: '', label: '自动选择 / 新建默认密钥' },
                  ...keys.filter((k) => k.exists && !k.encrypted).map((k) => ({ value: k.path, label: k.name })),
                ]}
              />
              <input
                type="password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder="输入一次性的 SSH 登录密码"
                className="h-9 rounded-md border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-3 text-sm focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
              />
              <button
                disabled={busy || !password}
                onClick={() =>
                  void runAction(async () => {
                    const res = await api.installKey(d.id, selectedKey, password);
                    setPassword('');
                    setSetupOpen(false);
                    onNotify(res.message);
                  })
                }
                className="h-9 rounded-md bg-zinc-900 px-4 text-sm font-medium text-white hover:bg-zinc-800 disabled:opacity-50 dark:bg-zinc-100 dark:text-zinc-950 dark:hover:bg-white"
              >
                写入公钥并验证
              </button>
            </div>
          </div>
        )}

        {/* Offline Diagnostic Summary */}
        {(!st || !st.online) && (
          <div className="space-y-3 rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-canvas)] p-4 text-sm">
            <div className="font-semibold">连接信息与排查</div>
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
              <StatMini label="SSH 目标" value={`${d.username}@${d.host}:${d.port}`} sub={d.ssh_profile?.alias ? `Profile: ${d.ssh_profile.alias}` : '直接私钥模式'} />
              <StatMini label="免密与验证" value={d.key_installed ? '已配置免密' : '未验证'} sub={d.last_verified_at ? `验证于 ${formatRelativeTime(d.last_verified_at)}` : '尚未验证'} />
            </div>
            <div className="flex items-center justify-between rounded-md border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-3 py-2">
              <span className="flex items-center gap-1.5 font-mono text-[13px]">
                <Terminal className="h-3.5 w-3.5 text-[var(--text-muted)]" />
                npudash auth verify {d.name} --json
              </span>
              <button
                onClick={() => {
                  navigator.clipboard.writeText(`npudash auth verify ${d.name} --json`);
                  onNotify('已复制排查命令');
                }}
                className="inline-flex items-center gap-1 text-[13px] text-[var(--text-muted)] hover:text-[var(--text-primary)] hover:underline"
              >
                <Copy className="h-3 w-3" /> 复制
              </button>
            </div>
          </div>
        )}

        {/* Host Specs + Cards */}
        {st && st.online && (
          <>
            <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
              <StatMini label="NPU 型号" value={st.npuChip || st.npuName || '-'} sub={st.npuVersion ? `驱动 ${st.npuVersion}` : '-'} />
              <StatMini label="空卡 / 总卡" value={`${st.cardIdle} / ${st.cardTotal}`} sub={`我的占用 ${st.mineCards}`} />
              <StatMini label="系统内存" value={`${formatGBNumber(st.memUsedMB)} / ${formatGBNumber(st.memTotalMB)} GB`} sub={`CPU ${st.cpuCount} 核`} />
              <StatMini label="系统负载" value={`${st.load1.toFixed(2)}`} sub={`延迟 ${st.latencyMs} ms · ${st.uptime || '-'}`} />
            </div>

            {(st.cards ?? []).length > 0 && (
              <div>
                <h3 className="mb-2 text-sm font-semibold text-[var(--text-muted)]">NPU 卡明细</h3>
                <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
                  {(st.cards ?? []).map((c) => {
                    const hbmPct = c.hbmTotalMB > 0 ? Math.round((c.hbmUsedMB / c.hbmTotalMB) * 100) : 0;
                    return (
                      <div key={c.index} className="rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-canvas)] p-3">
                        <div className="flex items-center justify-between text-sm">
                          <span className="font-semibold tabular-nums">NPU #{c.index}</span>
                          <span
                            className={cn(
                              'rounded px-1.5 py-0.5 text-xs font-medium',
                              c.mine
                                ? 'bg-zinc-900 text-white dark:bg-zinc-100 dark:text-zinc-950'
                                : c.busy
                                  ? 'bg-amber-500/12 text-amber-700 dark:bg-amber-500/15 dark:text-amber-300'
                                  : 'bg-[var(--ok-bg)] text-[var(--ok-fg)]',
                            )}
                          >
                            {c.mine ? '我的' : c.busy ? '占用' : '空闲'}
                          </span>
                        </div>
                        <div className="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-[var(--bg-subtle)]">
                          <div
                            className={cn(
                              'h-full rounded-full',
                              c.mine
                                ? 'bg-zinc-900 dark:bg-zinc-100'
                                : c.busy
                                  ? 'bg-amber-500 dark:bg-amber-400'
                                  : 'bg-[var(--ok-dot)]',
                            )}
                            style={{ width: `${Math.max(4, hbmPct)}%` }}
                          />
                        </div>
                        <div className="mt-2 flex justify-between text-[13px] tabular-nums text-[var(--text-muted)]">
                          <span>HBM {hbmPct}%</span>
                          <span>AI {c.aiCorePct.toFixed(0)}%</span>
                          <span>{c.tempC.toFixed(0)}°C</span>
                        </div>
                      </div>
                    );
                  })}
                </div>
              </div>
            )}

            {(st.processes ?? []).length > 0 && (
              <div>
                <h3 className="mb-2 text-sm font-semibold text-[var(--text-muted)]">占卡进程 ({(st.processes ?? []).length})</h3>
                <div className="overflow-x-auto rounded-[10px] border border-[var(--border-hairline)]">
                  <table className="w-full text-left text-sm">
                    <thead className="border-b border-[var(--border-hairline)] bg-[var(--bg-subtle)] text-[13px] text-[var(--text-muted)]">
                      <tr>
                        <th className="px-3 py-2">卡号</th>
                        <th className="px-3 py-2">PID</th>
                        <th className="px-3 py-2">显存</th>
                        <th className="px-3 py-2">归属容器 / 宿主机</th>
                        <th className="px-3 py-2">进程名</th>
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-[var(--border-hairline)]">
                      {(st.processes ?? []).map((p, i) => (
                        <tr key={`${p.card}-${p.pid}-${i}`}>
                          <td className="px-3 py-2 tabular-nums">#{p.card}</td>
                          <td className="px-3 py-2 font-mono text-[13px] tabular-nums">{p.pid}</td>
                          <td className="px-3 py-2 tabular-nums">{p.memoryMB} MB</td>
                          <td className="px-3 py-2">
                            <span className="font-mono text-[13px]">{p.container || '-'}</span>
                            {p.mine && (
                              <span className="ml-1.5 rounded bg-zinc-900 px-1.5 py-0.5 text-xs font-medium text-white dark:bg-zinc-100 dark:text-zinc-950">
                                我的
                              </span>
                            )}
                          </td>
                          <td className="px-3 py-2 font-mono text-[13px] text-[var(--text-muted)]">{p.name}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              </div>
            )}

            {(st.disks ?? []).length > 0 && (
              <div>
                <h3 className="mb-2 text-sm font-semibold text-[var(--text-muted)]">磁盘挂载</h3>
                <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                  {(st.disks ?? []).slice(0, 6).map((disk) => (
                    <div key={disk.mount} className="rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 py-2">
                      <div className="flex items-center justify-between text-sm">
                        <span className="font-mono font-medium">{disk.mount}</span>
                        <span className="tabular-nums text-[var(--text-muted)]">
                          {disk.used} / {disk.size} ({disk.percent}%)
                        </span>
                      </div>
                      <div className="mt-1.5 h-1.5 w-full overflow-hidden rounded-full bg-[var(--bg-subtle)]">
                        <div
                          className={cn('h-full rounded-full', disk.percent >= 90 ? 'bg-red-600 dark:bg-red-400' : 'bg-zinc-500 dark:bg-zinc-400')}
                          style={{ width: `${Math.min(100, disk.percent)}%` }}
                        />
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            )}
          </>
        )}
      </div>
    </SlideDrawer>
  );
}

function StatMini({ label, value, sub }: { label: string; value: string; sub: string }) {
  return (
    <div className="rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 py-2.5">
      <div className="text-[13px] text-[var(--text-muted)]">{label}</div>
      <div className="mt-0.5 truncate text-sm font-semibold tabular-nums">{value}</div>
      <div className="mt-0.5 truncate text-xs text-[var(--text-muted)]">{sub}</div>
    </div>
  );
}

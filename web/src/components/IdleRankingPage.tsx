import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { ArrowUpDown, Copy, RefreshCw, Timer } from 'lucide-react';
import { api } from '../api';
import type { IdleRankEntry, IdleReport } from '../types';
import { cn, formatDuration, formatRelativeTime, sshCommand } from '../utils';
import { BaseSelect, StatusBadge } from './ui';

type SortKey = 'currentIdle' | 'maxIdle' | 'ratio' | 'cardIdle' | 'mine';

export function IdleRankingPage({
  refreshTick = 0,
  homeDir,
  onSelectDevice,
}: {
  refreshTick?: number;
  homeDir?: string;
  onSelectDevice: (id: string) => void;
}) {
  const [hours, setHours] = useState('168');
  const [report, setReport] = useState<IdleReport | null>(null);
  const [loading, setLoading] = useState(false);
  const [sortKey, setSortKey] = useState<SortKey>('currentIdle');
  const [sortAsc, setSortAsc] = useState(false);
  const [copiedID, setCopiedID] = useState<string | null>(null);
  const reqSeqRef = useRef(0);

  const load = useCallback(async (h: number, silent = false) => {
    const seq = ++reqSeqRef.current;
    if (!silent) {
      setLoading(true);
    }
    try {
      const data = await api.idleReport(h);
      if (seq === reqSeqRef.current) {
        setReport(data);
      }
    } finally {
      if (!silent && seq === reqSeqRef.current) {
        setLoading(false);
      }
    }
  }, []);

  useEffect(() => {
    void load(Number(hours), refreshTick > 0 && report !== null);
  }, [hours, refreshTick, load]);

  const sorted = useMemo(() => {
    const list = [...(report?.machines ?? [])];
    const num = (m: IdleRankEntry): number => {
      switch (sortKey) {
        case 'currentIdle':
          return m.currentIdleSeconds ?? -1;
        case 'maxIdle':
          return m.maxIdleSeconds;
        case 'ratio':
          return m.idleRatio;
        case 'cardIdle':
          return m.cardIdle;
        case 'mine':
          return m.mineCards;
      }
    };
    list.sort((a, b) => {
      const diff = num(a) - num(b);
      return sortAsc ? diff : -diff;
    });
    return list;
  }, [report, sortKey, sortAsc]);

  const toggleSort = (k: SortKey) => {
    if (sortKey === k) setSortAsc((v) => !v);
    else {
      setSortKey(k);
      setSortAsc(false);
    }
  };

  const copySSH = (m: IdleRankEntry) => {
    navigator.clipboard.writeText(sshCommand(m, homeDir));
    setCopiedID(m.deviceId);
    setTimeout(() => setCopiedID((cur) => (cur === m.deviceId ? null : cur)), 1500);
  };

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-4 py-3">
        <div className="flex items-center gap-2 text-sm text-[var(--text-muted)]">
          <Timer className="h-4 w-4 shrink-0 text-[var(--text-muted)]" />
          <span>我的任务与网络闪断不打断空闲统计</span>
        </div>
        <div className="flex items-center gap-2">
          <BaseSelect
            value={hours}
            onValueChange={setHours}
            options={[
              { value: '24', label: '近 24 小时' },
              { value: '72', label: '近 3 天' },
              { value: '168', label: '近 7 天' },
              { value: '720', label: '近 30 天' },
            ]}
          />
          <button
            onClick={() => void load(Number(hours))}
            disabled={loading}
            className="inline-flex h-9 items-center gap-1.5 rounded-md border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-3 text-sm font-medium whitespace-nowrap transition hover:bg-[var(--bg-subtle)] active:scale-[0.97]"
          >
            <RefreshCw className={cn('h-3.5 w-3.5', loading && 'animate-spin')} />
            刷新
          </button>
        </div>
      </div>

      <div className="overflow-hidden rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-surface)]">
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead className="border-b border-[var(--border-hairline)] bg-[var(--bg-subtle)]/70 text-[13px] font-semibold text-[var(--text-muted)]">
              <tr>
                <th className="px-4 py-3">机器</th>
                <th className="px-4 py-3">状态</th>
                <th className="cursor-pointer px-4 py-3 hover:text-[var(--text-primary)]" onClick={() => toggleSort('currentIdle')}>
                  <span className="inline-flex items-center gap-1">当前连续空闲 <ArrowUpDown className="h-3.5 w-3.5" /></span>
                </th>
                <th className="cursor-pointer px-4 py-3 hover:text-[var(--text-primary)]" onClick={() => toggleSort('maxIdle')}>
                  <span className="inline-flex items-center gap-1">窗口最长空闲 <ArrowUpDown className="h-3.5 w-3.5" /></span>
                </th>
                <th className="cursor-pointer px-4 py-3 hover:text-[var(--text-primary)]" onClick={() => toggleSort('ratio')}>
                  <span className="inline-flex items-center gap-1">空闲占比 <ArrowUpDown className="h-3.5 w-3.5" /></span>
                </th>
                <th className="cursor-pointer px-4 py-3 hover:text-[var(--text-primary)]" onClick={() => toggleSort('mine')}>
                  <span className="inline-flex items-center gap-1">我的占用 <ArrowUpDown className="h-3.5 w-3.5" /></span>
                </th>
                <th className="px-4 py-3">当前 / 上次占卡容器</th>
                <th className="px-4 py-3 text-right">SSH</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--border-hairline)]">
              {sorted.length === 0 ? (
                <tr>
                  <td colSpan={8} className="px-4 py-14 text-center text-sm text-[var(--text-muted)]">
                    暂无空闲统计数据（接入设备并巡检后自动累计）
                  </td>
                </tr>
              ) : (
                sorted.map((m) => {
                  const showHostSeparately = m.name.toLowerCase() !== m.host.toLowerCase();
                  const subParts = [
                    showHostSeparately ? m.host : '',
                    m.series || '',
                    `${m.cardIdle} / ${m.cardTotal} 空`,
                  ].filter(Boolean);
                  return (
                    <tr
                      key={m.deviceId}
                      onClick={() => onSelectDevice(m.deviceId)}
                      className="cursor-pointer transition hover:bg-[var(--bg-subtle)]/40"
                    >
                      <td className="px-4 py-3">
                        <div className="font-medium">{m.name}</div>
                        <div className="font-mono text-[13px] text-[var(--text-muted)] tabular-nums">
                          {subParts.join(' · ')}
                        </div>
                      </td>
                      <td className="px-4 py-3">
                        <StatusBadge state={m.state} />
                        {m.unreachableMiss ? (
                          <div className="mt-1 text-xs text-amber-600 dark:text-amber-400">
                            失联 {m.unreachableMiss} 次 · 上次确认 {formatRelativeTime(m.lastOkAt)}
                          </div>
                        ) : null}
                      </td>
                      <td className="px-4 py-3 font-semibold tabular-nums">
                        {m.currentIdleSeconds != null ? (
                          <span
                            className={cn(
                              'inline-flex items-center rounded px-2 py-0.5',
                              m.unreachableMiss
                                ? 'border border-dashed border-amber-500/50 text-amber-600 dark:text-amber-300'
                                : 'bg-[var(--ok-bg)] text-[var(--ok-fg)]',
                            )}
                          >
                            {formatDuration(m.currentIdleSeconds)}
                          </span>
                        ) : (
                          <span className="text-[var(--text-muted)]">-</span>
                        )}
                      </td>
                      <td className="px-4 py-3 tabular-nums">{formatDuration(m.maxIdleSeconds)}</td>
                      <td className="px-4 py-3 tabular-nums text-[var(--text-muted)]">{(m.idleRatio * 100).toFixed(0)}%</td>
                      <td className="px-4 py-3 tabular-nums">
                        {m.mineCards > 0 ? (
                          <span className="rounded bg-zinc-900 px-2 py-0.5 font-medium text-white dark:bg-zinc-100 dark:text-zinc-950">
                            {m.mineCards} 卡
                          </span>
                        ) : (
                          <span className="text-[var(--text-muted)]">0</span>
                        )}
                      </td>
                      <td className="px-4 py-3 text-[var(--text-muted)]">
                        {m.currentContainers && m.currentContainers.length > 0 ? (
                          <span className="font-mono text-[13px] text-[var(--text-primary)]">{m.currentContainers.join(', ')}</span>
                        ) : m.lastContainer ? (
                          <span className="font-mono text-[13px]">上次: {m.lastContainer}</span>
                        ) : (
                          '-'
                        )}
                      </td>
                      <td className="px-4 py-3 text-right" onClick={(e) => e.stopPropagation()}>
                        <button
                          onClick={() => copySSH(m)}
                          className="inline-flex items-center gap-1 rounded-md border border-[var(--border-hairline)] px-2.5 py-1 text-[13px] hover:bg-[var(--bg-subtle)]"
                        >
                          <Copy className="h-3 w-3" />
                          {copiedID === m.deviceId ? '已复制' : 'SSH'}
                        </button>
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  );
}

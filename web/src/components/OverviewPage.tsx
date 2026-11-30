import { useEffect, useMemo, useState } from 'react';
import { createPortal } from 'react-dom';
import {
  Activity as ActivityIcon,
  ArrowRight,
  Check,
  CheckSquare,
  Copy,
  FileSpreadsheet,
  LayoutGrid,
  List,
  Pencil,
  Plus,
  Power,
  RefreshCw,
  Search,
  Server,
  ShieldCheck,
  Square,
  Tag,
  Terminal,
  Timer,
  Trash2,
  X,
} from 'lucide-react';
import { api } from '../api';
import type { Activity, DeviceView, SSHKey } from '../types';
import {
  cn,
  collapseActivities,
  formatDuration,
  formatGBNumber,
  formatRelativeTime,
  sshCommand,
} from '../utils';
import { formatRowsToBatchText } from '../utils/batchText';
import { BaseSelect, InfoTip, ModalDialog, StatusBadge } from './ui';

type QuickFilter = 'all' | 'idle' | 'busy' | 'online' | 'offline' | 'warning' | 'disabled';
type SortMode = 'smart' | 'idle_desc' | 'idle_time_desc' | 'busy_desc' | 'name_asc';

function parseTags(group?: string): string[] {
  if (!group) return [];
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of group.split(/[,，]/)) {
    const t = part.trim();
    if (t && !seen.has(t)) {
      seen.add(t);
      out.push(t);
    }
  }
  return out;
}

function compareNatural(a: string, b: string): number {
  return a.localeCompare(b, undefined, { numeric: true, sensitivity: 'base' });
}

export function OverviewPage({
  devices,
  keys,
  activity,
  homeDir,
  onRefreshOne,
  onSelectDevice,
  onEditDevice,
  onAddDevice,
  onOpenBatch,
  onOpenIdle,
  onReload,
  onNotify,
}: {
  devices: DeviceView[];
  keys: SSHKey[];
  activity: Activity[];
  homeDir?: string;
  onRefreshOne: (id: string) => void;
  onSelectDevice: (id: string) => void;
  onEditDevice: (dv: DeviceView) => void;
  onAddDevice: () => void;
  onOpenBatch: () => void;
  onOpenIdle: () => void;
  onReload: () => void;
  onNotify: (msg: string, isError?: boolean) => void;
}) {
  const [query, setQuery] = useState('');
  const [quickFilter, setQuickFilter] = useState<QuickFilter>('all');
  const [tagFilter, setTagFilter] = useState('all');
  const [seriesFilter, setSeriesFilter] = useState('all');
  const [sortBy, setSortBy] = useState<SortMode>('smart');
  const [viewMode, setViewMode] = useState<'grid' | 'table'>('grid');
  const [copiedId, setCopiedId] = useState<string | null>(null);

  // Batch selection & modals
  const [selectedIds, setSelectedIds] = useState<Set<string>>(() => new Set());
  const [batchBusy, setBatchBusy] = useState(false);
  const [batchEditOpen, setBatchEditOpen] = useState(false);
  const [batchDeleteOpen, setBatchDeleteOpen] = useState(false);
  const [batchGroupMode, setBatchGroupMode] = useState<'keep' | 'set' | 'clear'>('keep');
  const [batchGroup, setBatchGroup] = useState('');
  const [batchUser, setBatchUser] = useState('');
  const [batchPort, setBatchPort] = useState('');
  const [batchKeyPath, setBatchKeyPath] = useState('__KEEP__');
  const [batchNotes, setBatchNotes] = useState('');

  useEffect(() => {
    const valid = new Set(devices.map((d) => d.device.id));
    setSelectedIds((prev) => {
      let changed = false;
      const next = new Set<string>();
      for (const id of prev) {
        if (valid.has(id)) next.add(id);
        else changed = true;
      }
      return changed ? next : prev;
    });
  }, [devices]);

  const stats = useMemo(() => {
    let online = 0;
    let totalCards = 0;
    let idleCards = 0;
    let mineCards = 0;
    let warnings = 0;
    for (const dv of devices) {
      const st = dv.status;
      if (st?.online) online++;
      if (st) {
        totalCards += st.cardTotal;
        idleCards += st.cardIdle;
        mineCards += st.mineCards;
        if (st.state === 'warning' || (!st.online && dv.device.enabled)) warnings++;
      } else if (!dv.device.enabled) {
        // disabled without status is not counted as error warning
      }
    }
    const onlinePct = devices.length > 0 ? Math.round((online / devices.length) * 100) : 0;
    const idlePct = totalCards > 0 ? Math.round((idleCards / totalCards) * 100) : 0;
    return { total: devices.length, online, onlinePct, totalCards, idleCards, idlePct, mineCards, warnings };
  }, [devices]);

  const quickCounts = useMemo(() => {
    const c = { all: devices.length, idle: 0, busy: 0, online: 0, offline: 0, warning: 0, disabled: 0 };
    for (const dv of devices) {
      const d = dv.device;
      const st = dv.status;
      if (!d.enabled) {
        c.disabled++;
        continue;
      }
      if (st?.online) {
        c.online++;
        if (st.cardIdle > 0) c.idle++;
        else c.busy++;
        if (st.state === 'warning') c.warning++;
      } else {
        c.offline++;
      }
    }
    return c;
  }, [devices]);

  const { allTags, hasUntagged } = useMemo(() => {
    const tagSet = new Set<string>();
    let untagged = false;
    for (const dv of devices) {
      const tags = parseTags(dv.device.group);
      if (tags.length === 0) untagged = true;
      for (const t of tags) tagSet.add(t);
    }
    return {
      allTags: Array.from(tagSet).sort(compareNatural),
      hasUntagged: untagged,
    };
  }, [devices]);

  const tagOptions = useMemo(() => {
    const opts = [{ value: 'all', label: '全部标签' }, ...allTags.map((t) => ({ value: t, label: `#${t}` }))];
    if (hasUntagged && allTags.length > 0) {
      opts.push({ value: '__untagged__', label: '未打标签' });
    }
    return opts;
  }, [allTags, hasUntagged]);

  const seriesOptions = useMemo(() => {
    const set = new Set<string>();
    for (const dv of devices) {
      if (dv.status?.npuSeries) set.add(dv.status.npuSeries);
    }
    return [
      { value: 'all', label: '全部系列' },
      ...Array.from(set)
        .sort(compareNatural)
        .map((s) => ({ value: s, label: s })),
    ];
  }, [devices]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    const list = devices.filter((dv) => {
      const d = dv.device;
      const st = dv.status;

      switch (quickFilter) {
        case 'idle':
          if (!d.enabled || !st?.online || st.cardIdle === 0) return false;
          break;
        case 'busy':
          if (!d.enabled || !st?.online || st.cardIdle > 0) return false;
          break;
        case 'online':
          if (!d.enabled || !st?.online) return false;
          break;
        case 'offline':
          if (!d.enabled || st?.online) return false;
          break;
        case 'warning':
          if (!d.enabled || st?.state !== 'warning') return false;
          break;
        case 'disabled':
          if (d.enabled) return false;
          break;
      }

      if (tagFilter === '__untagged__') {
        if (parseTags(d.group).length > 0) return false;
      } else if (tagFilter !== 'all') {
        if (!parseTags(d.group).includes(tagFilter)) return false;
      }

      if (seriesFilter !== 'all' && st?.npuSeries !== seriesFilter) return false;

      if (!q) return true;
      return (
        d.name.toLowerCase().includes(q) ||
        d.host.toLowerCase().includes(q) ||
        (d.group ?? '').toLowerCase().includes(q) ||
        (d.notes ?? '').toLowerCase().includes(q) ||
        (st?.npuChip ?? '').toLowerCase().includes(q)
      );
    });

    const tierOf = (dv: DeviceView): number => {
      if (!dv.device.enabled) return 4;
      const st = dv.status;
      if (!st?.online) return 3;
      if (st.state === 'warning') return 2;
      return st.cardIdle > 0 ? 0 : 1;
    };

    const labelOf = (dv: DeviceView) => dv.device.name || dv.device.host;

    return [...list].sort((a, b) => {
      const as = a.status;
      const bs = b.status;

      switch (sortBy) {
        case 'idle_desc': {
          const ad = (bs?.cardIdle ?? -1) - (as?.cardIdle ?? -1);
          if (ad !== 0) return ad;
          const ao = (bs?.online ? 1 : 0) - (as?.online ? 1 : 0);
          if (ao !== 0) return ao;
          const at = (bs?.idleSeconds ?? -1) - (as?.idleSeconds ?? -1);
          if (at !== 0) return at;
          return compareNatural(labelOf(a), labelOf(b));
        }
        case 'idle_time_desc': {
          const at = (bs?.idleSeconds ?? -1) - (as?.idleSeconds ?? -1);
          if (at !== 0) return at;
          const ad = (bs?.cardIdle ?? -1) - (as?.cardIdle ?? -1);
          if (ad !== 0) return ad;
          return compareNatural(labelOf(a), labelOf(b));
        }
        case 'busy_desc': {
          const aUsed = as ? Math.max(0, as.cardTotal - as.cardIdle) : -1;
          const bUsed = bs ? Math.max(0, bs.cardTotal - bs.cardIdle) : -1;
          if (bUsed !== aUsed) return bUsed - aUsed;
          const am = (bs?.mineCards ?? 0) - (as?.mineCards ?? 0);
          if (am !== 0) return am;
          return compareNatural(labelOf(a), labelOf(b));
        }
        case 'name_asc':
          return compareNatural(labelOf(a), labelOf(b));
        case 'smart':
        default: {
          const at = tierOf(a);
          const bt = tierOf(b);
          if (at !== bt) return at - bt;
          if (at === 0) {
            const idleDiff = (bs?.cardIdle ?? 0) - (as?.cardIdle ?? 0);
            if (idleDiff !== 0) return idleDiff;
            const timeDiff = (bs?.idleSeconds ?? 0) - (as?.idleSeconds ?? 0);
            if (timeDiff !== 0) return timeDiff;
          }
          if (at === 1) {
            const mineDiff = (bs?.mineCards ?? 0) - (as?.mineCards ?? 0);
            if (mineDiff !== 0) return mineDiff;
          }
          return compareNatural(labelOf(a), labelOf(b));
        }
      }
    });
  }, [devices, query, quickFilter, tagFilter, seriesFilter, sortBy]);

  const topIdle = useMemo(() => {
    return [...devices]
      .filter((dv) => dv.device.enabled && dv.status?.online && dv.status.cardIdle > 0)
      .sort(
        (a, b) =>
          (b.status?.idleSeconds ?? 0) - (a.status?.idleSeconds ?? 0) ||
          (b.status?.cardIdle ?? 0) - (a.status?.cardIdle ?? 0),
      )
      .slice(0, 5);
  }, [devices]);

  const recentActivity = useMemo(() => collapseActivities(activity).slice(0, 7), [activity]);

  const selectedDevices = useMemo(
    () => devices.filter((dv) => selectedIds.has(dv.device.id)),
    [devices, selectedIds],
  );

  const allFilteredSelected =
    filtered.length > 0 && filtered.every((dv) => selectedIds.has(dv.device.id));

  const toggleOneSelect = (id: string) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const toggleSelectAllFiltered = () => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (allFilteredSelected) {
        for (const dv of filtered) next.delete(dv.device.id);
      } else {
        for (const dv of filtered) next.add(dv.device.id);
      }
      return next;
    });
  };

  const runBatchAction = async (
    action: 'enable' | 'disable' | 'refresh' | 'verify',
    label: string,
  ) => {
    if (selectedIds.size === 0) return;
    setBatchBusy(true);
    try {
      const res = await api.batchDevices({ action, ids: Array.from(selectedIds) });
      onReload();
      onNotify(
        `${label}完成：成功 ${res.succeeded} 台${res.failed > 0 ? `，失败 ${res.failed} 台` : ''}`,
        res.failed > 0,
      );
    } catch (err) {
      onNotify(err instanceof Error ? err.message : String(err), true);
    } finally {
      setBatchBusy(false);
    }
  };

  const handleBatchUpdate = async () => {
    if (selectedIds.size === 0) return;
    const patch: {
      group?: string;
      username?: string;
      port?: number;
      keyPath?: string;
      notes?: string;
    } = {};

    if (batchGroupMode === 'clear') patch.group = '';
    else if (batchGroupMode === 'set') patch.group = batchGroup.trim();

    if (batchUser.trim() !== '') patch.username = batchUser.trim();
    if (batchPort.trim() !== '') {
      const p = Number(batchPort.trim());
      if (!Number.isInteger(p) || p < 1 || p > 65535) {
        onNotify('端口必须为 1–65535 的整数', true);
        return;
      }
      patch.port = p;
    }
    if (batchKeyPath !== '__KEEP__') patch.keyPath = batchKeyPath;
    if (batchNotes.trim() !== '') patch.notes = batchNotes.trim();

    if (Object.keys(patch).length === 0) {
      onNotify('请至少填写一项需要批量修改的字段', true);
      return;
    }

    setBatchBusy(true);
    try {
      const res = await api.batchDevices({
        action: 'update',
        ids: Array.from(selectedIds),
        patch,
      });
      setBatchEditOpen(false);
      setBatchGroupMode('keep');
      setBatchGroup('');
      setBatchUser('');
      setBatchPort('');
      setBatchKeyPath('__KEEP__');
      setBatchNotes('');
      onReload();
      onNotify(`批量编辑完成：已更新 ${res.succeeded} 台`, res.failed > 0);
    } catch (err) {
      onNotify(err instanceof Error ? err.message : String(err), true);
    } finally {
      setBatchBusy(false);
    }
  };

  const handleBatchDelete = async () => {
    if (selectedIds.size === 0) return;
    setBatchBusy(true);
    try {
      const res = await api.batchDevices({ action: 'delete', ids: Array.from(selectedIds) });
      setBatchDeleteOpen(false);
      setSelectedIds(new Set());
      onReload();
      onNotify(`已移除 ${res.succeeded} 台设备`, res.failed > 0);
    } catch (err) {
      onNotify(err instanceof Error ? err.message : String(err), true);
    } finally {
      setBatchBusy(false);
    }
  };

  const copySelectedAsText = () => {
    if (selectedDevices.length === 0) return;
    const text = formatRowsToBatchText(
      selectedDevices.map((dv) => ({
        name: dv.device.name,
        host: dv.device.host,
        port: dv.device.port,
        username: dv.device.username,
        group: dv.device.group,
      })),
      { username: 'root', port: 22, group: '', password: '' },
    );
    navigator.clipboard.writeText(text);
    onNotify(`已复制 ${selectedDevices.length} 台设备为多行批量文本`);
  };

  const copySSH = (dv: DeviceView) => {
    navigator.clipboard.writeText(sshCommand(dv.device, homeDir));
    setCopiedId(dv.device.id);
    onNotify(`已复制 SSH 命令: ${dv.device.ssh_profile?.alias || dv.device.host}`);
    setTimeout(() => setCopiedId((prev) => (prev === dv.device.id ? null : prev)), 1500);
  };

  const copyCmd = (cmd: string) => {
    navigator.clipboard.writeText(cmd);
    onNotify(`已复制: ${cmd}`);
  };

  const usableKeys = useMemo(() => keys.filter((k) => k.exists && !k.encrypted), [keys]);

  if (devices.length === 0) {
    return (
      <div className="space-y-5">
        <div className="rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-6">
          <div className="inline-flex items-center gap-1.5 rounded-full border border-[var(--ok-border)] bg-[var(--ok-bg)] px-2.5 py-0.5 text-[13px] font-medium text-[var(--ok-fg)]">
            <ShieldCheck className="h-3.5 w-3.5" />
            就绪 · 只读巡检
          </div>
          <h2 className="mt-2.5 text-lg font-semibold tracking-tight">接入你的第一批昇腾 NPU 服务器</h2>
          <p className="mt-1 text-sm text-[var(--text-muted)]">
            支持从 OpenSSH 免密导入、页面多行文本批量录入或单台添加；密码仅用于首次写入公钥，绝不落盘进配置。
          </p>

          <div className="mt-5 grid grid-cols-1 gap-4 lg:grid-cols-3">
            <div className="flex flex-col justify-between rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-canvas)] p-5">
              <div>
                <div className="flex h-8 w-8 items-center justify-center rounded-md bg-[var(--ok-bg)] text-[var(--ok-fg)]">
                  <Terminal className="h-4 w-4" />
                </div>
                <h3 className="mt-3 text-[15px] font-semibold">1. 从 ~/.ssh/config 导入</h3>
                <p className="mt-1 text-sm leading-relaxed text-[var(--text-muted)]">
                  自动读取本机 OpenSSH 主机别名、跳板机与 SSH Agent，无需输入密码，一键导入并验证免密登录。
                </p>
              </div>
              <button
                onClick={onOpenBatch}
                className="mt-5 inline-flex items-center justify-between rounded-md border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-3 py-2 text-sm font-medium transition hover:bg-[var(--bg-subtle)]"
              >
                前往 OpenSSH 导入
                <ArrowRight className="h-3.5 w-3.5" />
              </button>
            </div>

            <div className="flex flex-col justify-between rounded-[10px] border border-zinc-900/20 bg-[var(--bg-subtle)]/40 p-5 dark:border-zinc-100/20">
              <div>
                <div className="flex h-8 w-8 items-center justify-center rounded-md bg-[var(--bg-subtle)] text-[var(--text-primary)]">
                  <FileSpreadsheet className="h-4 w-4" />
                </div>
                <h3 className="mt-3 text-[15px] font-semibold">2. 页面文本批量导入（推荐）</h3>
                <p className="mt-1 text-sm leading-relaxed text-[var(--text-muted)]">
                  直接粘贴多行 IP、用户名与一次性密码（逗号或 Tab 分隔），统一写入公钥并自动清除临时密码。
                </p>
              </div>
              <button
                onClick={onOpenBatch}
                className="mt-5 inline-flex items-center justify-between rounded-md bg-zinc-900 px-3 py-2 text-sm font-medium text-white transition hover:bg-zinc-800 dark:bg-zinc-100 dark:text-zinc-950 dark:hover:bg-white"
              >
                打开批量导入
                <ArrowRight className="h-3.5 w-3.5" />
              </button>
            </div>

            <div className="flex flex-col justify-between rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-canvas)] p-5">
              <div>
                <div className="flex h-8 w-8 items-center justify-center rounded-md bg-zinc-500/10 text-[var(--text-primary)]">
                  <Server className="h-4 w-4" />
                </div>
                <h3 className="mt-3 text-[15px] font-semibold">3. 添加单台设备</h3>
                <p className="mt-1 text-sm leading-relaxed text-[var(--text-muted)]">
                  输入 IP、端口与用户名即可接入，随后可在右侧详情抽屉验证已有私钥或单次密码写入公钥。
                </p>
              </div>
              <button
                onClick={onAddDevice}
                className="mt-5 inline-flex items-center justify-between rounded-md border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-3 py-2 text-sm font-medium transition hover:bg-[var(--bg-subtle)]"
              >
                <span className="inline-flex items-center gap-1.5">
                  <Plus className="h-3.5 w-3.5" />
                  立即添加一台
                </span>
                <ArrowRight className="h-3.5 w-3.5" />
              </button>
            </div>
          </div>
        </div>

        <div className="rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
          <div className="flex items-center justify-between">
            <h3 className="text-[13px] font-semibold uppercase tracking-wider text-[var(--text-muted)]">
              CLI 与 Agent 常用指令速查
            </h3>
            <span className="text-[13px] text-[var(--text-muted)]">点击命令即可复制</span>
          </div>
          <div className="mt-3 grid grid-cols-1 gap-2.5 md:grid-cols-2 xl:grid-cols-4">
            {[
              { cmd: 'npudash device import-ssh --verify --json', desc: '免密导入 OpenSSH 主机' },
              { cmd: 'npudash idle --hours 168 --json', desc: '查看连续空闲排行' },
              { cmd: 'npudash ls --json', desc: '查看集群全量 NPU 状态' },
              { cmd: 'npudash free --cards 2 --json', desc: '查找至少 2 张空卡机器' },
            ].map((item) => (
              <button
                key={item.cmd}
                onClick={() => copyCmd(item.cmd)}
                className="flex flex-col items-start rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3.5 py-2.5 text-left transition hover:border-zinc-400 dark:hover:border-zinc-600"
              >
                <span className="font-mono text-[13px] font-medium text-[var(--text-primary)]">{item.cmd}</span>
                <span className="mt-1 text-[13px] text-[var(--text-muted)]">{item.desc}</span>
              </button>
            ))}
          </div>
        </div>
      </div>
    );
  }

  const quickTabs: Array<{ id: QuickFilter; label: string; count: number; showZero?: boolean }> = [
    { id: 'all', label: '全部', count: quickCounts.all, showZero: true },
    { id: 'idle', label: '有空卡', count: quickCounts.idle, showZero: true },
    { id: 'busy', label: '非空闲', count: quickCounts.busy, showZero: true },
    { id: 'online', label: '在线', count: quickCounts.online, showZero: true },
    { id: 'offline', label: '离线', count: quickCounts.offline, showZero: true },
    { id: 'warning', label: '告警', count: quickCounts.warning },
    { id: 'disabled', label: '已停用', count: quickCounts.disabled },
  ];

  return (
    <div className="space-y-4 pb-20">
      {/* Clean 4-column Hairline KPI Strip */}
      <div className="grid grid-cols-2 divide-y divide-[var(--border-hairline)] overflow-hidden rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-surface)] lg:grid-cols-4 lg:divide-x lg:divide-y-0">
        <div className="px-4 py-3.5">
          <div className="text-[13px] font-medium text-[var(--text-muted)]">在线节点</div>
          <div className="mt-1 flex items-baseline gap-1.5 tabular-nums">
            <span className="text-[28px] leading-tight font-semibold tracking-tight">{stats.online}</span>
            <span className="text-sm text-[var(--text-muted)]">/ {stats.total} 台</span>
          </div>
          <div className="mt-1 text-[13px] tabular-nums text-[var(--text-muted)]">在线率 {stats.onlinePct}%</div>
        </div>

        <div className="px-4 py-3.5">
          <div className="text-[13px] font-medium text-[var(--text-muted)]">空闲 NPU 算力</div>
          <div className="mt-1 flex items-baseline gap-1.5 tabular-nums">
            <span
              className={cn(
                'text-[28px] leading-tight font-semibold tracking-tight',
                stats.idleCards > 0 ? 'text-[var(--ok-fg)]' : 'text-[var(--text-muted)]',
              )}
            >
              {stats.idleCards}
            </span>
            <span className="text-sm text-[var(--text-muted)]">/ {stats.totalCards} 张</span>
          </div>
          <div className="mt-2 h-1 w-full overflow-hidden rounded-full bg-[var(--bg-subtle)]">
            <div
              className={cn(
                'h-full rounded-full transition-[width] duration-500 ease-out',
                stats.idleCards > 0 ? 'bg-[var(--ok-dot)]' : 'bg-transparent',
              )}
              style={{ width: `${stats.idlePct}%` }}
            />
          </div>
        </div>

        <div className="px-4 py-3.5">
          <div className="text-[13px] font-medium text-[var(--text-muted)]">我的占用</div>
          <div className="mt-1 flex items-baseline gap-1.5 tabular-nums">
            <span
              className={cn(
                'text-[28px] leading-tight font-semibold tracking-tight',
                stats.mineCards > 0 ? 'text-[var(--text-primary)]' : 'text-[var(--text-muted)]',
              )}
            >
              {stats.mineCards}
            </span>
            <span className="text-sm text-[var(--text-muted)]">张卡</span>
          </div>
          <div className="mt-1 text-[13px] text-[var(--text-muted)]">自己占用不打断空闲统计</div>
        </div>

        <div className="px-4 py-3.5">
          <div className="text-[13px] font-medium text-[var(--text-muted)]">告警 / 离线</div>
          <div className="mt-1 flex items-baseline gap-1.5 tabular-nums">
            <span
              className={cn(
                'text-[28px] leading-tight font-semibold tracking-tight',
                stats.warnings > 0 ? 'text-red-600 dark:text-red-400' : 'text-[var(--text-muted)]',
              )}
            >
              {stats.warnings}
            </span>
            <span className="text-sm text-[var(--text-muted)]">个节点</span>
          </div>
          <div className="mt-1 text-[13px] text-[var(--text-muted)]">含连接中断或硬件告警</div>
        </div>
      </div>

      {/* Main 2-column Workspace */}
      <div className="grid grid-cols-1 gap-4 xl:grid-cols-[minmax(0,1fr)_300px] 2xl:grid-cols-[minmax(0,1fr)_328px]">
        <div className="min-w-0 space-y-3.5">
          {/* 2-Row Filter & Sort Toolbar */}
          <div className="rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-surface)]">
            <div className="flex flex-wrap items-center justify-between gap-1.5 p-2.5">
              <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
                <div className="relative min-w-[110px] flex-1 max-w-[260px]">
                  <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[var(--text-muted)]" />
                  <input
                    value={query}
                    onChange={(e) => setQuery(e.target.value)}
                    placeholder="搜索名称、IP、标签、芯片..."
                    className="h-9 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] pl-8 pr-2.5 text-sm placeholder:text-[var(--text-muted)] focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
                  />
                </div>
                <BaseSelect value={tagFilter} onValueChange={setTagFilter} options={tagOptions} />
                <BaseSelect value={seriesFilter} onValueChange={setSeriesFilter} options={seriesOptions} />
                <BaseSelect
                  value={sortBy}
                  onValueChange={(v) => setSortBy(v as SortMode)}
                  options={[
                    { value: 'smart', label: '推荐排序' },
                    { value: 'idle_desc', label: '空卡最多' },
                    { value: 'idle_time_desc', label: '空闲最久' },
                    { value: 'busy_desc', label: '占用最高' },
                    { value: 'name_asc', label: '名称 / IP 升序' },
                  ]}
                />
              </div>

              <div className="flex items-center gap-2">
                <div className="mr-0.5 hidden items-center gap-2.5 text-[13px] text-[var(--text-muted)] sm:inline-flex">
                  <span className="inline-flex items-center gap-1.5">
                    <span className="h-2 w-2 rounded-[2px] bg-[var(--ok-dot)]" />
                    空闲
                  </span>
                  <span className="inline-flex items-center gap-1.5">
                    <span className="h-2 w-2 rounded-[2px] bg-amber-500" />
                    占用
                  </span>
                  <span className="inline-flex items-center gap-1.5">
                    <span className="h-2 w-2 rounded-[2px] bg-zinc-900 dark:bg-zinc-100" />
                    我的
                  </span>
                </div>
                <span className="text-[13px] tabular-nums text-[var(--text-muted)]">{filtered.length} 台</span>
                <div className="inline-flex rounded-md border border-[var(--border-hairline)] bg-[var(--bg-subtle)] p-0.5">
                  <button
                    onClick={() => setViewMode('grid')}
                    className={cn(
                      'rounded p-1.5 text-[var(--text-muted)] transition',
                      viewMode === 'grid' && 'bg-[var(--bg-surface)] text-[var(--text-primary)] shadow-2xs',
                    )}
                    title="卡片视图"
                  >
                    <LayoutGrid className="h-3.5 w-3.5" />
                  </button>
                  <button
                    onClick={() => setViewMode('table')}
                    className={cn(
                      'rounded p-1.5 text-[var(--text-muted)] transition',
                      viewMode === 'table' && 'bg-[var(--bg-surface)] text-[var(--text-primary)] shadow-2xs',
                    )}
                    title="表格视图"
                  >
                    <List className="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>
            </div>

            {/* Row 2: Quick State Pills, Tag Pills & Select-All */}
            <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--border-hairline)] bg-[var(--bg-subtle)]/35 px-2.5 py-2">
              <div className="flex flex-wrap items-center gap-1.5">
                {quickTabs
                  .filter((t) => t.showZero || t.count > 0)
                  .map((t) => {
                    const active = quickFilter === t.id;
                    return (
                      <button
                        key={t.id}
                        onClick={() => setQuickFilter(t.id)}
                        className={cn(
                          'inline-flex h-8 items-center gap-1 rounded-md px-2.5 text-[13px] font-medium whitespace-nowrap transition active:scale-[0.97]',
                          active
                            ? 'bg-zinc-900 text-white dark:bg-zinc-100 dark:text-zinc-950'
                            : 'text-[var(--text-muted)] hover:bg-[var(--bg-subtle)] hover:text-[var(--text-primary)]',
                        )}
                      >
                        <span>{t.label}</span>
                        <span className={cn('tabular-nums', active ? 'opacity-80' : 'text-[var(--text-muted)]/80')}>
                          {t.count}
                        </span>
                      </button>
                    );
                  })}

                {allTags.length > 0 && (
                  <>
                    <span className="mx-1 h-3.5 w-px bg-[var(--border-hairline)]" />
                    {allTags.slice(0, 8).map((tag) => {
                      const active = tagFilter === tag;
                      return (
                        <button
                          key={tag}
                          onClick={() => setTagFilter(active ? 'all' : tag)}
                          className={cn(
                            'inline-flex h-8 items-center gap-1 rounded-md border px-2 text-[13px] font-medium whitespace-nowrap transition active:scale-[0.97]',
                            active
                              ? 'border-zinc-900 bg-zinc-900 text-white dark:border-zinc-100 dark:bg-zinc-100 dark:text-zinc-950'
                              : 'border-[var(--border-hairline)] bg-[var(--bg-surface)] text-[var(--text-muted)] hover:text-[var(--text-primary)]',
                          )}
                        >
                          <Tag className="h-3 w-3" />
                          {tag}
                        </button>
                      );
                    })}
                  </>
                )}
              </div>

              {filtered.length > 0 && (
                <button
                  onClick={toggleSelectAllFiltered}
                  className={cn(
                    'inline-flex h-8 items-center gap-1.5 rounded-md border px-2.5 text-[13px] font-medium whitespace-nowrap transition',
                    allFilteredSelected
                      ? 'border-zinc-900 bg-zinc-900 text-white dark:border-zinc-100 dark:bg-zinc-100 dark:text-zinc-950'
                      : 'border-[var(--border-hairline)] bg-[var(--bg-surface)] text-[var(--text-muted)] hover:text-[var(--text-primary)]',
                  )}
                >
                  {allFilteredSelected ? <CheckSquare className="h-3.5 w-3.5" /> : <Square className="h-3.5 w-3.5" />}
                  {allFilteredSelected ? '取消全选' : '全选当前'}
                </button>
              )}
            </div>
          </div>

          {/* Grid or Table */}
          {filtered.length === 0 ? (
            <div className="rounded-[10px] border border-dashed border-[var(--border-hairline)] bg-[var(--bg-surface)] py-16 text-center text-sm text-[var(--text-muted)]">
              没有符合当前筛选条件的设备
            </div>
          ) : viewMode === 'grid' ? (
            <div key="grid" className="animate-page-enter grid grid-cols-1 gap-3 md:grid-cols-2 2xl:grid-cols-3">
              {filtered.map((dv, idx) => {
                const d = dv.device;
                const st = dv.status;
                const cards = st?.cards ?? [];
                const curState = !d.enabled ? 'disabled' : (st?.state ?? d.last_state ?? 'offline');
                const isOnline = d.enabled && Boolean(st?.online);
                const hasIdle = isOnline && (st?.cardIdle ?? 0) > 0;
                const isSelected = selectedIds.has(d.id);
                const tags = parseTags(d.group);

                return (
                  <div
                    key={d.id}
                    onClick={() => onSelectDevice(d.id)}
                    style={{ animationDelay: `${Math.min(idx, 9) * 28}ms` }}
                    className={cn(
                      'animate-card-enter group relative flex cursor-pointer flex-col justify-between rounded-[10px] border p-4 transition-all duration-200 ease-out hover:-translate-y-0.5 hover:shadow-md',
                      isSelected
                        ? 'border-zinc-500/70 bg-zinc-50/90 ring-2 ring-zinc-900/[0.08] dark:border-zinc-400/65 dark:bg-zinc-800/75 dark:ring-zinc-100/[0.12]'
                        : 'border-[var(--border-hairline)] bg-[var(--bg-surface)] hover:border-zinc-400 dark:hover:border-zinc-600',
                      (!d.enabled || !isOnline) && !isSelected && 'opacity-90',
                    )}
                  >
                    <div>
                      <div className="flex items-start justify-between gap-2">
                        <div className="flex min-w-0 items-start gap-2.5">
                          <button
                            type="button"
                            onMouseDown={(e) => e.stopPropagation()}
                            onClick={(e) => {
                              e.stopPropagation();
                              toggleOneSelect(d.id);
                            }}
                            title={isSelected ? '取消勾选' : '勾选此设备'}
                            className={cn(
                              'mt-0.5 flex h-4 w-4 shrink-0 items-center justify-center rounded border transition',
                              isSelected
                                ? 'border-zinc-900 bg-zinc-900 text-white dark:border-zinc-100 dark:bg-zinc-100 dark:text-zinc-950'
                                : selectedIds.size > 0
                                  ? 'border-zinc-400 bg-[var(--bg-canvas)] text-transparent hover:border-zinc-600 dark:border-zinc-600'
                                  : 'border-zinc-300 bg-[var(--bg-canvas)] text-transparent opacity-0 group-hover:opacity-100 dark:border-zinc-600',
                            )}
                          >
                            <Check className="h-3 w-3 stroke-[2.5]" />
                          </button>

                          <div className="min-w-0">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span className="truncate text-[15px] font-semibold tracking-tight">{d.name}</span>
                              {tags.map((t) => (
                                <button
                                  key={t}
                                  type="button"
                                  onClick={(e) => {
                                    e.stopPropagation();
                                    setTagFilter(tagFilter === t ? 'all' : t);
                                  }}
                                  className="rounded bg-[var(--bg-subtle)] px-1.5 py-0.5 text-xs font-medium text-[var(--text-muted)] transition hover:text-[var(--text-primary)]"
                                >
                                  #{t}
                                </button>
                              ))}
                            </div>
                            <div className="mt-0.5 flex items-center gap-1.5 font-mono text-[13px] text-[var(--text-muted)] tabular-nums">
                              <span className="truncate">{d.username}@{d.host}:{d.port}</span>
                              {isOnline && d.key_installed && (
                                <InfoTip text="SSH 免密已验证">
                                  <ShieldCheck className="h-3.5 w-3.5 shrink-0 text-[var(--ok-fg)]" />
                                </InfoTip>
                              )}
                            </div>
                          </div>
                        </div>
                        <StatusBadge state={curState} />
                      </div>

                      {!d.enabled ? (
                        <div className="mt-3 flex items-center gap-2 rounded-md border border-[var(--border-hairline)] bg-[var(--bg-subtle)]/50 px-2.5 py-2 text-[13px] text-[var(--text-muted)]">
                          <span>已停用定时巡检</span>
                        </div>
                      ) : st && cards.length > 0 ? (
                        <div className="mt-3.5 space-y-2">
                          <div className="flex items-center justify-between text-sm">
                            <span className="font-medium text-[var(--text-primary)]">
                              {st.npuChip || st.npuName || 'Ascend NPU'}{' '}
                              {st.npuSeries && <span className="text-[var(--text-muted)]">({st.npuSeries})</span>}
                            </span>
                            <span
                              className={cn(
                                'font-semibold tabular-nums',
                                hasIdle ? 'text-[var(--ok-fg)]' : 'text-[var(--text-muted)]',
                              )}
                            >
                              {st.cardIdle} / {st.cardTotal} 空闲
                            </span>
                          </div>
                          <div className="grid grid-cols-8 gap-1.5">
                            {cards.map((card) => {
                              const hbmPct =
                                card.hbmTotalMB > 0
                                  ? Math.min(100, Math.round((card.hbmUsedMB / card.hbmTotalMB) * 100))
                                  : 0;
                              return (
                                <InfoTip
                                  key={card.index}
                                  triggerClassName="block w-full"
                                  text={`卡 #${card.index} · ${card.mine ? '我的占用' : card.busy ? '占用中' : '空闲可用'} · AI Core ${card.aiCorePct.toFixed(0)}% · HBM ${hbmPct}% · ${card.tempC.toFixed(0)}°C`}
                                >
                                  <div
                                    className={cn(
                                      'relative flex h-8 w-full items-center justify-center overflow-hidden rounded-[5px] border text-xs font-semibold tabular-nums transition-all duration-150 ease-out hover:z-10 hover:scale-[1.08] hover:shadow-xs',
                                      card.mine
                                        ? 'border-zinc-900 bg-zinc-900 text-white dark:border-zinc-100 dark:bg-zinc-100 dark:text-zinc-950'
                                        : card.busy
                                          ? 'border-amber-500/35 bg-amber-500/12 text-amber-900 dark:border-amber-500/35 dark:bg-amber-500/15 dark:text-amber-200'
                                          : 'border-[var(--ok-border)] bg-[var(--ok-bg)] text-[var(--ok-fg)]',
                                    )}
                                  >
                                    <span className="relative z-10 leading-none">{card.index}</span>
                                    {card.busy && (
                                      <div className="absolute inset-x-0 bottom-0 h-1 bg-black/[0.08] dark:bg-white/[0.08]">
                                        <div
                                          className={cn(
                                            'h-full transition-[width] duration-500 ease-out',
                                            card.mine ? 'bg-white/40 dark:bg-zinc-950/35' : 'bg-amber-500 dark:bg-amber-400',
                                          )}
                                          style={{ width: `${Math.max(15, hbmPct)}%` }}
                                        />
                                      </div>
                                    )}
                                  </div>
                                </InfoTip>
                              );
                            })}
                          </div>
                        </div>
                      ) : (
                        <div className="mt-3 flex items-center gap-2 rounded-md border border-[var(--border-hairline)] bg-[var(--bg-subtle)]/70 px-2.5 py-2 text-[13px] text-[var(--text-muted)]">
                          <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-red-500/80" />
                          <span className="truncate">{st?.error || d.last_error || '等待巡检采集 NPU 状态...'}</span>
                        </div>
                      )}
                    </div>

                    <div className="mt-3.5 flex items-center justify-between border-t border-[var(--border-hairline)] pt-2 text-[13px] text-[var(--text-muted)]">
                      <div className="flex items-center gap-2 tabular-nums">
                        {d.enabled && st?.idleSeconds !== undefined && st.idleSeconds > 0 ? (
                          <span
                            className={cn(
                              'inline-flex items-center gap-1 rounded px-1.5 py-0.5 font-medium',
                              st.idleUnreachableMiss
                                ? 'border border-dashed border-amber-500/50 text-amber-600 dark:text-amber-300'
                                : 'bg-[var(--ok-bg)] text-[var(--ok-fg)]',
                            )}
                          >
                            空闲 {formatDuration(st.idleSeconds)}
                            {st.idleUnreachableMiss ? ` (?${st.idleUnreachableMiss})` : ''}
                          </span>
                        ) : (
                          <span>{formatRelativeTime(st?.checkedAt ?? d.last_seen_at)}</span>
                        )}
                        {d.enabled && st && st.memTotalMB > 0 && (
                          <span>
                            · 内存 {formatGBNumber(st.memUsedMB)} / {formatGBNumber(st.memTotalMB)} GB
                          </span>
                        )}
                      </div>
                      <div className="flex items-center gap-0.5" onClick={(e) => e.stopPropagation()}>
                        <button
                          onClick={() => onEditDevice(dv)}
                          className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-subtle)] hover:text-[var(--text-primary)]"
                          title="编辑设备"
                        >
                          <Pencil className="h-3.5 w-3.5" />
                        </button>
                        <button
                          onClick={() => copySSH(dv)}
                          className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-subtle)] hover:text-[var(--text-primary)]"
                          title="复制 SSH 命令"
                        >
                          {copiedId === d.id ? (
                            <Terminal className="h-3.5 w-3.5 text-[var(--ok-fg)]" />
                          ) : (
                            <Copy className="h-3.5 w-3.5" />
                          )}
                        </button>
                        <button
                          onClick={() => onRefreshOne(d.id)}
                          className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-subtle)] hover:text-[var(--text-primary)]"
                          title="立即巡检此设备"
                        >
                          <RefreshCw className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    </div>
                  </div>
                );
              })}
            </div>
          ) : (
            <div key="table" className="animate-page-enter overflow-hidden rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-surface)]">
              <div className="overflow-x-auto">
                <table className="w-full text-left text-sm">
                  <thead className="border-b border-[var(--border-hairline)] bg-[var(--bg-subtle)]/70 text-[13px] font-semibold uppercase tracking-wide text-[var(--text-muted)]">
                    <tr>
                      <th className="w-10 px-3 py-2.5">
                        <input
                          type="checkbox"
                          checked={allFilteredSelected}
                          onChange={toggleSelectAllFiltered}
                          title="全选当前筛选结果"
                          className="h-3.5 w-3.5 cursor-pointer accent-zinc-900 dark:accent-zinc-100"
                        />
                      </th>
                      <th className="px-3 py-2.5">设备</th>
                      <th className="px-3 py-2.5">状态</th>
                      <th className="px-3 py-2.5">型号 / 系列</th>
                      <th className="px-3 py-2.5">空闲 / 总卡</th>
                      <th className="px-3 py-2.5">连续空闲</th>
                      <th className="px-3 py-2.5">内存 / 负载</th>
                      <th className="px-4 py-2.5 text-right">操作</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-[var(--border-hairline)]">
                    {filtered.map((dv) => {
                      const d = dv.device;
                      const st = dv.status;
                      const curState = !d.enabled ? 'disabled' : (st?.state ?? d.last_state ?? 'offline');
                      const tags = parseTags(d.group);
                      return (
                        <tr
                          key={d.id}
                          onClick={() => onSelectDevice(d.id)}
                          className={cn(
                            'cursor-pointer transition hover:bg-[var(--bg-subtle)]/50',
                            selectedIds.has(d.id) && 'bg-zinc-100/80 dark:bg-zinc-800/65',
                          )}
                        >
                          <td className="px-3 py-2.5" onClick={(e) => e.stopPropagation()}>
                            <input
                              type="checkbox"
                              checked={selectedIds.has(d.id)}
                              onChange={() => toggleOneSelect(d.id)}
                              className="h-3.5 w-3.5 cursor-pointer accent-zinc-900 dark:accent-zinc-100"
                            />
                          </td>
                          <td className="px-3 py-2.5">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span className="font-medium">{d.name}</span>
                              {tags.map((t) => (
                                <span
                                  key={t}
                                  className="rounded bg-[var(--bg-subtle)] px-1.5 py-0.5 text-xs text-[var(--text-muted)]"
                                >
                                  #{t}
                                </span>
                              ))}
                            </div>
                            <div className="font-mono text-[13px] text-[var(--text-muted)] tabular-nums">
                              {d.username}@{d.host}:{d.port}
                            </div>
                          </td>
                          <td className="px-3 py-2.5">
                            <StatusBadge state={curState} />
                          </td>
                          <td className="px-3 py-2.5 text-[var(--text-muted)]">
                            {st?.npuChip || '-'} {st?.npuSeries ? `(${st.npuSeries})` : ''}
                          </td>
                          <td className="px-3 py-2.5 font-semibold tabular-nums">
                            {st ? (
                              <span
                                className={
                                  st.cardIdle > 0 ? 'text-[var(--ok-fg)]' : 'text-[var(--text-muted)]'
                                }
                              >
                                {st.cardIdle} / {st.cardTotal}
                              </span>
                            ) : (
                              '-'
                            )}
                          </td>
                          <td className="px-3 py-2.5 tabular-nums text-[var(--text-muted)]">
                            {st?.idleSeconds ? formatDuration(st.idleSeconds) : '-'}
                          </td>
                          <td className="px-3 py-2.5 tabular-nums text-[var(--text-muted)]">
                            {st && st.memTotalMB > 0
                              ? `${formatGBNumber(st.memUsedMB)} / ${formatGBNumber(st.memTotalMB)} GB · ${st.load1.toFixed(1)}`
                              : '-'}
                          </td>
                          <td className="space-x-1.5 px-4 py-2.5 text-right whitespace-nowrap" onClick={(e) => e.stopPropagation()}>
                            <button
                              onClick={() => onEditDevice(dv)}
                              className="rounded-md border border-[var(--border-hairline)] px-2.5 py-1 text-[13px] font-medium hover:bg-[var(--bg-subtle)]"
                            >
                              编辑
                            </button>
                            <button
                              onClick={() => onRefreshOne(d.id)}
                              className="rounded-md border border-[var(--border-hairline)] px-2.5 py-1 text-[13px] font-medium hover:bg-[var(--bg-subtle)]"
                            >
                              刷新
                            </button>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            </div>
          )}
        </div>

        {/* Right Contextual Rail */}
        <aside className="space-y-4">
          <div className="rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
            <div className="flex items-center justify-between">
              <h3 className="flex items-center gap-1.5 text-sm font-semibold">
                <Timer className="h-4 w-4 text-[var(--text-muted)]" />
                当前可用空卡 Top 5
              </h3>
              <button
                onClick={onOpenIdle}
                className="text-[13px] font-medium text-[var(--text-muted)] transition hover:text-[var(--text-primary)]"
              >
                完整排行
              </button>
            </div>
            <div className="mt-3 space-y-2">
              {topIdle.length === 0 ? (
                <div className="rounded-md bg-[var(--bg-canvas)] px-3 py-4 text-center text-[13px] text-[var(--text-muted)]">
                  暂无在线空闲节点
                </div>
              ) : (
                topIdle.map((dv) => (
                  <button
                    key={dv.device.id}
                    onClick={() => onSelectDevice(dv.device.id)}
                    className="flex w-full items-center justify-between rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 py-2 text-left text-sm transition-all duration-150 hover:translate-x-0.5 hover:border-zinc-400 dark:hover:border-zinc-600"
                  >
                    <div className="min-w-0">
                      <div className="truncate font-medium">{dv.device.name}</div>
                      <div className="truncate font-mono text-[13px] text-[var(--text-muted)]">
                        {dv.status?.npuSeries || dv.device.host}
                      </div>
                    </div>
                    <div className="shrink-0 text-right tabular-nums">
                      <div className="font-semibold text-[var(--ok-fg)]">
                        {dv.status?.cardIdle} / {dv.status?.cardTotal} 空
                      </div>
                      <div className="text-[13px] text-[var(--text-muted)]">
                        {dv.status?.idleSeconds ? formatDuration(dv.status.idleSeconds) : '在线'}
                      </div>
                    </div>
                  </button>
                ))
              )}
            </div>
          </div>

          <div className="rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
            <h3 className="flex items-center gap-1.5 text-sm font-semibold">
              <ActivityIcon className="h-4 w-4 text-[var(--text-muted)]" />
              最近活动
            </h3>
            <div className="mt-3 space-y-2.5">
              {recentActivity.length === 0 ? (
                <div className="rounded-md bg-[var(--bg-canvas)] px-3 py-4 text-center text-[13px] text-[var(--text-muted)]">
                  暂无状态变更记录
                </div>
              ) : (
                recentActivity.map((ev) => (
                  <div key={ev.id} className="border-l-2 border-[var(--border-hairline)] pl-2.5 text-[13px]">
                    <div className="flex items-center justify-between gap-2 font-medium text-[var(--text-primary)]">
                      <span className="truncate">
                        {ev.deviceName ? `${ev.deviceName} · ` : ''}
                        {ev.message}
                      </span>
                      {ev.count > 1 && (
                        <span className="shrink-0 rounded bg-[var(--bg-subtle)] px-1.5 py-0.5 text-xs tabular-nums text-[var(--text-muted)]">
                          ×{ev.count}
                        </span>
                      )}
                    </div>
                    <div className="mt-0.5 text-xs text-[var(--text-muted)]">{formatRelativeTime(ev.time)}</div>
                  </div>
                ))
              )}
            </div>
          </div>
        </aside>
      </div>

      {/* Batch Edit Modal */}
      <ModalDialog
        open={batchEditOpen}
        onOpenChange={setBatchEditOpen}
        title={`批量编辑 ${selectedDevices.length} 台设备`}
        description="只填写需要统一修改的字段，留空字段将保留每台设备原有设置"
        maxWidth="max-w-lg"
      >
        <div className="space-y-3 text-sm">
          <div>
            <div className="flex items-center justify-between">
              <label className="font-medium text-[var(--text-primary)]">标签 / 分组</label>
              <div className="inline-flex rounded-md border border-[var(--border-hairline)] bg-[var(--bg-subtle)] p-0.5 text-[13px]">
                {(
                  [
                    ['keep', '保持不变'],
                    ['set', '设为指定标签'],
                    ['clear', '清空标签'],
                  ] as const
                ).map(([m, label]) => (
                  <button
                    key={m}
                    type="button"
                    onClick={() => setBatchGroupMode(m)}
                    className={cn(
                      'rounded px-2 py-0.5 font-medium transition',
                      batchGroupMode === m
                        ? 'bg-[var(--bg-surface)] text-[var(--text-primary)] shadow-2xs'
                        : 'text-[var(--text-muted)]',
                    )}
                  >
                    {label}
                  </button>
                ))}
              </div>
            </div>
            {batchGroupMode === 'set' && (
              <input
                value={batchGroup}
                onChange={(e) => setBatchGroup(e.target.value)}
                placeholder="例如 train, a3（逗号分隔）"
                className="mt-1.5 h-9 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 text-sm focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
              />
            )}
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label className="font-medium text-[var(--text-primary)]">用户名（留空不改）</label>
              <input
                value={batchUser}
                onChange={(e) => setBatchUser(e.target.value)}
                placeholder="例如 ubuntu"
                className="mt-1 h-9 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 text-sm focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
              />
            </div>
            <div>
              <label className="font-medium text-[var(--text-primary)]">端口（留空不改）</label>
              <input
                type="number"
                min={1}
                max={65535}
                value={batchPort}
                onChange={(e) => setBatchPort(e.target.value)}
                placeholder="例如 22"
                className="mt-1 h-9 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 text-sm tabular-nums focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
              />
            </div>
          </div>

          <div>
            <label className="font-medium text-[var(--text-primary)]">SSH 私钥</label>
            <div className="mt-1">
              <BaseSelect
                className="w-full"
                value={batchKeyPath}
                onValueChange={setBatchKeyPath}
                options={[
                  { value: '__KEEP__', label: '保持各设备原私钥不变' },
                  { value: '', label: '清除指定（改用全局默认）' },
                  ...usableKeys.map((k) => ({ value: k.path, label: k.name })),
                ]}
              />
            </div>
          </div>

          <div>
            <label className="font-medium text-[var(--text-primary)]">备注（留空不改）</label>
            <input
              value={batchNotes}
              onChange={(e) => setBatchNotes(e.target.value)}
              placeholder="统一覆盖备注"
              className="mt-1 h-9 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 text-sm focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
            />
          </div>
        </div>

        <div className="mt-5 flex justify-end gap-2">
          <button
            onClick={() => setBatchEditOpen(false)}
            className="rounded-md border border-[var(--border-hairline)] px-3.5 py-1.5 text-sm font-medium text-[var(--text-muted)] hover:bg-[var(--bg-subtle)]"
          >
            取消
          </button>
          <button
            disabled={batchBusy}
            onClick={() => void handleBatchUpdate()}
            className="rounded-md bg-zinc-900 px-4 py-1.5 text-sm font-medium text-white hover:bg-zinc-800 disabled:opacity-50 dark:bg-zinc-100 dark:text-zinc-950 dark:hover:bg-white"
          >
            {batchBusy ? '保存中...' : '应用批量修改'}
          </button>
        </div>
      </ModalDialog>

      {/* Batch Delete Confirmation Modal */}
      <ModalDialog
        open={batchDeleteOpen}
        onOpenChange={setBatchDeleteOpen}
        title={`确认批量删除 ${selectedDevices.length} 台设备`}
        description="移除后将不再定时巡检这些机器，不影响远端服务器本身或本机 SSH 密钥。"
        maxWidth="max-w-md"
      >
        <div className="max-h-48 space-y-1.5 overflow-y-auto rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] p-3 text-[13px]">
          {selectedDevices.map((dv) => (
            <div key={dv.device.id} className="flex items-center justify-between gap-2">
              <span className="truncate font-medium">{dv.device.name}</span>
              <span className="shrink-0 font-mono text-[var(--text-muted)]">{dv.device.host}:{dv.device.port}</span>
            </div>
          ))}
        </div>
        <div className="mt-5 flex justify-end gap-2">
          <button
            onClick={() => setBatchDeleteOpen(false)}
            className="rounded-md border border-[var(--border-hairline)] px-3.5 py-1.5 text-sm font-medium text-[var(--text-muted)] hover:bg-[var(--bg-subtle)]"
          >
            取消
          </button>
          <button
            disabled={batchBusy}
            onClick={() => void handleBatchDelete()}
            className="rounded-md bg-red-600 px-4 py-1.5 text-sm font-medium text-white hover:bg-red-700 disabled:opacity-50"
          >
            {batchBusy ? '删除中...' : '确认全部删除'}
          </button>
        </div>
      </ModalDialog>

      {/* Bottom Floating Batch Action Dock (portaled to body for true viewport fixed positioning) */}
      {selectedDevices.length > 0 &&
        createPortal(
          <div className="pointer-events-none fixed inset-x-0 bottom-6 z-40 flex justify-center px-4">
            <div
              data-testid="batch-action-dock"
              className="animate-dock-in pointer-events-auto flex max-w-full flex-wrap items-center gap-3 rounded-xl border border-zinc-900/15 bg-[var(--bg-surface)]/95 px-4 py-2.5 shadow-2xl shadow-zinc-950/15 backdrop-blur-md dark:border-zinc-100/15 dark:shadow-black/50"
            >
              <div className="flex items-center gap-2 text-[13px]">
                <span className="font-semibold tabular-nums text-[var(--text-primary)]">
                  已选 {selectedDevices.length} 台
                </span>
                <button
                  onClick={() => setSelectedIds(new Set())}
                  className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-[var(--text-muted)] transition hover:bg-[var(--bg-subtle)] hover:text-[var(--text-primary)] active:scale-[0.97]"
                >
                  <X className="h-3.5 w-3.5" />
                  取消选择
                </button>
              </div>

              <span className="hidden h-4 w-px bg-[var(--border-hairline)] sm:inline-block" />

              <div className="flex flex-wrap items-center gap-1.5">
                <button
                  disabled={batchBusy}
                  onClick={() => setBatchEditOpen(true)}
                  className="inline-flex h-8 items-center gap-1.5 rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-2.5 text-[13px] font-medium transition hover:bg-[var(--bg-subtle)] active:scale-[0.97] disabled:opacity-50"
                >
                  <Pencil className="h-3.5 w-3.5" />
                  批量编辑
                </button>
                <button
                  disabled={batchBusy}
                  onClick={() => void runBatchAction('enable', '批量启用')}
                  className="inline-flex h-8 items-center gap-1.5 rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-2.5 text-[13px] font-medium transition hover:bg-[var(--bg-subtle)] active:scale-[0.97] disabled:opacity-50"
                >
                  <Power className="h-3.5 w-3.5" />
                  启用
                </button>
                <button
                  disabled={batchBusy}
                  onClick={() => void runBatchAction('disable', '批量停用')}
                  className="inline-flex h-8 items-center gap-1.5 rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-2.5 text-[13px] font-medium transition hover:bg-[var(--bg-subtle)] active:scale-[0.97] disabled:opacity-50"
                >
                  停用
                </button>
                <button
                  disabled={batchBusy}
                  onClick={() => void runBatchAction('refresh', '批量巡检')}
                  className="inline-flex h-8 items-center gap-1.5 rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-2.5 text-[13px] font-medium transition hover:bg-[var(--bg-subtle)] active:scale-[0.97] disabled:opacity-50"
                >
                  <RefreshCw className={cn('h-3.5 w-3.5', batchBusy && 'animate-spin')} />
                  巡检
                </button>
                <button
                  disabled={batchBusy}
                  onClick={copySelectedAsText}
                  className="inline-flex h-8 items-center gap-1.5 rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-2.5 text-[13px] font-medium transition hover:bg-[var(--bg-subtle)] active:scale-[0.97] disabled:opacity-50"
                >
                  <Copy className="h-3.5 w-3.5" />
                  复制文本
                </button>
                <button
                  disabled={batchBusy}
                  onClick={() => setBatchDeleteOpen(true)}
                  className="inline-flex h-8 items-center gap-1.5 rounded-md border border-red-500/25 bg-red-500/10 px-2.5 text-[13px] font-medium text-red-700 transition hover:bg-red-500/15 active:scale-[0.97] disabled:opacity-50 dark:text-red-300"
                >
                  <Trash2 className="h-3.5 w-3.5" />
                  删除
                </button>
              </div>
            </div>
          </div>,
          document.body,
        )}
    </div>
  );
}

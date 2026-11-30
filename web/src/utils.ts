import type { Activity } from './types';

export function formatDuration(seconds?: number | null): string {
  if (seconds == null || seconds < 0) return '-';
  if (seconds < 60) return `${Math.floor(seconds)}s`;
  const m = Math.floor(seconds / 60);
  if (m < 60) return `${m}m`;
  const h = Math.floor(m / 60);
  const remM = m % 60;
  if (h < 24) return remM === 0 ? `${h}h` : `${h}h ${remM}m`;
  const d = Math.floor(h / 24);
  const remH = h % 24;
  return remH === 0 ? `${d}d` : `${d}d ${remH}h`;
}

export function formatRelativeTime(iso?: string): string {
  if (!iso) return '未检查';
  const t = Date.parse(iso);
  if (Number.isNaN(t)) return iso;
  const diff = Math.max(0, Math.floor((Date.now() - t) / 1000));
  if (diff < 10) return '刚刚';
  if (diff < 60) return `${diff} 秒前`;
  if (diff < 3600) return `${Math.floor(diff / 60)} 分钟前`;
  if (diff < 86400) return `${Math.floor(diff / 3600)} 小时前`;
  return `${Math.floor(diff / 86400)} 天前`;
}

export function formatGB(mb: number): string {
  if (!mb) return '0 GB';
  const gb = mb / 1024;
  return gb >= 100 ? `${Math.round(gb)} GB` : `${gb.toFixed(1)} GB`;
}

export function formatGBNumber(mb: number): string {
  if (!mb) return '0';
  const gb = mb / 1024;
  return gb >= 100 ? `${Math.round(gb)}` : gb.toFixed(1);
}

function quoteShellArg(value: string): string {
  if (!value || !/[\s"'\\$`!#&*()|;<>?[\]{}]/.test(value)) {
    return value;
  }
  return `"${value.replace(/(["\\$`])/g, '\\$1')}"`;
}

function normalizeFsPath(p?: string): string {
  return (p ?? '').trim().replace(/\\/g, '/').replace(/\/+$/, '').toLowerCase();
}

export interface SSHTarget {
  username: string;
  host: string;
  port: number;
  keyPath?: string;
  key_path?: string;
  sshProfile?: { alias: string; configPath: string };
  ssh_profile?: { alias: string; configPath: string };
}

export function sshCommand(target: SSHTarget, homeDir?: string): string {
  const profile = target.sshProfile ?? target.ssh_profile;
  if (profile?.alias) {
    const cfg = (profile.configPath ?? '').trim();
    const defaultCfg = homeDir ? `${homeDir.replace(/\\/g, '/').replace(/\/+$/, '')}/.ssh/config` : '';
    const isDefault = Boolean(cfg && defaultCfg && normalizeFsPath(cfg) === normalizeFsPath(defaultCfg));
    const parts = ['ssh'];
    if (cfg && !isDefault) {
      parts.push('-F', quoteShellArg(cfg));
    }
    parts.push(profile.alias);
    return parts.join(' ');
  }

  const u = target.username || 'root';
  const keyPath = (target.keyPath ?? target.key_path ?? '').trim();
  const parts = ['ssh'];
  if (keyPath) {
    parts.push('-i', quoteShellArg(keyPath));
  }
  if (target.port && target.port !== 22) {
    parts.push('-p', String(target.port));
  }
  parts.push(`${u}@${target.host}`);
  return parts.join(' ');
}

export interface CollapsedActivity extends Activity {
  count: number;
}

export function collapseActivities(items: Activity[]): CollapsedActivity[] {
  const out: CollapsedActivity[] = [];
  for (const ev of items) {
    const prev = out[out.length - 1];
    if (prev && prev.kind === ev.kind && prev.deviceId === ev.deviceId && prev.message === ev.message) {
      prev.count += 1;
      continue;
    }
    out.push({ ...ev, count: 1 });
  }
  return out;
}

export function cn(...parts: Array<string | false | null | undefined>): string {
  return parts.filter(Boolean).join(' ');
}

export function formatPollingDuration(seconds: number): string {
  if (!seconds || seconds <= 0) return '-';
  if (seconds % 3600 === 0) return `${seconds / 3600} 小时`;
  if (seconds % 60 === 0) return `${seconds / 60} 分钟`;
  return `${seconds} 秒`;
}

export function formatPollingSummary(health?: {
  pollingMode?: string;
  effectiveRefreshSeconds?: number;
}): string {
  if (!health?.pollingMode) return '活跃巡检';
  if (health.pollingMode === 'paused') {
    return '空闲暂停（使用时自动唤醒）';
  }
  const dur = formatPollingDuration(health.effectiveRefreshSeconds || 30);
  if (health.pollingMode === 'idle') {
    return `空闲降频（每 ${dur}）`;
  }
  return `活跃（每 ${dur}）`;
}

export function formatProxyRoute(route?: string, proxyUrl?: string): string {
  switch (route) {
    case 'env':
      return proxyUrl ? `环境变量代理 (${proxyUrl})` : '环境变量代理';
    case 'system':
      return proxyUrl ? `系统代理 (${proxyUrl})` : '系统代理';
    case 'direct':
      return '直连';
    default:
      return '';
  }
}

import React, { useMemo, useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  Copy,
  Eraser,
  Eye,
  EyeOff,
  KeyRound,
  Play,
  Plus,
  Save,
  Sparkles,
  Table2,
  Terminal,
  Trash2,
} from 'lucide-react';
import { api } from '../api';
import type {
  BatchImportResult,
  DraftRowInput,
  ImportDraftSummary,
  SSHHost,
  SSHKey,
} from '../types';
import { cn, formatRelativeTime } from '../utils';
import { formatRowsToBatchText, parseBatchText } from '../utils/batchText';
import { BaseSelect, BaseTabs, ModalDialog } from './ui';

interface EditableRow extends DraftRowInput {
  _localId: string;
  _hasSavedPwd?: boolean;
  _lastStatus?: string;
  _lastError?: string;
  _hint?: string;
}

interface SavedRowMeta {
  hasSavedPwd?: boolean;
  lastStatus?: string;
  lastError?: string;
  hint?: string;
  keyPath?: string;
  notes?: string;
  enabled: boolean;
}

function targetKey(host: string, port: number, username: string): string {
  return `${host.trim().toLowerCase()}:${Number(port) || 22}:${username.trim() || 'root'}`;
}

function emptyRow(): EditableRow {
  return {
    _localId: Math.random().toString(36).slice(2),
    name: '',
    host: '',
    port: 22,
    username: 'root',
    group: '',
    keyPath: '',
    password: '',
    notes: '',
    enabled: true,
  };
}

const BATCH_PLACEHOLDER = `# 每行一台机器，用逗号 / 中文逗号 / Tab 分隔（# 开头为注释）
# 支持仅填 IP（复用上方默认用户名、端口、密码）
10.0.1.10
10.0.1.11, ubuntu, your-one-time-password
10.0.1.12:2222, ubuntu, your-one-time-password, , node-06, train`;

const SAMPLE_BATCH_TEXT = `10.0.0.10
10.0.0.11, ubuntu, pass123
10.0.0.12:2222, ubuntu, pass123, , node-12, train`;

export function BatchDraftsPage({
  keys,
  drafts,
  onReload,
  onNotify,
}: {
  keys: SSHKey[];
  drafts: ImportDraftSummary[];
  onReload: () => void;
  onNotify: (msg: string, isError?: boolean) => void;
}) {
  const [subTab, setSubTab] = useState('grid');
  const [inputMode, setInputMode] = useState<'text' | 'table'>('text');
  const [draftId, setDraftId] = useState<string | undefined>(undefined);
  const [title, setTitle] = useState('批量导入');
  const [defaultKey, setDefaultKey] = useState('');

  // Text batch mode states (strictly memory-only, never persisted to localStorage)
  const [batchText, setBatchText] = useState('');
  const [defaultUser, setDefaultUser] = useState('root');
  const [defaultPort, setDefaultPort] = useState(22);
  const [defaultGroup, setDefaultGroup] = useState('');
  const [defaultPwd, setDefaultPwd] = useState('');

  const [rows, setRows] = useState<EditableRow[]>([emptyRow(), emptyRow()]);
  const [showPwd, setShowPwd] = useState(false);
  const [busy, setBusy] = useState(false);
  const [savedCmd, setSavedCmd] = useState<string | null>(null);
  const [applyResult, setApplyResult] = useState<BatchImportResult | null>(null);

  const [newKeyOpen, setNewKeyOpen] = useState(false);
  const [newKeyName, setNewKeyName] = useState('id_ed25519_npudash');
  const [newKeyComment, setNewKeyComment] = useState('npudash');

  const [sshConfigPath, setSshConfigPath] = useState('');
  const [discoveredSshPath, setDiscoveredSshPath] = useState<string | null>(null);
  const [sshHosts, setSshHosts] = useState<SSHHost[]>([]);
  const [selectedAliases, setSelectedAliases] = useState<Record<string, boolean>>({});
  const [sshLoading, setSshLoading] = useState(false);

  const [savedRowsMeta, setSavedRowsMeta] = useState<Record<string, SavedRowMeta>>({});
  const [dirtySinceSave, setDirtySinceSave] = useState(true);

  const usableKeys = useMemo(
    () => keys.filter((k) => k.exists && !k.encrypted),
    [keys],
  );

  const defaults = useMemo(
    () => ({
      username: defaultUser,
      port: defaultPort,
      group: defaultGroup,
      password: defaultPwd,
    }),
    [defaultUser, defaultPort, defaultGroup, defaultPwd],
  );

  const parsedText = useMemo(
    () => parseBatchText(batchText, defaults),
    [batchText, defaults],
  );

  const textPwdCount = useMemo(
    () => parsedText.rows.filter((r) => r.password.length > 0).length,
    [parsedText.rows],
  );

  const updateRow = (idx: number, patch: Partial<EditableRow>) => {
    setDirtySinceSave(true);
    const targetChanged = 'host' in patch || 'port' in patch || 'username' in patch;
    setRows((prev) =>
      prev.map((r, i) => {
        if (i !== idx) return r;
        const next: EditableRow = { ...r, ...patch };
        if (targetChanged && !('_hasSavedPwd' in patch)) {
          next._hasSavedPwd = false;
        }
        return next;
      }),
    );
  };

  const switchInputMode = (target: 'text' | 'table') => {
    if (target === inputMode) return;
    if (target === 'table') {
      if (parsedText.errors.length > 0) {
        const first = parsedText.errors[0];
        onNotify(`第 ${first.lineNo} 行格式有误：${first.reason}`, true);
        return;
      }
      if (parsedText.rows.length > 0) {
        setRows(
          parsedText.rows.map((r) => {
            const meta = savedRowsMeta[targetKey(r.host, r.port, r.username)];
            return {
              _localId: Math.random().toString(36).slice(2),
              name: r.name,
              host: r.host,
              port: r.port,
              username: r.username,
              group: r.group,
              keyPath: r.keyPath || meta?.keyPath || '',
              password: r.password,
              _hasSavedPwd: !r.password && Boolean(meta?.hasSavedPwd),
              notes: r.notes || meta?.notes || '',
              enabled: r.enabled,
              _lastStatus: meta?.lastStatus,
              _lastError: meta?.lastError,
              _hint: meta?.hint,
            };
          }),
        );
      }
      setInputMode('table');
      return;
    }

    const filled = rows.filter((r) => r.host.trim() !== '');
    if (filled.length > 0) {
      setSavedRowsMeta((prev) => {
        const next = { ...prev };
        for (const r of filled) {
          next[targetKey(r.host, r.port, r.username)] = {
            hasSavedPwd: r._hasSavedPwd,
            lastStatus: r._lastStatus,
            lastError: r._lastError,
            hint: r._hint,
            keyPath: r.keyPath ?? '',
            notes: r.notes ?? '',
            enabled: r.enabled,
          };
        }
        return next;
      });
      if (filled.some((r) => r._hasSavedPwd && !r.password)) {
        onNotify('已保存的加密密码不会明文回显；留空将保留已保存密码，如需更新请直接填写');
      }
      setBatchText(formatRowsToBatchText(filled, defaults));
    }
    setInputMode('text');
  };

  const handlePasteTSV = (e: React.ClipboardEvent<HTMLInputElement>, startIdx: number) => {
    const text = e.clipboardData.getData('text');
    if (!text.includes('\n') && !text.includes('\t')) return;
    e.preventDefault();
    const lines = text
      .split(/\r?\n/)
      .map((l) => l.trim())
      .filter((l) => l && !l.startsWith('#'));
    if (lines.length === 0) return;

    const parsed: EditableRow[] = lines.map((line) => {
      const cols = line.includes('\t') ? line.split('\t') : line.split(',');
      if (cols.length <= 4) {
        const host = (cols[0] ?? '').trim();
        return {
          ...emptyRow(),
          name: host,
          host,
          username: (cols[1] ?? '').trim() || 'root',
          password: (cols[2] ?? '').trim(),
          port: Number((cols[3] ?? '').trim()) || 22,
        };
      }
      const port = Number((cols[2] ?? '').trim()) || 22;
      return {
        ...emptyRow(),
        name: (cols[0] ?? '').trim() || (cols[1] ?? '').trim(),
        host: (cols[1] ?? '').trim(),
        port,
        username: (cols[3] ?? '').trim() || 'root',
        group: (cols[4] ?? '').trim(),
        keyPath: (cols[5] ?? '').trim(),
        password: (cols[6] ?? '').trim(),
        notes: (cols[7] ?? '').trim(),
      };
    });

    setDirtySinceSave(true);
    setRows((prev) => {
      const copy = [...prev];
      copy.splice(startIdx, 1, ...parsed);
      return copy;
    });
    onNotify(`已从剪贴板解析 ${parsed.length} 行配置`);
  };

  const nonEmptyTableRows = (): DraftRowInput[] =>
    rows
      .filter((r) => r.host.trim() !== '')
      .map((r) => ({
        name: r.name.trim() || r.host.trim(),
        host: r.host.trim(),
        port: Number(r.port) || 22,
        username: r.username.trim() || 'root',
        group: r.group?.trim() || '',
        keyPath: r.keyPath?.trim() || '',
        password:
          r.password && r.password.length > 0
            ? r.password
            : r._hasSavedPwd
              ? '__KEEP__'
              : '',
        notes: r.notes?.trim() || '',
        enabled: r.enabled,
      }));

  const activeDraftRows = (): DraftRowInput[] | null => {
    if (inputMode === 'text') {
      if (parsedText.errors.length > 0) {
        const first = parsedText.errors[0];
        onNotify(`第 ${first.lineNo} 行格式有误：${first.reason}`, true);
        return null;
      }
      if (parsedText.rows.length === 0) {
        onNotify('请在文本框中填写至少一行主机 / IP', true);
        return null;
      }
      return parsedText.rows.map((r) => {
        const meta = savedRowsMeta[targetKey(r.host, r.port, r.username)];
        return {
          name: r.name,
          host: r.host,
          port: r.port,
          username: r.username,
          group: r.group,
          keyPath: r.keyPath || meta?.keyPath || '',
          password:
            r.password && r.password.length > 0
              ? r.password
              : meta?.hasSavedPwd
                ? '__KEEP__'
                : '',
          notes: r.notes || meta?.notes || '',
          enabled: r.enabled,
        };
      });
    }

    const valid = nonEmptyTableRows();
    if (valid.length === 0) {
      onNotify('请至少填写一行设备 Host / IP', true);
      return null;
    }
    return valid;
  };

  const syncSavedMeta = (savedRows: Array<{
    host: string;
    port: number;
    username: string;
    hasPassword: boolean;
    lastStatus?: string;
    lastError?: string;
    hint?: string;
    keyPath?: string;
    notes?: string;
    enabled: boolean;
  }>) => {
    const next: Record<string, SavedRowMeta> = {};
    for (const r of savedRows) {
      next[targetKey(r.host, r.port, r.username)] = {
        hasSavedPwd: r.hasPassword,
        lastStatus: r.lastStatus,
        lastError: r.lastError,
        hint: r.hint,
        keyPath: r.keyPath ?? '',
        notes: r.notes ?? '',
        enabled: r.enabled,
      };
    }
    setSavedRowsMeta(next);
  };

  const handleSaveDraft = async () => {
    const valid = activeDraftRows();
    if (!valid) return;
    setBusy(true);
    try {
      const saved = await api.saveDraft({
        id: draftId,
        title,
        defaultKeyPath: defaultKey,
        rows: valid,
      });
      setDraftId(saved.id);
      setSavedCmd(`npudash draft apply ${saved.id}`);
      setApplyResult(null);
      syncSavedMeta(saved.rows ?? []);
      setDirtySinceSave(false);
      if (inputMode === 'text') {
        setDefaultPwd('');
      } else {
        setRows((prev) =>
          prev.map((r) => {
            const matched = (saved.rows ?? []).find(
              (sr) => targetKey(sr.host, sr.port, sr.username) === targetKey(r.host, r.port, r.username),
            );
            return matched
              ? { ...r, password: '', _hasSavedPwd: matched.hasPassword }
              : r;
          }),
        );
      }
      onReload();
      onNotify(`暂存批次 ${saved.id} 已保存，可交由 Agent/CLI 执行`);
    } catch (err) {
      onNotify(err instanceof Error ? err.message : String(err), true);
    } finally {
      setBusy(false);
    }
  };

  const handleDirectApply = async () => {
    let targetId = draftId;
    if (!targetId || dirtySinceSave) {
      const valid = activeDraftRows();
      if (!valid) return;
      setBusy(true);
      try {
        const saved = await api.saveDraft({
          id: draftId,
          title,
          defaultKeyPath: defaultKey,
          rows: valid,
        });
        targetId = saved.id;
        setDraftId(saved.id);
        syncSavedMeta(saved.rows ?? []);
        setDirtySinceSave(false);
      } catch (err) {
        setBusy(false);
        onNotify(err instanceof Error ? err.message : String(err), true);
        return;
      }
    } else {
      setBusy(true);
    }

    try {
      const res = await api.applyDraft(targetId, { setupAuth: true });
      setApplyResult(res.result);
      setBatchText('');
      setDefaultPwd('');
      await loadDraftIntoGrid(targetId);
      onReload();
      onNotify(
        `执行完成：成功 ${res.result.succeeded} 台，失败 ${res.result.failed} 台，已清除 ${res.result.passwordsWiped} 条临时密码`,
        res.result.failed > 0,
      );
    } catch (err) {
      onNotify(err instanceof Error ? err.message : String(err), true);
    } finally {
      setBusy(false);
    }
  };

  const loadDraftIntoGrid = async (id: string) => {
    setBusy(true);
    try {
      const detail = await api.getDraft(id);
      setDraftId(detail.id);
      setTitle(detail.title);
      setDefaultKey(detail.defaultKeyPath ?? '');
      syncSavedMeta(detail.rows ?? []);
      setDirtySinceSave(false);
      setRows(
        (detail.rows ?? []).map((r) => ({
          _localId: Math.random().toString(36).slice(2),
          name: r.name,
          host: r.host,
          port: r.port,
          username: r.username,
          group: r.group ?? '',
          keyPath: r.keyPath ?? '',
          password: '',
          _hasSavedPwd: r.hasPassword,
          notes: r.notes ?? '',
          enabled: r.enabled,
          _lastStatus: r.lastStatus,
          _lastError: r.lastError,
          _hint: r.hint,
        })),
      );
      setApplyResult(detail.lastResult ?? null);
      setSavedCmd(`npudash draft apply ${detail.id}`);
      setInputMode('table');
      setSubTab('grid');
    } catch (err) {
      onNotify(err instanceof Error ? err.message : String(err), true);
    } finally {
      setBusy(false);
    }
  };

  const handleDiscoverSSH = async (pathOverride?: string) => {
    const targetPath = pathOverride ?? sshConfigPath;
    setSshLoading(true);
    try {
      const list = await api.discoverSSH(targetPath);
      setDiscoveredSshPath(targetPath);
      setSshHosts(list);
      const sel: Record<string, boolean> = {};
      for (const h of list) {
        if (!h.Existing && !h.Error) sel[h.Profile.alias] = true;
      }
      setSelectedAliases(sel);
    } catch (err) {
      onNotify(err instanceof Error ? err.message : String(err), true);
    } finally {
      setSshLoading(false);
    }
  };

  const handleImportSSH = async () => {
    if (discoveredSshPath === null || discoveredSshPath !== sshConfigPath) {
      onNotify('OpenSSH 配置路径已变更，请先重新扫描主机', true);
      return;
    }
    const aliases = Object.entries(selectedAliases)
      .filter(([, v]) => v)
      .map(([k]) => k);
    if (aliases.length === 0) {
      onNotify('请先勾选至少一台 OpenSSH 主机', true);
      return;
    }
    setSshLoading(true);
    try {
      const res = await api.importSSH(discoveredSshPath, aliases, true);
      const okCount = res.filter((r) => r.ok && !r.skipped).length;
      const handledAliases = new Set(res.filter((r) => r.ok).map((r) => r.alias.toLowerCase()));
      setSshHosts((prev) =>
        prev.map((h) =>
          handledAliases.has(h.Profile.alias.toLowerCase()) ? { ...h, Existing: true } : h,
        ),
      );
      setSelectedAliases((prev) => {
        const next = { ...prev };
        for (const k of Object.keys(next)) {
          if (handledAliases.has(k.toLowerCase())) {
            delete next[k];
          }
        }
        return next;
      });
      onReload();
      onNotify(`已导入并验证 ${okCount}/${res.length} 台 OpenSSH 主机`);
    } catch (err) {
      onNotify(err instanceof Error ? err.message : String(err), true);
    } finally {
      setSshLoading(false);
    }
  };

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <BaseTabs
          value={subTab}
          onValueChange={setSubTab}
          items={[
            { value: 'grid', label: '批量录入' },
            { value: 'drafts', label: '暂存批次', badge: drafts.length },
            { value: 'openssh', label: 'OpenSSH 导入' },
          ]}
        />
      </div>

      {subTab === 'grid' && (
        <div key="grid" className="animate-page-enter space-y-4">
          <div className="space-y-3 rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
            {/* Row 1: Batch title + default key */}
            <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
              <div>
                <label className="text-[13px] font-medium text-[var(--text-muted)]">批次名称</label>
                <input
                  value={title}
                  onChange={(e) => {
                    setTitle(e.target.value);
                    setDirtySinceSave(true);
                  }}
                  className="mt-1 h-9 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 text-sm focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
                />
              </div>
              <div>
                <label className="text-[13px] font-medium text-[var(--text-muted)]">统一默认 SSH 私钥（可选）</label>
                <div className="mt-1 flex items-center gap-2">
                  <BaseSelect
                    className="flex-1"
                    value={defaultKey}
                    onValueChange={(v) => {
                      setDefaultKey(v);
                      setDirtySinceSave(true);
                    }}
                    options={[
                      { value: '', label: '自动选择 / 新建默认密钥' },
                      ...usableKeys.map((k) => ({ value: k.path, label: k.name })),
                    ]}
                  />
                  <button
                    onClick={() => setNewKeyOpen(true)}
                    className="inline-flex h-9 shrink-0 items-center gap-1.5 rounded-md border border-[var(--border-hairline)] px-3 text-sm font-medium whitespace-nowrap hover:bg-[var(--bg-subtle)]"
                    title="新建 Ed25519 SSH 密钥"
                  >
                    <KeyRound className="h-3.5 w-3.5" />
                    新建密钥
                  </button>
                </div>
              </div>
            </div>

            {/* Row 2: Mode toggle + Security tip + Action buttons */}
            <div className="flex flex-wrap items-center justify-between gap-3 border-t border-[var(--border-hairline)] pt-3">
              <div className="flex flex-wrap items-center gap-3">
                <div className="inline-flex rounded-md border border-[var(--border-hairline)] bg-[var(--bg-subtle)] p-0.5 text-[13px]">
                  <button
                    onClick={() => switchInputMode('text')}
                    className={cn(
                      'rounded px-2.5 py-1 font-medium whitespace-nowrap transition',
                      inputMode === 'text'
                        ? 'bg-[var(--bg-surface)] text-[var(--text-primary)] shadow-2xs'
                        : 'text-[var(--text-muted)] hover:text-[var(--text-primary)]',
                    )}
                  >
                    文本模式
                  </button>
                  <button
                    onClick={() => switchInputMode('table')}
                    className={cn(
                      'rounded px-2.5 py-1 font-medium whitespace-nowrap transition',
                      inputMode === 'table'
                        ? 'bg-[var(--bg-surface)] text-[var(--text-primary)] shadow-2xs'
                        : 'text-[var(--text-muted)] hover:text-[var(--text-primary)]',
                    )}
                  >
                    表格模式
                  </button>
                </div>

                <span className="text-[13px] text-[var(--text-muted)]">
                  密码仅存本地 <code className="font-mono">0600</code>，成功后自动清除
                </span>

                {draftId && (
                  <button
                    onClick={() => {
                      setDraftId(undefined);
                      setRows([emptyRow(), emptyRow()]);
                      setBatchText('');
                      setDefaultPwd('');
                      setSavedRowsMeta({});
                      setDirtySinceSave(true);
                      setSavedCmd(null);
                      setApplyResult(null);
                    }}
                    className="text-[13px] font-medium text-[var(--text-muted)] hover:text-[var(--text-primary)] hover:underline"
                  >
                    清空重填
                  </button>
                )}
              </div>

              <div className="flex items-center gap-2">
                <button
                  onClick={() => setShowPwd((v) => !v)}
                  className="inline-flex h-9 items-center gap-1.5 rounded-md border border-[var(--border-hairline)] px-3 text-sm whitespace-nowrap text-[var(--text-muted)] hover:bg-[var(--bg-subtle)] hover:text-[var(--text-primary)]"
                >
                  {showPwd ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                  {showPwd ? '隐藏密码' : '显示密码'}
                </button>
                <button
                  disabled={busy}
                  onClick={() => void handleSaveDraft()}
                  className="inline-flex h-9 items-center gap-1.5 rounded-md border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-3.5 text-sm font-medium whitespace-nowrap text-[var(--text-primary)] transition hover:bg-[var(--bg-subtle)] active:scale-[0.98] disabled:opacity-50"
                >
                  <Save className="h-3.5 w-3.5" />
                  保存暂存
                </button>
                <button
                  disabled={busy}
                  onClick={() => void handleDirectApply()}
                  className="inline-flex h-9 items-center gap-1.5 rounded-md bg-zinc-900 px-3.5 text-sm font-medium whitespace-nowrap text-white transition hover:bg-zinc-800 active:scale-[0.98] disabled:opacity-50 dark:bg-zinc-100 dark:text-zinc-950 dark:hover:bg-white"
                >
                  <Play className="h-3.5 w-3.5" />
                  立即执行
                </button>
              </div>
            </div>

            {savedCmd && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-[var(--ok-border)] bg-[var(--ok-bg)] px-3 py-2 text-sm text-[var(--ok-fg)]">
                <div className="flex items-center gap-2">
                  <CheckCircle2 className="h-4 w-4 shrink-0" />
                  <span>暂存批次已保存，可让 Agent 或在终端执行：</span>
                  <code className="rounded bg-[var(--bg-surface)] px-2 py-0.5 font-mono text-[13px] text-[var(--text-primary)]">
                    {savedCmd}
                  </code>
                </div>
                <button
                  onClick={() => {
                    navigator.clipboard.writeText(savedCmd);
                    onNotify('已复制 CLI 执行命令');
                  }}
                  className="inline-flex items-center gap-1 rounded border border-[var(--ok-border)] bg-[var(--bg-surface)] px-2.5 py-1 text-[13px] font-medium text-[var(--text-primary)]"
                >
                  <Copy className="h-3 w-3" />
                  复制命令
                </button>
              </div>
            )}
          </div>

          {inputMode === 'text' ? (
            <div key="text" className="animate-page-enter space-y-4">
              <div className="overflow-hidden rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-surface)]">
                {/* Compact Defaults Row */}
                <div className="grid grid-cols-2 gap-3 border-b border-[var(--border-hairline)] bg-[var(--bg-subtle)]/40 px-4 py-3 lg:grid-cols-4">
                  <div>
                    <label className="text-[13px] font-medium text-[var(--text-muted)]">默认用户名</label>
                    <input
                      value={defaultUser}
                      onChange={(e) => {
                        setDefaultUser(e.target.value);
                        setDirtySinceSave(true);
                      }}
                      placeholder="root"
                      className="mt-1 h-8 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-2.5 text-sm focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
                    />
                  </div>
                  <div>
                    <label className="text-[13px] font-medium text-[var(--text-muted)]">默认端口</label>
                    <input
                      type="number"
                      min={1}
                      max={65535}
                      value={defaultPort}
                      onChange={(e) => {
                        setDefaultPort(Number(e.target.value) || 22);
                        setDirtySinceSave(true);
                      }}
                      className="mt-1 h-8 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-2.5 text-sm tabular-nums focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
                    />
                  </div>
                  <div>
                    <label className="text-[13px] font-medium text-[var(--text-muted)]">默认分组（可选）</label>
                    <input
                      value={defaultGroup}
                      onChange={(e) => {
                        setDefaultGroup(e.target.value);
                        setDirtySinceSave(true);
                      }}
                      placeholder="例如 train"
                      className="mt-1 h-8 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-2.5 text-sm focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
                    />
                  </div>
                  <div>
                    <label className="text-[13px] font-medium text-[var(--text-muted)]">统一密码（可选）</label>
                    <input
                      type={showPwd ? 'text' : 'password'}
                      value={defaultPwd}
                      onChange={(e) => {
                        setDefaultPwd(e.target.value);
                        setDirtySinceSave(true);
                      }}
                      placeholder="已免密可留空"
                      className="mt-1 h-8 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-2.5 text-sm focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
                    />
                  </div>
                </div>

                {/* Format Hint Strip */}
                <div className="border-b border-[var(--border-hairline)] px-4 py-2 text-[13px] text-[var(--text-muted)]">
                  每行一台，逗号 / Tab 分隔：
                  <code className="ml-1 font-mono text-[var(--text-primary)]">
                    主机/IP, 用户名, 密码, 端口, 名称, 分组
                  </code>
                  <span className="ml-1">（支持仅填 IP、host:port、# 注释、含逗号密码用双引号包裹）</span>
                </div>

                {/* Large Monospace Textarea */}
                <textarea
                  value={batchText}
                  onChange={(e) => {
                    setBatchText(e.target.value);
                    setDirtySinceSave(true);
                  }}
                  placeholder={BATCH_PLACEHOLDER}
                  spellCheck={false}
                  className="min-h-[220px] w-full resize-y bg-transparent px-4 py-3 font-mono text-sm leading-6 text-[var(--text-primary)] placeholder:text-[var(--text-muted)]/60 focus:outline-none"
                />

                {/* Bottom Live Status Footer */}
                <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--border-hairline)] bg-[var(--bg-subtle)]/30 px-4 py-2.5 text-[13px]">
                  <div className="flex flex-wrap items-center gap-3 tabular-nums">
                    <span className="text-[var(--text-primary)]">
                      已识别 <strong>{parsedText.rows.length}</strong> 台主机
                    </span>
                    {textPwdCount > 0 && (
                      <span className="text-[var(--text-muted)]">含 {textPwdCount} 台密码</span>
                    )}
                    {parsedText.duplicates.length > 0 && (
                      <span className="inline-flex items-center gap-1 text-amber-600 dark:text-amber-400">
                        <AlertTriangle className="h-3.5 w-3.5" />
                        重复主机：{parsedText.duplicates.join(', ')}
                      </span>
                    )}
                    {parsedText.errors.length > 0 && (
                      <span className="text-red-600 dark:text-red-400">
                        {parsedText.errors.length} 行格式有误
                      </span>
                    )}
                  </div>

                  <div className="flex items-center gap-2">
                    {batchText.trim() === '' ? (
                      <button
                        type="button"
                        onClick={() => {
                          setBatchText(SAMPLE_BATCH_TEXT);
                          setDirtySinceSave(true);
                        }}
                        className="inline-flex items-center gap-1 rounded px-2 py-1 text-[13px] font-medium text-[var(--text-muted)] hover:bg-[var(--bg-subtle)] hover:text-[var(--text-primary)]"
                      >
                        <Sparkles className="h-3.5 w-3.5" />
                        填入示例
                      </button>
                    ) : (
                      <button
                        type="button"
                        onClick={() => {
                          setBatchText('');
                          setDirtySinceSave(true);
                        }}
                        className="inline-flex items-center gap-1 rounded px-2 py-1 text-[13px] font-medium text-[var(--text-muted)] hover:bg-[var(--bg-subtle)] hover:text-[var(--text-primary)]"
                      >
                        <Eraser className="h-3.5 w-3.5" />
                        清空
                      </button>
                    )}
                    {parsedText.rows.length > 0 && (
                      <button
                        type="button"
                        onClick={() => switchInputMode('table')}
                        className="inline-flex items-center gap-1 rounded px-2 py-1 text-[13px] font-medium text-[var(--text-primary)] hover:bg-[var(--bg-subtle)]"
                      >
                        <Table2 className="h-3.5 w-3.5" />
                        转到表格微调
                      </button>
                    )}
                  </div>
                </div>
              </div>

              {parsedText.errors.length > 0 && (
                <div className="rounded-[10px] border border-red-500/30 bg-red-500/[0.06] px-4 py-3 text-[13px] text-red-700 dark:text-red-300">
                  <div className="font-semibold">解析异常（请修正后再提交）</div>
                  <div className="mt-1.5 space-y-1">
                    {parsedText.errors.map((err) => (
                      <div key={err.lineNo}>
                        第 {err.lineNo} 行：{err.reason}
                      </div>
                    ))}
                  </div>
                </div>
              )}

              {parsedText.rows.length > 0 && (
                <div className="overflow-hidden rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-surface)]">
                  <div className="flex items-center justify-between border-b border-[var(--border-hairline)] bg-[var(--bg-subtle)]/50 px-4 py-2 text-[13px] font-semibold text-[var(--text-muted)]">
                    <span>实时解析预览</span>
                    <span className="tabular-nums">{parsedText.rows.length} 台</span>
                  </div>
                  <div className="overflow-x-auto">
                    <table className="w-full text-left text-sm">
                      <thead className="border-b border-[var(--border-hairline)] bg-[var(--bg-subtle)]/30 text-[13px] text-[var(--text-muted)]">
                        <tr>
                          <th className="w-14 px-4 py-2">行</th>
                          <th className="px-3 py-2">主机 / IP</th>
                          <th className="px-3 py-2">端口</th>
                          <th className="px-3 py-2">用户名</th>
                          <th className="px-3 py-2">分组</th>
                          <th className="px-3 py-2">密码</th>
                          <th className="px-3 py-2">名称</th>
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-[var(--border-hairline)]">
                        {parsedText.rows.map((r) => (
                          <tr key={`${r.lineNo}-${r.host}:${r.port}`}>
                            <td className="px-4 py-2 tabular-nums text-[13px] text-[var(--text-muted)]">#{r.lineNo}</td>
                            <td className="px-3 py-2 font-mono">{r.host}</td>
                            <td className="px-3 py-2 tabular-nums">{r.port}</td>
                            <td className="px-3 py-2">{r.username}</td>
                            <td className="px-3 py-2 text-[var(--text-muted)]">{r.group || '-'}</td>
                            <td className="px-3 py-2 text-[13px]">
                              {r.password ? (
                                showPwd ? (
                                  <span className="font-mono text-[var(--text-primary)]">{r.password}</span>
                                ) : (
                                  <span className="text-[var(--text-primary)]">已填</span>
                                )
                              ) : (
                                <span className="text-[var(--text-muted)]">已免密</span>
                              )}
                            </td>
                            <td className="px-3 py-2 text-[var(--text-muted)]">{r.name}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </div>
              )}
            </div>
          ) : (
            <div key="table" className="animate-page-enter overflow-hidden rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-surface)]">
              <div className="overflow-x-auto">
                <table className="w-full text-left text-sm">
                  <thead className="border-b border-[var(--border-hairline)] bg-[var(--bg-subtle)]/70 text-[13px] font-semibold text-[var(--text-muted)]">
                    <tr>
                      <th className="w-10 px-3 py-2.5">#</th>
                      <th className="px-2 py-2.5">名称</th>
                      <th className="px-2 py-2.5">主机 / IP *</th>
                      <th className="w-20 px-2 py-2.5">端口</th>
                      <th className="w-28 px-2 py-2.5">用户名</th>
                      <th className="w-28 px-2 py-2.5">分组</th>
                      <th className="px-2 py-2.5">一次性密码（可选）</th>
                      <th className="px-2 py-2.5">备注 / 状态</th>
                      <th className="w-12 px-3 py-2.5"></th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-[var(--border-hairline)]">
                    {rows.map((r, i) => (
                      <tr key={r._localId} className={cn(r._lastStatus === 'failed' && 'bg-red-500/5')}>
                        <td className="px-3 py-1.5 tabular-nums text-[var(--text-muted)]">{i + 1}</td>
                        <td className="px-1.5 py-1">
                          <input
                            value={r.name}
                            onPaste={(e) => handlePasteTSV(e, i)}
                            onChange={(e) => updateRow(i, { name: e.target.value })}
                            placeholder={i === 0 ? 'npu-01' : ''}
                            className="h-8 w-full min-w-[110px] rounded border border-transparent bg-transparent px-2 text-sm transition hover:border-[var(--border-hairline)] focus:border-zinc-500 focus:bg-[var(--bg-canvas)] focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
                          />
                        </td>
                        <td className="px-1.5 py-1">
                          <input
                            value={r.host}
                            onPaste={(e) => handlePasteTSV(e, i)}
                            onChange={(e) => updateRow(i, { host: e.target.value })}
                            placeholder={i === 0 ? '10.0.0.10' : ''}
                            className="h-8 w-full min-w-[130px] rounded border border-transparent bg-transparent px-2 font-mono text-sm transition hover:border-[var(--border-hairline)] focus:border-zinc-500 focus:bg-[var(--bg-canvas)] focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
                          />
                        </td>
                        <td className="px-1.5 py-1">
                          <input
                            type="number"
                            value={r.port}
                            onChange={(e) => updateRow(i, { port: Number(e.target.value) || 22 })}
                            className="h-8 w-20 rounded border border-transparent bg-transparent px-2 text-sm tabular-nums transition hover:border-[var(--border-hairline)] focus:border-zinc-500 focus:bg-[var(--bg-canvas)] focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
                          />
                        </td>
                        <td className="px-1.5 py-1">
                          <input
                            value={r.username}
                            onChange={(e) => updateRow(i, { username: e.target.value })}
                            placeholder={i === 0 ? 'root' : ''}
                            className="h-8 w-full min-w-[88px] rounded border border-transparent bg-transparent px-2 text-sm transition hover:border-[var(--border-hairline)] focus:border-zinc-500 focus:bg-[var(--bg-canvas)] focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
                          />
                        </td>
                        <td className="px-1.5 py-1">
                          <input
                            value={r.group ?? ''}
                            onChange={(e) => updateRow(i, { group: e.target.value })}
                            placeholder={i === 0 ? 'train' : ''}
                            className="h-8 w-full min-w-[88px] rounded border border-transparent bg-transparent px-2 text-sm transition hover:border-[var(--border-hairline)] focus:border-zinc-500 focus:bg-[var(--bg-canvas)] focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
                          />
                        </td>
                        <td className="px-1.5 py-1">
                          <input
                            type={showPwd ? 'text' : 'password'}
                            value={r.password ?? ''}
                            onChange={(e) => updateRow(i, { password: e.target.value, _hasSavedPwd: false })}
                            placeholder={r._hasSavedPwd ? '已保存密码（留空保持）' : i === 0 ? '已免密可留空' : ''}
                            className="h-8 w-full min-w-[160px] rounded border border-transparent bg-transparent px-2 text-sm transition hover:border-[var(--border-hairline)] focus:border-zinc-500 focus:bg-[var(--bg-canvas)] focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
                          />
                        </td>
                        <td className="px-1.5 py-1">
                          {r._lastStatus === 'failed' ? (
                            <div className="max-w-[220px] px-2 text-[13px] text-red-600 dark:text-red-300" title={r._hint}>
                              {r._lastError}
                            </div>
                          ) : r._lastStatus === 'ok' ? (
                            <span className="px-2 text-[13px] font-medium text-[var(--ok-fg)]">已导入并验证</span>
                          ) : (
                            <input
                              value={r.notes ?? ''}
                              onChange={(e) => updateRow(i, { notes: e.target.value })}
                              placeholder={i === 0 ? '备注' : ''}
                              className="h-8 w-full min-w-[120px] rounded border border-transparent bg-transparent px-2 text-sm transition hover:border-[var(--border-hairline)] focus:border-zinc-500 focus:bg-[var(--bg-canvas)] focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
                            />
                          )}
                        </td>
                        <td className="px-3 py-1 text-right">
                          <button
                            onClick={() => {
                              setDirtySinceSave(true);
                              setRows((prev) => (prev.length > 1 ? prev.filter((_, idx) => idx !== i) : [emptyRow()]));
                            }}
                            className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-subtle)] hover:text-red-600"
                            title="删除行"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
              <div className="flex items-center justify-between border-t border-[var(--border-hairline)] px-4 py-2.5">
                <button
                  onClick={() => {
                    setDirtySinceSave(true);
                    setRows((prev) => [...prev, emptyRow()]);
                  }}
                  className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-sm font-medium text-[var(--text-primary)] hover:bg-[var(--bg-subtle)]"
                >
                  <Plus className="h-3.5 w-3.5" />
                  新增一行
                </button>
                <span className="text-[13px] text-[var(--text-muted)] tabular-nums">已填主机 {nonEmptyTableRows().length} 台</span>
              </div>
            </div>
          )}

          {applyResult && (
            <div className="animate-bar-slide rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
              <div className="flex items-center justify-between text-sm font-semibold">
                <span>执行结果汇总</span>
                <span className="tabular-nums text-[var(--text-muted)]">
                  成功 {applyResult.succeeded} · 失败 {applyResult.failed} · 已清除密码 {applyResult.passwordsWiped}
                </span>
              </div>
              <div className="mt-3 space-y-1.5">
                {(applyResult.results ?? []).map((rr) => (
                  <div
                    key={rr.rowIndex}
                    className={cn(
                      'flex flex-wrap items-center justify-between gap-2 rounded-md px-3 py-2 text-sm',
                      rr.ok
                        ? 'bg-[var(--ok-bg)] text-[var(--ok-fg)]'
                        : 'bg-red-500/10 text-red-700 dark:text-red-200',
                    )}
                  >
                    <span className="font-medium">
                      #{rr.rowIndex} {rr.name} ({rr.host}) · {rr.action} · auth={rr.authStatus}
                    </span>
                    <span>{rr.ok ? (rr.passwordWiped ? '临时密码已自动清除' : '正常') : rr.error}</span>
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>
      )}

      {subTab === 'drafts' && (
        <div key="drafts" className="animate-page-enter overflow-hidden rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-surface)]">
          <table className="w-full text-left text-sm">
            <thead className="border-b border-[var(--border-hairline)] bg-[var(--bg-subtle)]/70 text-[13px] font-semibold text-[var(--text-muted)]">
              <tr>
                <th className="px-4 py-3">批次</th>
                <th className="px-4 py-3">状态</th>
                <th className="px-4 py-3">行数 / 含密码</th>
                <th className="px-4 py-3">更新时间</th>
                <th className="px-4 py-3">CLI 执行命令</th>
                <th className="px-4 py-3 text-right">操作</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--border-hairline)]">
              {drafts.length === 0 ? (
                <tr>
                  <td colSpan={6} className="px-4 py-14 text-center text-sm text-[var(--text-muted)]">
                    暂无暂存批次
                  </td>
                </tr>
              ) : (
                drafts.map((d) => (
                  <tr key={d.id}>
                    <td className="px-4 py-3">
                      <div className="font-medium">{d.title}</div>
                      <div className="font-mono text-[13px] text-[var(--text-muted)]">{d.id}</div>
                    </td>
                    <td className="px-4 py-3">
                      <span
                        className={cn(
                          'rounded-full px-2.5 py-0.5 text-[13px] font-medium',
                          d.status === 'applied'
                            ? 'bg-[var(--ok-bg)] text-[var(--ok-fg)]'
                            : d.status === 'partial'
                              ? 'bg-amber-500/10 text-amber-700 dark:text-amber-300'
                              : 'bg-zinc-500/10 text-[var(--text-primary)]',
                        )}
                      >
                        {d.status}
                      </span>
                    </td>
                    <td className="px-4 py-3 tabular-nums">
                      {d.rowCount} 行 · 含 {d.passwordCount} 条临时密码
                    </td>
                    <td className="px-4 py-3 text-[var(--text-muted)]">{formatRelativeTime(d.updatedAt)}</td>
                    <td className="px-4 py-3">
                      <button
                        onClick={() => {
                          navigator.clipboard.writeText(`npudash draft apply ${d.id}`);
                          onNotify('已复制命令');
                        }}
                        className="inline-flex items-center gap-1 rounded bg-[var(--bg-subtle)] px-2 py-1 font-mono text-[13px] hover:opacity-80"
                      >
                        <Terminal className="h-3 w-3" />
                        npudash draft apply {d.id}
                      </button>
                    </td>
                    <td className="space-x-2 px-4 py-3 text-right">
                      <button
                        onClick={() => void loadDraftIntoGrid(d.id)}
                        className="rounded-md border border-[var(--border-hairline)] px-2.5 py-1 text-[13px] hover:bg-[var(--bg-subtle)]"
                      >
                        编辑
                      </button>
                      <button
                        onClick={async () => {
                          await api.deleteDraft(d.id);
                          onReload();
                          onNotify('已删除暂存批次');
                        }}
                        className="rounded-md border border-red-500/25 px-2.5 py-1 text-[13px] text-red-700 hover:bg-red-500/10 dark:text-red-300"
                      >
                        删除
                      </button>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      )}

      {subTab === 'openssh' && (
        <div key="openssh" className="animate-page-enter space-y-4 rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
          <div className="flex flex-wrap items-center gap-2.5">
            <input
              value={sshConfigPath}
              onChange={(e) => {
                setSshConfigPath(e.target.value);
                setDiscoveredSshPath(null);
                setSshHosts([]);
                setSelectedAliases({});
              }}
              placeholder="留空默认读取 ~/.ssh/config"
              className="h-9 min-w-[240px] flex-1 rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 text-sm focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
            />
            <button
              disabled={sshLoading}
              onClick={() => void handleDiscoverSSH()}
              className={cn(
                'h-9 rounded-md px-4 text-sm font-medium whitespace-nowrap disabled:opacity-50',
                sshHosts.length > 0
                  ? 'border border-[var(--border-hairline)] bg-[var(--bg-surface)] text-[var(--text-primary)] hover:bg-[var(--bg-subtle)]'
                  : 'bg-zinc-900 text-white hover:bg-zinc-800 dark:bg-zinc-100 dark:text-zinc-950 dark:hover:bg-white',
              )}
            >
              {sshLoading ? '读取中...' : '扫描 OpenSSH 主机'}
            </button>
            {sshHosts.length > 0 && (
              <button
                disabled={sshLoading}
                onClick={() => void handleImportSSH()}
                className="h-9 rounded-md bg-zinc-900 px-4 text-sm font-medium whitespace-nowrap text-white hover:bg-zinc-800 disabled:opacity-50 dark:bg-zinc-100 dark:text-zinc-950 dark:hover:bg-white"
              >
                导入勾选并验证免密
              </button>
            )}
          </div>

          {sshHosts.length > 0 && (
            <div className="overflow-x-auto rounded-[10px] border border-[var(--border-hairline)]">
              <table className="w-full text-left text-sm">
                <thead className="border-b border-[var(--border-hairline)] bg-[var(--bg-subtle)] text-[13px] text-[var(--text-muted)]">
                  <tr>
                    <th className="w-10 px-3 py-2">选</th>
                    <th className="px-3 py-2">别名</th>
                    <th className="px-3 py-2">目标地址</th>
                    <th className="px-3 py-2">状态</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--border-hairline)]">
                  {sshHosts.map((h) => {
                    const isChecked = Boolean(selectedAliases[h.Profile.alias]);
                    return (
                      <tr
                        key={h.Profile.alias}
                        className={cn('transition', isChecked && 'bg-zinc-100/80 dark:bg-zinc-800/65')}
                      >
                        <td className="px-3 py-2">
                          <input
                            type="checkbox"
                            disabled={h.Existing || Boolean(h.Error)}
                            checked={isChecked}
                            onChange={(e) =>
                              setSelectedAliases((prev) => ({ ...prev, [h.Profile.alias]: e.target.checked }))
                            }
                            className="h-3.5 w-3.5 cursor-pointer accent-zinc-900 disabled:cursor-not-allowed dark:accent-zinc-100"
                          />
                        </td>
                      <td className="px-3 py-2 font-medium">{h.Profile.alias}</td>
                      <td className="px-3 py-2 font-mono text-[13px] text-[var(--text-muted)]">
                        {h.Username}@{h.Host}:{h.Port}
                      </td>
                      <td className="px-3 py-2 text-[13px]">
                        {h.Existing ? (
                          <span className="text-[var(--text-muted)]">已存在</span>
                        ) : h.Error ? (
                          <span className="text-red-600 dark:text-red-300">{h.Error}</span>
                        ) : (
                          <span className="text-[var(--ok-fg)]">可导入</span>
                        )}
                      </td>
                    </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}

      <ModalDialog
        open={newKeyOpen}
        onOpenChange={setNewKeyOpen}
        title="新建无密码短语 SSH 密钥"
        description="将在 ~/.ssh 下生成 Ed25519 密钥对并设置 0600 权限"
        maxWidth="max-w-md"
      >
        <div className="space-y-3 text-sm">
          <div>
            <label className="text-sm font-medium">密钥文件名</label>
            <input
              value={newKeyName}
              onChange={(e) => setNewKeyName(e.target.value)}
              className="mt-1 h-9 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 text-sm focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
            />
          </div>
          <div>
            <label className="text-sm font-medium">注释</label>
            <input
              value={newKeyComment}
              onChange={(e) => setNewKeyComment(e.target.value)}
              className="mt-1 h-9 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 text-sm focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
            />
          </div>
          <div className="flex justify-end gap-2 pt-2">
            <button
              onClick={() => setNewKeyOpen(false)}
              className="rounded-md border border-[var(--border-hairline)] px-3 py-1.5 text-sm"
            >
              取消
            </button>
            <button
              onClick={async () => {
                try {
                  const key = await api.createKey(newKeyName, newKeyComment);
                  setDefaultKey(key.path);
                  setNewKeyOpen(false);
                  onReload();
                  onNotify(`已创建密钥 ${key.name}`);
                } catch (err) {
                  onNotify(err instanceof Error ? err.message : String(err), true);
                }
              }}
              className="rounded-md bg-zinc-900 px-3.5 py-1.5 text-sm font-medium text-white hover:bg-zinc-800 dark:bg-zinc-100 dark:text-zinc-950 dark:hover:bg-white"
            >
              创建密钥
            </button>
          </div>
        </div>
      </ModalDialog>
    </div>
  );
}

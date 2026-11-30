import { useEffect, useState } from 'react';
import { api } from '../api';
import type { DeviceInput, DeviceView, SSHKey } from '../types';
import { BaseSelect, BaseSwitch, ModalDialog } from './ui';

export function DeviceEditModal({
  device,
  keys,
  open,
  onClose,
  onSaved,
  onNotify,
}: {
  device: DeviceView | null;
  keys: SSHKey[];
  open: boolean;
  onClose: () => void;
  onSaved: () => void;
  onNotify: (msg: string, isError?: boolean) => void;
}) {
  const [busy, setBusy] = useState(false);
  const [form, setForm] = useState<DeviceInput>({
    id: '',
    name: '',
    host: '',
    port: 22,
    username: 'root',
    keyPath: '',
    group: '',
    notes: '',
    enabled: true,
  });

  useEffect(() => {
    if (!device || !open) return;
    const d = device.device;
    setForm({
      id: d.id,
      sshProfile: d.ssh_profile,
      name: d.name,
      host: d.host,
      port: d.port || 22,
      username: d.username || 'root',
      keyPath: d.key_path ?? '',
      group: d.group ?? '',
      notes: d.notes ?? '',
      enabled: d.enabled,
    });
  }, [device, open]);

  if (!device) return null;

  const usableKeys = keys.filter((k) => k.exists && !k.encrypted);

  const handleSave = async () => {
    if (!form.host.trim()) {
      onNotify('请填写主机 / IP', true);
      return;
    }
    setBusy(true);
    try {
      const saved = await api.saveDevice({
        ...form,
        name: form.name.trim() || form.host.trim(),
        host: form.host.trim(),
        username: form.username.trim() || 'root',
        port: Number(form.port) || 22,
        group: form.group.trim(),
        notes: form.notes.trim(),
      });
      onSaved();
      onClose();
      onNotify(`已更新设备 ${saved.device.name}`);
    } catch (err) {
      onNotify(err instanceof Error ? err.message : String(err), true);
    } finally {
      setBusy(false);
    }
  };

  return (
    <ModalDialog
      open={open}
      onOpenChange={(o) => !o && onClose()}
      title={`编辑设备 · ${device.device.name}`}
      description={
        device.device.ssh_profile?.alias
          ? `来自 OpenSSH 配置 (${device.device.ssh_profile.alias})`
          : `${device.device.username}@${device.device.host}:${device.device.port}`
      }
      maxWidth="max-w-lg"
    >
      <div className="space-y-3 text-sm">
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div>
            <label className="font-medium text-[var(--text-primary)]">名称</label>
            <input
              value={form.name}
              onChange={(e) => setForm({ ...form, name: e.target.value })}
              placeholder="留空默认使用 IP"
              className="mt-1 h-9 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 text-sm focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
            />
          </div>
          <div>
            <label className="font-medium text-[var(--text-primary)]">主机 / IP *</label>
            <input
              value={form.host}
              onChange={(e) => setForm({ ...form, host: e.target.value })}
              placeholder="10.0.0.10"
              className="mt-1 h-9 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 font-mono text-sm focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
            />
          </div>
          <div>
            <label className="font-medium text-[var(--text-primary)]">用户名</label>
            <input
              value={form.username}
              onChange={(e) => setForm({ ...form, username: e.target.value })}
              className="mt-1 h-9 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 text-sm focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
            />
          </div>
          <div>
            <label className="font-medium text-[var(--text-primary)]">端口</label>
            <input
              type="number"
              min={1}
              max={65535}
              value={form.port}
              onChange={(e) => setForm({ ...form, port: Number(e.target.value) || 22 })}
              className="mt-1 h-9 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 text-sm tabular-nums focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
            />
          </div>
        </div>

        <div>
          <label className="font-medium text-[var(--text-primary)]">标签 / 分组（逗号分隔）</label>
          <input
            value={form.group}
            onChange={(e) => setForm({ ...form, group: e.target.value })}
            placeholder="例如 train, a3, bj-dc1"
            className="mt-1 h-9 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 text-sm focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
          />
        </div>

        <div>
          <label className="font-medium text-[var(--text-primary)]">SSH 私钥</label>
          <div className="mt-1">
            <BaseSelect
              className="w-full"
              value={form.keyPath}
              onValueChange={(v) => setForm({ ...form, keyPath: v })}
              options={[
                { value: '', label: '自动选择 / 遵循全局默认' },
                ...usableKeys.map((k) => ({ value: k.path, label: k.name })),
              ]}
            />
          </div>
        </div>

        <div>
          <label className="font-medium text-[var(--text-primary)]">备注</label>
          <input
            value={form.notes}
            onChange={(e) => setForm({ ...form, notes: e.target.value })}
            placeholder="可选备注信息"
            className="mt-1 h-9 w-full rounded-md border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3 text-sm focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12"
          />
        </div>

        <div className="pt-1">
          <BaseSwitch
            checked={form.enabled}
            label="启用定时巡检"
            onCheckedChange={(checked) => setForm({ ...form, enabled: checked })}
          />
        </div>
      </div>

      <div className="mt-5 flex justify-end gap-2">
        <button
          onClick={onClose}
          className="rounded-md border border-[var(--border-hairline)] px-3.5 py-1.5 text-sm font-medium text-[var(--text-muted)] hover:bg-[var(--bg-subtle)]"
        >
          取消
        </button>
        <button
          disabled={busy}
          onClick={() => void handleSave()}
          className="rounded-md bg-zinc-900 px-4 py-1.5 text-sm font-medium text-white hover:bg-zinc-800 disabled:opacity-50 dark:bg-zinc-100 dark:text-zinc-950 dark:hover:bg-white"
        >
          {busy ? '保存中...' : '保存修改'}
        </button>
      </div>
    </ModalDialog>
  );
}

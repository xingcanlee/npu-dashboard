import type {
  Activity,
  BatchImportResult,
  BootstrapPayload,
  ConnectionResult,
  DeviceInput,
  DeviceStatus,
  DeviceView,
  DraftRowInput,
  HealthStatus,
  IdleReport,
  ImportDraftDetail,
  ImportDraftSummary,
  Settings,
  SSHHost,
  SSHKey,
  UpdateStatus,
} from './types';

export class ApiError extends Error {
  code: string;
  hint?: string;
  constructor(code: string, message: string, hint?: string) {
    super(message);
    this.code = code;
    this.hint = hint;
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    credentials: 'same-origin',
    headers: {
      ...(init?.body && !(init.body instanceof FormData) ? { 'Content-Type': 'application/json' } : {}),
      ...(init?.headers ?? {}),
    },
    ...init,
  });
  const payload = await res.json().catch(() => null);
  if (!payload || typeof payload !== 'object') {
    throw new ApiError('network', `服务返回异常状态 (${res.status})`);
  }
  if (!payload.ok) {
    const err = payload.error ?? {};
    throw new ApiError(err.code || 'internal', err.message || '请求失败', err.hint);
  }
  return payload.data as T;
}

export const api = {
  bootstrap: (opts?: { passive?: boolean }) =>
    request<BootstrapPayload>(opts?.passive ? '/api/bootstrap?passive=1' : '/api/bootstrap'),
  pingActivity: () => request<HealthStatus>('/api/activity/ping', { method: 'POST' }),
  refreshAll: (wait = false) => request<DeviceView[] | { refreshing: boolean }>(`/api/refresh${wait ? '?wait=1' : ''}`, { method: 'POST' }),
  refreshDevice: (id: string) => request<DeviceStatus>(`/api/devices/${encodeURIComponent(id)}/refresh`, { method: 'POST' }),
  saveDevice: (inData: DeviceInput) =>
    inData.id
      ? request<DeviceView>(`/api/devices/${encodeURIComponent(inData.id)}`, { method: 'PUT', body: JSON.stringify(inData) })
      : request<DeviceView>('/api/devices', { method: 'POST', body: JSON.stringify(inData) }),
  deleteDevice: (id: string) => request<{ deleted: string }>(`/api/devices/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  batchDevices: (req: {
    action: 'delete' | 'update' | 'enable' | 'disable' | 'refresh' | 'verify';
    ids: string[];
    patch?: {
      group?: string;
      username?: string;
      port?: number;
      keyPath?: string;
      notes?: string;
    };
  }) =>
    request<{
      total: number;
      succeeded: number;
      failed: number;
      results: Array<{ id: string; name?: string; ok: boolean; error?: string }>;
    }>('/api/devices/batch', { method: 'POST', body: JSON.stringify(req) }),
  setEnabled: (id: string, enabled: boolean) =>
    request<DeviceView>(`/api/devices/${encodeURIComponent(id)}/enabled`, { method: 'POST', body: JSON.stringify({ enabled }) }),
  verifyDevice: (id: string) => request<ConnectionResult>(`/api/devices/${encodeURIComponent(id)}/verify`, { method: 'POST' }),
  installKey: (id: string, keyPath: string, password: string) =>
    request<ConnectionResult>(`/api/devices/${encodeURIComponent(id)}/install-key`, {
      method: 'POST',
      body: JSON.stringify({ keyPath, password }),
    }),
  resetHostkey: (id: string) => request<DeviceView>(`/api/devices/${encodeURIComponent(id)}/reset-hostkey`, { method: 'POST' }),
  idleReport: (hours: number) => request<IdleReport>(`/api/idle?hours=${hours}`),
  keys: () => request<SSHKey[]>('/api/keys'),
  createKey: (name: string, comment: string) =>
    request<SSHKey>('/api/keys', { method: 'POST', body: JSON.stringify({ name, comment }) }),
  discoverSSH: (configPath: string) =>
    request<SSHHost[]>('/api/ssh/discover', { method: 'POST', body: JSON.stringify({ configPath }) }),
  importSSH: (configPath: string, aliases: string[], verify: boolean) =>
    request<Array<{ alias: string; host: string; skipped?: boolean; ok: boolean; error?: string }>>('/api/ssh/import', {
      method: 'POST',
      body: JSON.stringify({ configPath, aliases, verify }),
    }),
  saveSettings: (s: Settings) => request<Settings>('/api/settings', { method: 'PUT', body: JSON.stringify(s) }),
  activity: () => request<Activity[]>('/api/activity'),
  drafts: () => request<ImportDraftSummary[]>('/api/drafts'),
  getDraft: (id: string) => request<ImportDraftDetail>(`/api/drafts/${encodeURIComponent(id)}`),
  saveDraft: (req: { id?: string; title: string; defaultKeyPath?: string; rows: DraftRowInput[] }) =>
    req.id
      ? request<ImportDraftDetail>(`/api/drafts/${encodeURIComponent(req.id)}`, { method: 'PUT', body: JSON.stringify(req) })
      : request<ImportDraftDetail>('/api/drafts', { method: 'POST', body: JSON.stringify(req) }),
  deleteDraft: (id: string) => request<{ deleted: string }>(`/api/drafts/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  applyDraft: (id: string, opts: { setupAuth: boolean; dryRun?: boolean; deleteAfter?: boolean }) =>
    request<{ draft: ImportDraftDetail; result: BatchImportResult }>(`/api/drafts/${encodeURIComponent(id)}/apply`, {
      method: 'POST',
      body: JSON.stringify(opts),
    }),
  updateStatus: () => request<UpdateStatus>('/api/update'),
  checkUpdate: () => request<UpdateStatus>('/api/update/check', { method: 'POST' }),
  applyUpdate: () => request<UpdateStatus>('/api/update/apply', { method: 'POST' }),
  ignoreUpdate: (version: string) =>
    request<UpdateStatus>('/api/update/ignore', { method: 'POST', body: JSON.stringify({ version }) }),
};

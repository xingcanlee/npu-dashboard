export interface SSHProfile {
  alias: string;
  configPath: string;
}

export interface Device {
  ssh_profile?: SSHProfile;
  id: string;
  name: string;
  host: string;
  port: number;
  username: string;
  key_path?: string;
  group?: string;
  notes?: string;
  enabled: boolean;
  key_installed: boolean;
  host_key_fingerprint?: string;
  created_at?: string;
  last_verified_at?: string;
  last_seen_at?: string;
  last_state?: string;
  last_error?: string;
}

export interface DeviceInput {
  sshProfile?: SSHProfile;
  id?: string;
  name: string;
  host: string;
  port: number;
  username: string;
  keyPath: string;
  group: string;
  notes: string;
  enabled: boolean;
}

export interface CardStatus {
  index: number;
  health: string;
  tempC: number;
  powerW: number;
  aiCorePct: number;
  hbmUsedMB: number;
  hbmTotalMB: number;
  busy: boolean;
  mine: boolean;
  otherBusy: boolean;
  processes: number;
}

export interface ChipStatus {
  index: number;
  die: number;
  physical: number;
  name: string;
  health: string;
  powerW: number;
  tempC: number;
  aiCorePct: number;
  hbmUsedMB: number;
  hbmTotalMB: number;
}

export interface NpuProcess {
  card: number;
  die: number;
  pid: number;
  name: string;
  memoryMB: number;
  container?: string;
  kind?: string;
  mine: boolean;
}

export interface ContainerInfo {
  id: string;
  shortId: string;
  name: string;
  status: string;
  image: string;
  source?: string;
  running: boolean;
  mine: boolean;
}

export interface DiskInfo {
  filesystem: string;
  size: string;
  used: string;
  available: string;
  percent: number;
  mount: string;
}

export interface DeviceStatus {
  id: string;
  name: string;
  host: string;
  username: string;
  group: string;
  enabled: boolean;
  state: string;
  online: boolean;
  error?: string;
  errorKind?: string;
  checkedAt: string;
  latencyMs: number;
  hostname?: string;
  os?: string;
  kernel?: string;
  uptime?: string;
  cpuCount: number;
  load1: number;
  load5: number;
  load15: number;
  memTotalMB: number;
  memUsedMB: number;
  npuVersion?: string;
  npuName?: string;
  npuChip?: string;
  npuSeries?: string;
  npuTflops: number;
  npuLatencyMs: number;
  boardId?: string;
  hostProduct?: string;
  soc?: string;
  problem?: string;
  warnings?: string[];
  cardTotal: number;
  cardIdle: number;
  cardBusy: number;
  mineCards: number;
  otherBusy: number;
  idleSince?: string;
  idleSeconds?: number;
  idleUnreachableMiss?: number;
  idleLastOkAt?: string;
  cards: CardStatus[];
  chips: ChipStatus[];
  processes: NpuProcess[];
  containers: ContainerInfo[];
  disks: DiskInfo[];
}

export interface SSHKey {
  id: string;
  name: string;
  path: string;
  type: string;
  fingerprint: string;
  publicKey: string;
  comment: string;
  encrypted: boolean;
  exists: boolean;
  source: string;
  error?: string;
}

export interface DeviceView {
  device: Device;
  status?: DeviceStatus;
  key?: SSHKey;
}

export interface Settings {
  refreshSeconds: number;
  idleAfterMinutes?: number;
  idleRefreshSeconds?: number;
  maxConcurrency?: number;
  port?: number;
  myKeywords: string;
  theme: 'auto' | 'light' | 'dark' | string;
  defaultKeyPath?: string;
  updatePolicy?: 'notify' | 'auto' | 'manual' | string;
  updateProxy?: 'auto' | 'system' | 'direct' | string;
  ignoredVersion?: string;
}

export interface ReleaseInfo {
  repo: string;
  currentVersion: string;
  latestVersion: string;
  tagName: string;
  name?: string;
  body?: string;
  publishedAt?: string;
  htmlUrl?: string;
  assetName: string;
  assetUrl?: string;
  checksumUrl?: string;
  assetFound: boolean;
  updateAvailable: boolean;
  checkedAt?: string;
  proxyRoute?: 'env' | 'system' | 'direct' | string;
  proxyUrl?: string;
}

export interface UpdateStatus {
  state:
    | 'idle'
    | 'checking'
    | 'available'
    | 'up_to_date'
    | 'downloading'
    | 'applying'
    | 'restarting'
    | 'error'
    | string;
  currentVersion: string;
  policy: 'notify' | 'auto' | 'manual' | string;
  proxyMode?: 'auto' | 'system' | 'direct' | string;
  lastProxyRoute?: 'env' | 'system' | 'direct' | string;
  lastProxyUrl?: string;
  ignoredVersion?: string;
  release?: ReleaseInfo;
  lastCheckedAt?: string;
  lastError?: string;
  message?: string;
}

export interface Activity {
  id: string;
  time: string;
  kind: string;
  deviceId?: string;
  deviceName?: string;
  message: string;
}

export interface HealthStatus {
  ok: boolean;
  running: boolean;
  pid: number;
  addr: string;
  version: string;
  startedAt: string;
  configPath?: string;
  refreshing: boolean;
  refreshDone?: number;
  refreshTotal?: number;
  lastRefreshAt?: string;
  pollingMode?: 'active' | 'idle' | 'paused' | string;
  effectiveRefreshSeconds?: number;
  lastActiveAt?: string;
}

export interface BootstrapPayload {
  bootstrap: {
    version: string;
    devices: DeviceView[];
    keys: SSHKey[];
    settings: Settings;
    activity: Activity[];
    configPath: string;
    homeDir: string;
  };
  health: HealthStatus;
  drafts: ImportDraftSummary[];
  update?: UpdateStatus;
}

export interface IdleRankEntry {
  deviceId: string;
  name: string;
  host: string;
  port: number;
  username: string;
  keyPath?: string;
  sshProfile?: SSHProfile;
  group?: string;
  series?: string;
  cardTotal: number;
  cardIdle: number;
  cardBusy: number;
  mineCards: number;
  otherBusy: number;
  state: 'idle' | 'busy' | 'offline' | 'unknown' | string;
  online: boolean;
  currentIdleSeconds: number | null;
  idleSince?: string;
  maxIdleSeconds: number;
  totalIdleSeconds: number;
  observedSeconds: number;
  idleRatio: number;
  lastBusyAt?: string;
  lastContainer?: string;
  currentContainers?: string[];
  unreachableMiss?: number;
  lastOkAt?: string;
}

export interface IdleReport {
  windowHours: number;
  generatedAt: string;
  machines: IdleRankEntry[];
}

export interface DraftRowInput {
  name: string;
  host: string;
  port: number;
  username: string;
  group?: string;
  keyPath?: string;
  password?: string;
  notes?: string;
  enabled: boolean;
}

export interface DraftRowView {
  rowIndex: number;
  name: string;
  host: string;
  port: number;
  username: string;
  group?: string;
  keyPath?: string;
  hasPassword: boolean;
  notes?: string;
  enabled: boolean;
  lastStatus?: string;
  lastError?: string;
  errorKind?: string;
  hint?: string;
}

export interface ImportDraftSummary {
  id: string;
  title: string;
  createdAt: string;
  updatedAt: string;
  status: string;
  rowCount: number;
  passwordCount: number;
  succeededCount?: number;
  failedCount?: number;
  defaultKeyPath?: string;
}

export interface BatchImportRowResult {
  rowIndex: number;
  name: string;
  host: string;
  port: number;
  username: string;
  deviceId?: string;
  action: string;
  authStatus: string;
  fingerprint?: string;
  passwordWiped?: boolean;
  ok: boolean;
  error?: string;
  errorKind?: string;
  hint?: string;
}

export interface BatchImportResult {
  source: string;
  dryRun?: boolean;
  setupAuth: boolean;
  total: number;
  succeeded: number;
  failed: number;
  skipped: number;
  passwordsWiped: number;
  fileDeleted?: boolean;
  results: BatchImportRowResult[];
}

export interface ImportDraftDetail extends ImportDraftSummary {
  rows: DraftRowView[];
  lastResult?: BatchImportResult;
}

export interface ConnectionResult {
  ok: boolean;
  message: string;
  fingerprint?: string;
  device: DeviceView;
}

export interface SSHHost {
  Profile: SSHProfile;
  Host: string;
  Port: number;
  Username: string;
  IdentityFile: string;
  Existing: boolean;
  Error: string;
}

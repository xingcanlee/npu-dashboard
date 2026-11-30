export interface BatchTextDefaults {
  username: string;
  port: number;
  group: string;
  password: string;
}

export interface ParsedBatchRow {
  lineNo: number;
  name: string;
  host: string;
  port: number;
  username: string;
  group: string;
  keyPath: string;
  password: string;
  notes: string;
  enabled: boolean;
}

export interface BatchParseError {
  lineNo: number;
  raw: string;
  reason: string;
}

export interface BatchParseResult {
  rows: ParsedBatchRow[];
  errors: BatchParseError[];
  duplicates: string[];
}

export function splitDelimitedLine(line: string): string[] {
  if (line.includes('\t')) {
    return line.split('\t').map((cell) => cell.trim());
  }

  if (line.includes(',') || line.includes('，')) {
    const out: string[] = [];
    let buf = '';
    let inQuotes = false;
    let wasQuoted = false;

    for (let i = 0; i < line.length; i++) {
      const ch = line[i];
      if (ch === '"') {
        if (inQuotes && line[i + 1] === '"') {
          buf += '"';
          i++;
        } else {
          if (!inQuotes && buf.trim() === '') {
            buf = '';
            inQuotes = true;
            wasQuoted = true;
          } else if (inQuotes) {
            inQuotes = false;
          } else {
            buf += ch;
          }
        }
        continue;
      }

      if (!inQuotes && (ch === ',' || ch === '，')) {
        out.push(wasQuoted ? buf : buf.trim());
        buf = '';
        wasQuoted = false;
        continue;
      }

      if (!inQuotes && wasQuoted && /\s/.test(ch)) {
        continue;
      }

      buf += ch;
    }

    out.push(wasQuoted ? buf : buf.trim());
    return out;
  }

  return line.trim().split(/\s+/).filter(Boolean);
}

export function parseEndpoint(raw: string): {
  host: string;
  username?: string;
  port?: number;
  error?: string;
} {
  let rest = raw.trim();
  if (!rest) {
    return { host: '', error: '缺少主机 / IP' };
  }
  if (/\s/.test(rest)) {
    return { host: '', error: `主机名不能包含空格: ${raw}` };
  }

  let username: string | undefined;
  const atIdx = rest.lastIndexOf('@');
  if (atIdx !== -1) {
    const userPart = rest.slice(0, atIdx).trim();
    const hostPart = rest.slice(atIdx + 1).trim();
    if (!userPart || !hostPart) {
      return { host: '', error: `user@host 格式有误: ${raw}` };
    }
    username = userPart;
    rest = hostPart;
  }

  let host = rest;
  let portStr = '';

  if (rest.startsWith('[')) {
    const closeIdx = rest.indexOf(']');
    if (closeIdx === -1) {
      return { host: '', error: `IPv6 地址括号未闭合: ${raw}` };
    }
    host = rest.slice(1, closeIdx);
    const tail = rest.slice(closeIdx + 1);
    if (tail) {
      if (!tail.startsWith(':')) {
        return { host: '', error: `主机格式有误: ${raw}` };
      }
      portStr = tail.slice(1);
    }
  } else {
    const firstColon = rest.indexOf(':');
    const lastColon = rest.lastIndexOf(':');
    // Only split host:port when there is a single colon (raw IPv6 without [] stays intact)
    if (firstColon !== -1 && firstColon === lastColon) {
      host = rest.slice(0, lastColon);
      portStr = rest.slice(lastColon + 1);
    }
  }

  if (!host || /\s/.test(host)) {
    return { host: '', error: `主机 / IP 无效: ${raw}` };
  }

  let port: number | undefined;
  if (portStr !== '') {
    if (!/^\d+$/.test(portStr)) {
      return { host: '', error: `端口无效: ${portStr}` };
    }
    const n = Number(portStr);
    if (!Number.isInteger(n) || n < 1 || n > 65535) {
      return { host: '', error: `端口超出范围 (1-65535): ${portStr}` };
    }
    port = n;
  }

  return { host, username, port };
}

function validatePortValue(raw: string): { port?: number; error?: string } {
  const trimmed = raw.trim();
  if (!trimmed) return {};
  if (!/^\d+$/.test(trimmed)) {
    return { error: `端口无效: ${trimmed}` };
  }
  const n = Number(trimmed);
  if (!Number.isInteger(n) || n < 1 || n > 65535) {
    return { error: `端口超出范围 (1-65535): ${trimmed}` };
  }
  return { port: n };
}

export function parseBatchText(text: string, defaults: BatchTextDefaults): BatchParseResult {
  const lines = text.split(/\r?\n/);
  const rows: ParsedBatchRow[] = [];
  const errors: BatchParseError[] = [];
  const duplicates: string[] = [];
  const seenKeys = new Set<string>();
  const dupSet = new Set<string>();

  const defaultUser = defaults.username.trim() || 'root';
  const defaultPort = Number.isInteger(defaults.port) && defaults.port >= 1 && defaults.port <= 65535 ? defaults.port : 22;
  const defaultGroup = defaults.group.trim();
  const defaultPassword = defaults.password;

  let seenContentLine = false;

  for (let i = 0; i < lines.length; i++) {
    const lineNo = i + 1;
    const trimmed = lines[i].trim();
    if (!trimmed || trimmed.startsWith('#') || trimmed.startsWith('//')) {
      continue;
    }

    const cols = splitDelimitedLine(lines[i]);
    if (cols.length === 0 || cols.every((c) => c === '')) {
      continue;
    }

    if (
      !seenContentLine &&
      cols.length >= 2 &&
      /^(host|ip|hostname|主机|主机\s*\/\s*ip|名称|name)$/i.test(cols[0])
    ) {
      seenContentLine = true;
      continue;
    }
    seenContentLine = true;

    if (cols.length >= 7) {
      const endpoint = parseEndpoint(cols[1] ?? '');
      if (endpoint.error) {
        errors.push({ lineNo, raw: trimmed, reason: endpoint.error });
        continue;
      }
      const portCheck = validatePortValue(cols[2] ?? '');
      if (portCheck.error) {
        errors.push({ lineNo, raw: trimmed, reason: portCheck.error });
        continue;
      }
      const port = portCheck.port ?? endpoint.port ?? defaultPort;
      const username = (cols[3] ?? '').trim() || endpoint.username || defaultUser;
      const name = (cols[0] ?? '').trim() || endpoint.host;
      const group = (cols[4] ?? '').trim() || defaultGroup;
      const keyPath = (cols[5] ?? '').trim();
      const password = cols[6] !== undefined && cols[6] !== '' ? cols[6] : defaultPassword;
      const notes = (cols[7] ?? '').trim();
      const enabledRaw = (cols[8] ?? '').trim();
      const enabled = enabledRaw ? !/^(false|0|no|off|disabled)$/i.test(enabledRaw) : true;

      const dupKey = `${endpoint.host.toLowerCase()}:${port}`;
      if (seenKeys.has(dupKey) && !dupSet.has(dupKey)) {
        dupSet.add(dupKey);
        duplicates.push(`${endpoint.host}:${port}`);
      }
      seenKeys.add(dupKey);

      rows.push({
        lineNo,
        name,
        host: endpoint.host,
        port,
        username,
        group,
        keyPath,
        password,
        notes,
        enabled,
      });
      continue;
    }

    const endpoint = parseEndpoint(cols[0] ?? '');
    if (endpoint.error) {
      errors.push({ lineNo, raw: trimmed, reason: endpoint.error });
      continue;
    }
    const portCheck = validatePortValue(cols[3] ?? '');
    if (portCheck.error) {
      errors.push({ lineNo, raw: trimmed, reason: portCheck.error });
      continue;
    }

    const username = (cols[1] ?? '').trim() || endpoint.username || defaultUser;
    const password = cols[2] !== undefined && cols[2] !== '' ? cols[2] : defaultPassword;
    const port = portCheck.port ?? endpoint.port ?? defaultPort;
    const name = (cols[4] ?? '').trim() || endpoint.host;
    const group = (cols[5] ?? '').trim() || defaultGroup;

    const dupKey = `${endpoint.host.toLowerCase()}:${port}`;
    if (seenKeys.has(dupKey) && !dupSet.has(dupKey)) {
      dupSet.add(dupKey);
      duplicates.push(`${endpoint.host}:${port}`);
    }
    seenKeys.add(dupKey);

    rows.push({
      lineNo,
      name,
      host: endpoint.host,
      port,
      username,
      group,
      keyPath: '',
      password,
      notes: '',
      enabled: true,
    });
  }

  return { rows, errors, duplicates };
}

function quoteCsvField(value: string): string {
  if (!value) return '';
  if (/[,"，\t]|^\s|\s$/.test(value)) {
    return `"${value.replace(/"/g, '""')}"`;
  }
  return value;
}

export function formatRowsToBatchText(
  rows: Array<{
    name: string;
    host: string;
    port: number;
    username: string;
    group?: string;
    keyPath?: string;
    password?: string;
    notes?: string;
    enabled?: boolean;
  }>,
  defaults: BatchTextDefaults,
): string {
  const defaultUser = defaults.username.trim() || 'root';
  const defaultPort = Number.isInteger(defaults.port) && defaults.port >= 1 && defaults.port <= 65535 ? defaults.port : 22;
  const defaultGroup = defaults.group.trim();
  const defaultPassword = defaults.password;

  return rows
    .filter((r) => r.host.trim() !== '')
    .map((r) => {
      const host = r.host.trim();
      const user = r.username.trim() || defaultUser;
      const pwd = r.password ?? '';
      const port = r.port || defaultPort;
      const name = r.name.trim() || host;
      const group = (r.group ?? '').trim();
      const keyPath = (r.keyPath ?? '').trim();
      const notes = (r.notes ?? '').trim();
      const enabled = r.enabled !== false;

      if (keyPath || notes || !enabled) {
        const fields = [
          name,
          host,
          String(port),
          user,
          group,
          keyPath,
          pwd && pwd !== defaultPassword ? pwd : '',
          notes,
        ];
        if (!enabled) {
          fields.push('disabled');
        }
        return fields.map(quoteCsvField).join(', ');
      }

      const fields = [
        host,
        user !== defaultUser ? user : '',
        pwd && pwd !== defaultPassword ? pwd : '',
        port !== defaultPort ? String(port) : '',
        name !== host ? name : '',
        group && group !== defaultGroup ? group : '',
      ];

      while (fields.length > 1 && fields[fields.length - 1] === '') {
        fields.pop();
      }

      return fields.map(quoteCsvField).join(', ');
    })
    .join('\n');
}

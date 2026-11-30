import React, { useMemo } from 'react';
import { ArrowRight, Download, ExternalLink, RefreshCw, Sparkles } from 'lucide-react';
import type { UpdateStatus } from '../types';
import { formatProxyRoute, formatRelativeTime } from '../utils';
import { ModalDialog } from './ui';

function isSafeURL(raw: string): boolean {
  try {
    const parsed = new URL(raw);
    return parsed.protocol === 'https:' || parsed.protocol === 'http:';
  } catch {
    return false;
  }
}

function renderInlineMarkdown(text: string): React.ReactNode[] {
  const nodes: React.ReactNode[] = [];
  const tokenRe = /(`[^`]+`|\*\*[^*]+\*\*|\[[^\]]+\]\([^)]+\))/g;
  let lastIndex = 0;
  let key = 0;

  for (const match of text.matchAll(tokenRe)) {
    const idx = match.index ?? 0;
    if (idx > lastIndex) {
      nodes.push(text.slice(lastIndex, idx));
    }
    const token = match[0];
    if (token.startsWith('`') && token.endsWith('`')) {
      nodes.push(
        <code
          key={key++}
          className="rounded border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-1.5 py-0.5 font-mono text-xs text-[var(--text-primary)]"
        >
          {token.slice(1, -1)}
        </code>,
      );
    } else if (token.startsWith('**') && token.endsWith('**')) {
      nodes.push(
        <strong key={key++} className="font-semibold text-[var(--text-primary)]">
          {token.slice(2, -2)}
        </strong>,
      );
    } else if (token.startsWith('[')) {
      const m = token.match(/^\[([^\]]+)\]\(([^)]+)\)$/);
      if (m && isSafeURL(m[2])) {
        nodes.push(
          <a
            key={key++}
            href={m[2]}
            target="_blank"
            rel="noreferrer"
            className="underline decoration-zinc-400 underline-offset-2 hover:text-[var(--text-primary)]"
          >
            {m[1]}
          </a>,
        );
      } else {
        nodes.push(token);
      }
    }
    lastIndex = idx + token.length;
  }
  if (lastIndex < text.length) {
    nodes.push(text.slice(lastIndex));
  }
  return nodes;
}

function ReleaseNotesBody({ markdown }: { markdown: string }) {
  const blocks = useMemo(() => {
    const lines = markdown.replace(/\r\n/g, '\n').split('\n');
    const out: Array<
      | { kind: 'h1' | 'h2' | 'h3'; text: string }
      | { kind: 'ul' | 'ol'; items: string[] }
      | { kind: 'p'; text: string }
    > = [];

    let listKind: 'ul' | 'ol' | null = null;
    let listItems: string[] = [];
    const flushList = () => {
      if (listKind && listItems.length > 0) {
        out.push({ kind: listKind, items: listItems });
      }
      listKind = null;
      listItems = [];
    };

    for (const rawLine of lines) {
      const line = rawLine.trim();
      if (!line) {
        flushList();
        continue;
      }
      if (line.startsWith('### ')) {
        flushList();
        out.push({ kind: 'h3', text: line.slice(4).trim() });
      } else if (line.startsWith('## ')) {
        flushList();
        out.push({ kind: 'h2', text: line.slice(3).trim() });
      } else if (line.startsWith('# ')) {
        flushList();
        out.push({ kind: 'h1', text: line.slice(2).trim() });
      } else if (/^[-*]\s+/.test(line)) {
        if (listKind !== 'ul') {
          flushList();
          listKind = 'ul';
        }
        listItems.push(line.replace(/^[-*]\s+/, ''));
      } else if (/^\d+\.\s+/.test(line)) {
        if (listKind !== 'ol') {
          flushList();
          listKind = 'ol';
        }
        listItems.push(line.replace(/^\d+\.\s+/, ''));
      } else {
        flushList();
        const prev = out[out.length - 1];
        if (prev && prev.kind === 'p') {
          prev.text = `${prev.text} ${line}`;
        } else {
          out.push({ kind: 'p', text: line });
        }
      }
    }
    flushList();
    return out;
  }, [markdown]);

  if (!markdown.trim()) {
    return (
      <div className="py-8 text-center text-sm text-[var(--text-muted)]">
        当前 Release 暂无更新日志，可点击右上角前往 GitHub Release 查看详情。
      </div>
    );
  }

  return (
    <div className="space-y-2.5 text-sm leading-relaxed text-[var(--text-primary)]">
      {blocks.map((b, idx) => {
        switch (b.kind) {
          case 'h1':
          case 'h2':
            return (
              <h3 key={idx} className="pt-1.5 text-[15px] font-semibold text-[var(--text-primary)] first:pt-0">
                {renderInlineMarkdown(b.text)}
              </h3>
            );
          case 'h3':
            return (
              <h4 key={idx} className="pt-1 text-sm font-semibold text-[var(--text-primary)]">
                {renderInlineMarkdown(b.text)}
              </h4>
            );
          case 'ul':
          case 'ol': {
            const ListTag = b.kind;
            return (
              <ListTag
                key={idx}
                className={`${b.kind === 'ul' ? 'list-disc' : 'list-decimal'} space-y-1 pl-5 text-[var(--text-muted)]`}
              >
                {b.items.map((item, i) => (
                  <li key={i}>{renderInlineMarkdown(item)}</li>
                ))}
              </ListTag>
            );
          }
          case 'p':
            return (
              <p key={idx} className="text-[var(--text-muted)]">
                {renderInlineMarkdown(b.text)}
              </p>
            );
        }
      })}
    </div>
  );
}

export function UpdateModal({
  open,
  onOpenChange,
  status,
  checking,
  applying,
  reconnecting,
  onCheck,
  onApply,
  onIgnore,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  status?: UpdateStatus;
  checking: boolean;
  applying: boolean;
  reconnecting: boolean;
  onCheck: () => void;
  onApply: () => void;
  onIgnore: (version: string) => void;
}) {
  const rel = status?.release;
  const current = status?.currentVersion || rel?.currentVersion || '2.2.0';
  const latest = rel?.latestVersion;
  const updateAvail = Boolean(rel?.updateAvailable);
  const busy =
    checking ||
    applying ||
    reconnecting ||
    status?.state === 'downloading' ||
    status?.state === 'applying' ||
    status?.state === 'restarting';

  const publishedText = useMemo(() => {
    if (!rel?.publishedAt) return '';
    const dt = new Date(rel.publishedAt);
    if (Number.isNaN(dt.getTime())) return rel.publishedAt;
    return dt.toLocaleDateString('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit' });
  }, [rel?.publishedAt]);
  const proxyRouteText = formatProxyRoute(status?.lastProxyRoute, status?.lastProxyUrl);

  return (
    <ModalDialog
      open={open}
      onOpenChange={(next) => {
        if (!busy) onOpenChange(next);
      }}
      title={updateAvail ? `发现新版本 v${latest}` : '版本与更新说明'}
      description={
        rel
          ? `发布日期 ${publishedText || '未知'} · 上次检查 ${formatRelativeTime(status?.lastCheckedAt)}${proxyRouteText ? ` · ${proxyRouteText}` : ''}`
          : proxyRouteText
            ? `检查并应用来自 GitHub Releases 的最新版本 · ${proxyRouteText}`
            : '检查并应用来自 GitHub Releases 的最新版本'
      }
      maxWidth="max-w-xl"
    >
      <div className="space-y-4">
        {/* Version banner */}
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3.5 py-2.5 text-sm">
          <div className="flex items-center gap-2 font-mono">
            <span className="rounded border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-2 py-0.5 text-xs font-medium text-[var(--text-primary)]">
              v{current}
            </span>
            {updateAvail && latest ? (
              <>
                <ArrowRight className="h-3.5 w-3.5 text-[var(--text-muted)]" />
                <span className="inline-flex items-center gap-1 rounded border border-[var(--ok-border)] bg-[var(--ok-bg)] px-2 py-0.5 text-xs font-semibold text-[var(--ok-fg)]">
                  <Sparkles className="h-3 w-3" />v{latest}
                </span>
              </>
            ) : rel ? (
              <span className="text-xs font-sans text-[var(--text-muted)]">当前已是最新版本</span>
            ) : (
              <span className="text-xs font-sans text-[var(--text-muted)]">尚未检查更新</span>
            )}
          </div>
          {rel?.htmlUrl && isSafeURL(rel.htmlUrl) && (
            <a
              href={rel.htmlUrl}
              target="_blank"
              rel="noreferrer"
              className="inline-flex items-center gap-1 text-[13px] text-[var(--text-muted)] hover:text-[var(--text-primary)] hover:underline"
            >
              GitHub Release <ExternalLink className="h-3.5 w-3.5" />
            </a>
          )}
        </div>

        {/* Live progress / error feedback */}
        {(busy || status?.state === 'error' || (updateAvail && rel && !rel.assetFound)) && (
          <div
            className={
              status?.state === 'error' || (updateAvail && rel && !rel.assetFound)
                ? 'rounded-lg border border-red-500/25 bg-red-500/5 px-3.5 py-2.5 text-sm text-red-600 dark:text-red-400'
                : 'flex items-center gap-2 rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-canvas)] px-3.5 py-2.5 text-sm text-[var(--text-primary)]'
            }
          >
            {busy && <RefreshCw className="h-4 w-4 shrink-0 animate-spin" />}
            <span>
              {reconnecting
                ? '更新包已就绪，正在重启后台服务并等待重新连接...'
                : checking
                  ? '正在从 GitHub Releases 获取最新版本信息...'
                  : status?.state === 'error'
                    ? status.lastError || status.message || '检查或更新失败'
                    : updateAvail && rel && !rel.assetFound
                      ? `Release ${rel.tagName} 中暂未包含当前平台安装包（${rel.assetName}），请稍后刷新或前往 GitHub 手动下载。`
                      : status?.message || '正在处理更新...'}
            </span>
          </div>
        )}

        {/* Release notes body */}
        <div className="max-h-[340px] overflow-y-auto rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-canvas)] p-4">
          <ReleaseNotesBody markdown={rel?.body ?? ''} />
        </div>

        {/* Footer actions */}
        <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
          <div>
            {updateAvail && latest && !busy && (
              <button
                onClick={() => onIgnore(latest)}
                className="rounded-md px-2.5 py-1.5 text-sm text-[var(--text-muted)] transition hover:bg-[var(--bg-subtle)] hover:text-[var(--text-primary)]"
              >
                忽略此版本
              </button>
            )}
          </div>
          <div className="flex items-center gap-2">
            {updateAvail ? (
              <>
                <button
                  disabled={busy}
                  onClick={() => onOpenChange(false)}
                  className="rounded-md border border-[var(--border-hairline)] px-3.5 py-1.5 text-sm font-medium text-[var(--text-muted)] transition hover:bg-[var(--bg-subtle)] disabled:opacity-50"
                >
                  稍后
                </button>
                <button
                  disabled={busy || !rel?.assetFound}
                  onClick={onApply}
                  className="inline-flex items-center gap-1.5 rounded-md bg-zinc-900 px-4 py-1.5 text-sm font-medium text-white transition hover:bg-zinc-800 active:scale-[0.97] disabled:opacity-50 dark:bg-zinc-100 dark:text-zinc-950 dark:hover:bg-white"
                >
                  <Download className="h-3.5 w-3.5" />
                  立即更新并重启
                </button>
              </>
            ) : (
              <>
                <button
                  disabled={busy}
                  onClick={onCheck}
                  className="inline-flex items-center gap-1.5 rounded-md border border-[var(--border-hairline)] px-3.5 py-1.5 text-sm font-medium text-[var(--text-primary)] transition hover:bg-[var(--bg-subtle)] disabled:opacity-50"
                >
                  <RefreshCw className={checking ? 'h-3.5 w-3.5 animate-spin' : 'h-3.5 w-3.5'} />
                  检查更新
                </button>
                <button
                  disabled={busy}
                  onClick={() => onOpenChange(false)}
                  className="rounded-md bg-zinc-900 px-4 py-1.5 text-sm font-medium text-white transition hover:bg-zinc-800 disabled:opacity-50 dark:bg-zinc-100 dark:text-zinc-950 dark:hover:bg-white"
                >
                  关闭
                </button>
              </>
            )}
          </div>
        </div>
      </div>
    </ModalDialog>
  );
}

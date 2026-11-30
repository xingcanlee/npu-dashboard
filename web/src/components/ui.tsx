import React from 'react';
import { Dialog } from '@base-ui/react/dialog';
import { Tabs } from '@base-ui/react/tabs';
import { Select } from '@base-ui/react/select';
import { Switch } from '@base-ui/react/switch';
import { Tooltip } from '@base-ui/react/tooltip';
import { Check, ChevronDown, X } from 'lucide-react';
import { cn } from '../utils';

export function ModalDialog({
  open,
  onOpenChange,
  title,
  description,
  maxWidth = 'max-w-2xl',
  children,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description?: string;
  maxWidth?: string;
  children: React.ReactNode;
}) {
  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Backdrop className="fixed inset-0 z-40 bg-zinc-950/45 backdrop-blur-[2px] transition-opacity duration-200 ease-out data-[starting-style]:opacity-0 data-[ending-style]:opacity-0" />
        <Dialog.Popup
          className={cn(
            'fixed left-1/2 top-1/2 z-50 w-[calc(100vw-2rem)] -translate-x-1/2 -translate-y-1/2 rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5 shadow-2xl outline-none',
            'max-h-[90vh] overflow-y-auto transition-all duration-200 ease-[cubic-bezier(0.16,1,0.3,1)] data-[starting-style]:scale-95 data-[starting-style]:opacity-0 data-[ending-style]:scale-95 data-[ending-style]:opacity-0',
            maxWidth,
          )}
        >
          <div className="mb-4 flex items-start justify-between gap-4 border-b border-[var(--border-hairline)] pb-3">
            <div>
              <Dialog.Title className="text-base font-semibold tracking-tight text-[var(--text-primary)]">
                {title}
              </Dialog.Title>
              {description && (
                <Dialog.Description className="mt-1 text-sm text-[var(--text-muted)]">
                  {description}
                </Dialog.Description>
              )}
            </div>
            <Dialog.Close className="rounded-md p-1 text-[var(--text-muted)] transition hover:bg-[var(--bg-subtle)] hover:text-[var(--text-primary)]">
              <X className="h-4 w-4" />
            </Dialog.Close>
          </div>
          {children}
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

export function SlideDrawer({
  open,
  onOpenChange,
  title,
  description,
  headerExtra,
  children,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description?: string;
  headerExtra?: React.ReactNode;
  children: React.ReactNode;
}) {
  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Backdrop className="fixed inset-0 z-40 bg-zinc-950/40 backdrop-blur-[2px] transition-opacity duration-240 ease-out data-[starting-style]:opacity-0 data-[ending-style]:opacity-0" />
        <Dialog.Popup
          className={cn(
            'fixed right-0 top-0 z-50 flex h-full w-full max-w-3xl flex-col border-l border-[var(--border-hairline)] bg-[var(--bg-surface)] shadow-2xl outline-none',
            'transition-transform duration-240 ease-[cubic-bezier(0.16,1,0.3,1)] data-[starting-style]:translate-x-full data-[ending-style]:translate-x-full',
          )}
        >
          <div className="flex items-start justify-between gap-4 border-b border-[var(--border-hairline)] bg-[var(--bg-sidebar)] px-6 py-4">
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-2.5">
                <Dialog.Title className="truncate text-lg font-semibold tracking-tight text-[var(--text-primary)]">
                  {title}
                </Dialog.Title>
                {headerExtra}
              </div>
              {description && (
                <Dialog.Description className="mt-1 font-mono text-sm text-[var(--text-muted)]">
                  {description}
                </Dialog.Description>
              )}
            </div>
            <Dialog.Close className="rounded-md p-1.5 text-[var(--text-muted)] transition hover:bg-[var(--bg-subtle)] hover:text-[var(--text-primary)]">
              <X className="h-4 w-4" />
            </Dialog.Close>
          </div>
          <div className="flex-1 overflow-y-auto px-6 py-5">{children}</div>
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

export function BaseSwitch({
  checked,
  onCheckedChange,
  label,
}: {
  checked: boolean;
  onCheckedChange: (checked: boolean) => void;
  label?: string;
}) {
  return (
    <label className="inline-flex cursor-pointer items-center gap-2 text-sm font-medium text-[var(--text-primary)]">
      <Switch.Root
        checked={checked}
        onCheckedChange={onCheckedChange}
        className="relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border border-[var(--border-hairline)] bg-zinc-200 p-0.5 transition-colors data-[checked]:border-zinc-900 data-[checked]:bg-zinc-900 dark:bg-zinc-800 dark:data-[checked]:border-zinc-100 dark:data-[checked]:bg-zinc-100"
      >
        <Switch.Thumb className="block h-3.5 w-3.5 rounded-full bg-white shadow-xs transition-transform data-[checked]:translate-x-4 dark:data-[checked]:bg-zinc-950" />
      </Switch.Root>
      {label && <span>{label}</span>}
    </label>
  );
}

export interface SelectOption {
  value: string;
  label: string;
}

export function BaseSelect({
  value,
  onValueChange,
  options,
  placeholder = '请选择',
  className,
  disabled = false,
}: {
  value: string;
  onValueChange: (val: string) => void;
  options: SelectOption[];
  placeholder?: string;
  className?: string;
  disabled?: boolean;
}) {
  const current = options.find((o) => o.value === value);
  return (
    <Select.Root
      value={value}
      disabled={disabled}
      onValueChange={(v) => {
        if (typeof v === 'string') onValueChange(v);
      }}
    >
      <Select.Trigger
        className={cn(
          'group inline-flex h-9 min-w-0 items-center justify-between gap-1.5 overflow-hidden rounded-md border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-2.5 text-sm font-medium text-[var(--text-primary)] transition hover:border-zinc-400 focus:border-zinc-500 focus:ring-2 focus:ring-zinc-900/10 focus:outline-none disabled:cursor-not-allowed disabled:opacity-50 dark:hover:border-zinc-600 dark:focus:border-zinc-400 dark:focus:ring-zinc-100/12',
          className,
        )}
      >
        <Select.Value className="min-w-0 flex-1 truncate whitespace-nowrap text-left">
          {current ? current.label : <span className="text-[var(--text-muted)]">{placeholder}</span>}
        </Select.Value>
        <Select.Icon className="shrink-0 text-[var(--text-muted)]">
          <ChevronDown className="h-3.5 w-3.5 transition-transform duration-150 group-data-[popup-open]:rotate-180" />
        </Select.Icon>
      </Select.Trigger>
      <Select.Portal>
        <Select.Positioner sideOffset={4} className="z-50">
          <Select.Popup className="min-w-[180px] origin-top rounded-[10px] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-1 shadow-xl outline-none transition-all duration-150 ease-out data-[starting-style]:-translate-y-1 data-[starting-style]:scale-95 data-[starting-style]:opacity-0 data-[ending-style]:scale-95 data-[ending-style]:opacity-0">
            <Select.List className="max-h-60 overflow-y-auto">
              {options.map((opt) => (
                <Select.Item
                  key={opt.value}
                  value={opt.value}
                  className="flex cursor-pointer items-center justify-between gap-2 rounded-md px-2.5 py-1.5 text-sm text-[var(--text-primary)] outline-none select-none transition-colors duration-100 data-[highlighted]:bg-[var(--bg-subtle)]"
                >
                  <Select.ItemText>{opt.label}</Select.ItemText>
                  <Select.ItemIndicator>
                    <Check className="h-3.5 w-3.5 text-[var(--text-primary)]" />
                  </Select.ItemIndicator>
                </Select.Item>
              ))}
            </Select.List>
          </Select.Popup>
        </Select.Positioner>
      </Select.Portal>
    </Select.Root>
  );
}

export function BaseTabs({
  value,
  onValueChange,
  items,
}: {
  value: string;
  onValueChange: (v: string) => void;
  items: Array<{ value: string; label: string; badge?: number | string }>;
}) {
  return (
    <Tabs.Root
      value={value}
      onValueChange={(v) => {
        if (typeof v === 'string') onValueChange(v);
      }}
    >
      <Tabs.List className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-subtle)] p-1">
        {items.map((item) => (
          <Tabs.Tab
            key={item.value}
            value={item.value}
            className="inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 text-sm font-medium whitespace-nowrap text-[var(--text-muted)] transition duration-150 outline-none hover:text-[var(--text-primary)] active:scale-[0.98] data-[active]:bg-[var(--bg-surface)] data-[active]:text-[var(--text-primary)] data-[active]:shadow-xs"
          >
            <span>{item.label}</span>
            {item.badge !== undefined && (
              <span className="rounded-full bg-[var(--bg-subtle)] px-1.5 py-0.5 text-xs tabular-nums text-[var(--text-muted)]">
                {item.badge}
              </span>
            )}
          </Tabs.Tab>
        ))}
      </Tabs.List>
    </Tabs.Root>
  );
}

export function InfoTip({
  text,
  triggerClassName,
  children,
}: {
  text: string;
  triggerClassName?: string;
  children: React.ReactNode;
}) {
  return (
    <Tooltip.Provider delay={180}>
      <Tooltip.Root>
        <Tooltip.Trigger render={<span className={cn('inline-flex items-center', triggerClassName)} />}>
          {children}
        </Tooltip.Trigger>
        <Tooltip.Portal>
          <Tooltip.Positioner sideOffset={6} className="z-50">
            <Tooltip.Popup className="max-w-xs rounded-md border border-zinc-700/80 bg-zinc-900 px-2.5 py-1.5 text-[13px] font-medium text-zinc-100 shadow-lg transition-all duration-150 ease-out data-[starting-style]:scale-95 data-[starting-style]:opacity-0 data-[ending-style]:scale-95 data-[ending-style]:opacity-0 dark:border-zinc-700 dark:bg-zinc-800">
              {text}
            </Tooltip.Popup>
          </Tooltip.Positioner>
        </Tooltip.Portal>
      </Tooltip.Root>
    </Tooltip.Provider>
  );
}

export function StatusBadge({ state }: { state: string }) {
  const map: Record<string, { label: string; cls: string; dot: string }> = {
    online: {
      label: '在线',
      cls: 'bg-[var(--ok-bg)] text-[var(--ok-fg)] border-[var(--ok-border)]',
      dot: 'bg-[var(--ok-dot)]',
    },
    warning: {
      label: '告警',
      cls: 'bg-amber-500/10 text-amber-700 border-amber-500/25 dark:bg-amber-500/12 dark:text-amber-300 dark:border-amber-400/25',
      dot: 'bg-amber-500 dark:bg-amber-400',
    },
    offline: {
      label: '离线',
      cls: 'bg-red-500/10 text-red-700 border-red-600/20 dark:bg-red-500/12 dark:text-red-400 dark:border-red-500/25',
      dot: 'bg-red-600 dark:bg-red-400',
    },
    idle: {
      label: '空闲',
      cls: 'bg-[var(--ok-bg)] text-[var(--ok-fg)] border-[var(--ok-border)]',
      dot: 'bg-[var(--ok-dot)]',
    },
    busy: {
      label: '占用',
      cls: 'bg-amber-500/10 text-amber-700 border-amber-500/25 dark:bg-amber-500/12 dark:text-amber-300 dark:border-amber-400/25',
      dot: 'bg-amber-500 dark:bg-amber-400',
    },
    disabled: {
      label: '已停用',
      cls: 'bg-zinc-500/10 text-[var(--text-muted)] border-[var(--border-hairline)]',
      dot: 'bg-zinc-400 dark:bg-zinc-500',
    },
  };
  const item = map[state] ?? {
    label: state || '未知',
    cls: 'bg-zinc-500/10 text-[var(--text-muted)] border-[var(--border-hairline)]',
    dot: 'bg-zinc-400',
  };
  return (
    <span className={cn('inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-[13px] font-medium leading-none whitespace-nowrap', item.cls)}>
      <span className={cn('h-1.5 w-1.5 rounded-full', item.dot)} />
      {item.label}
    </span>
  );
}

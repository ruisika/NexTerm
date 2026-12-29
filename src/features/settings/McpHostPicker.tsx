import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { t } from "../../i18n";
import { assetApi, type Asset } from "../../ipc/commands";
import type { McpHostAccess } from "../../ipc/mcpApi";
import { describeError } from "../../ui/errorText";
import { withNote } from "../../ui/listText";

const MAX_HOSTS = 256;

function sshHostLabels(assets: Asset[]) {
  const labels = new Map<string, string>();
  for (const asset of assets) {
    if (asset.kind !== "ssh" || asset.deletedAt || !asset.host?.trim()) continue;
    const endpoint = [asset.username ? `${asset.username}@` : "", asset.host, asset.port ? `:${asset.port}` : ""].join("");
    labels.set(asset.id, withNote(asset.name, endpoint));
  }
  return labels;
}

export function useMcpSshHosts(enabled: boolean) {
  return useQuery({ queryKey: ["assets"], queryFn: () => assetApi.list(), enabled, select: sshHostLabels, retry: false });
}

type HostProps = {
  access: McpHostAccess;
  ssh: ReturnType<typeof useMcpSshHosts>;
};

export function McpHostSummary({ access, ssh }: HostProps) {
  return (
    <details className="nx-hint min-w-0 basis-full">
      <summary className="cursor-pointer break-words py-1 pointer-coarse:min-h-11">
        {withNote(t("Authorized hosts"), String(access.assetIds.length))} · <code>list_hosts</code>
        {access.exec && <> · <code>exec_command</code></>}
        {access.autoConnect && <> · {t("Connect unconnected hosts automatically")}</>}
      </summary>
      <ul className="max-h-36 overflow-y-auto pl-4">
        {access.assetIds.map((id) => (
          <li className="break-all" key={id}>{ssh.data?.get(id) ?? (ssh.isSuccess ? withNote(id, t("Unavailable")) : id)}</li>
        ))}
      </ul>
    </details>
  );
}

type PickerProps = HostProps & {
  onChange: (access: McpHostAccess) => void;
  readOnly: boolean;
  busy: boolean;
};

export function McpHostPicker({ access, onChange, ssh, readOnly, busy }: PickerProps) {
  const [query, setQuery] = useState("");
  const needle = query.trim().toLowerCase();
  const selected = new Set(access.assetIds);
  const matches = [...(ssh.data ?? [])].filter(([, label]) => label.toLowerCase().includes(needle));
  const toggle = (id: string) => {
    if (selected.has(id)) selected.delete(id);
    else if (selected.size < MAX_HOSTS) selected.add(id);
    onChange({ ...access, assetIds: [...selected] });
  };

  return (
    <fieldset className="min-w-0 basis-full rounded-lg border border-neutral-800/60 p-2 text-[12.5px] text-neutral-200" disabled={busy}>
      <legend className="px-1">{t("Choose hosts")} · <code>list_hosts</code></legend>
      <div className="flex flex-wrap items-center gap-2">
        <input
          className="nx-input nx-input-sm min-w-0 flex-1 basis-36"
          type="search"
          aria-label={t("Search hosts to authorize")}
          placeholder={t("Search hosts to authorize")}
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
        <span className="nx-hint" role="status">
          {selected.size ? `${t("{count} hosts selected", { count: selected.size })} / ${MAX_HOSTS}` : t("Choose at least one SSH asset")}
        </span>
      </div>
      {ssh.isError ? (
        <div role="alert" className="nx-hint mt-2 break-words">
          {t('Could not read: {error}. Choose "Refresh" to try again.', { error: describeError(ssh.error) })}{" "}
          <button type="button" className="nx-btn nx-btn-ghost nx-btn-sm" onClick={() => void ssh.refetch()}>{t("Refresh")}</button>
        </div>
      ) : ssh.isPending ? (
        <p role="status" className="nx-hint mt-2">{t("Loading…")}</p>
      ) : (
        <div className="mt-1 max-h-44 overflow-y-auto">
          {access.assetIds.filter((id) => !ssh.data.has(id)).map((id) => (
            <label key={id} className="flex cursor-pointer items-center gap-2 py-2 pointer-coarse:min-h-11">
              <input type="checkbox" checked onChange={() => toggle(id)} className="h-4 w-4 shrink-0" />
              <span className="break-all">{withNote(id, t("Unavailable"))}</span>
            </label>
          ))}
          {matches.map(([id, label]) => (
            <label key={id} className="flex cursor-pointer items-center gap-2 py-2 pointer-coarse:min-h-11">
              <input
                type="checkbox"
                className="h-4 w-4 shrink-0"
                checked={selected.has(id)}
                disabled={!selected.has(id) && selected.size >= MAX_HOSTS}
                onChange={() => toggle(id)}
              />
              <span className="break-all">{label}</span>
            </label>
          ))}
          {!matches.length && <p className="nx-hint py-2">{ssh.data.size ? t("No hosts match the filter") : t("No hosts available")}</p>}
        </div>
      )}
      <div className="mt-1 flex flex-wrap gap-x-4 border-t border-neutral-800/60 pt-1">
        <label className="flex cursor-pointer items-center gap-2 py-2 pointer-coarse:min-h-11">
          <input
            type="checkbox"
            className="h-4 w-4 shrink-0"
            aria-label={t("Run commands")}
            checked={access.exec}
            onChange={(e) => onChange({ ...access, exec: e.target.checked, autoConnect: false })}
          />
          <span>{t("Run commands")} · <code>exec_command</code></span>
        </label>
        <label className="flex cursor-pointer items-center gap-2 py-2 pointer-coarse:min-h-11">
          <input
            type="checkbox"
            className="h-4 w-4 shrink-0"
            aria-label={t("Connect unconnected hosts automatically")}
            checked={access.autoConnect}
            disabled={!access.exec || readOnly}
            onChange={(e) => onChange({ ...access, autoConnect: e.target.checked })}
          />
          <span>{t("Connect unconnected hosts automatically")}</span>
        </label>
      </div>
      <p className="nx-hint">
        {!access.exec || readOnly
          ? t("Auto-connect requires command execution and a token with write access.")
          : t("Auto-connect also requires permission under {settings}.", { settings: `${t("Production safety")} → ${t("AI opens terminals")}` })}
      </p>
      {access.autoConnect && <p className="nx-hint">{t("Connect manually once to confirm the current host settings and host key. Unlock the credential vault if the host uses it.")}</p>}
      {access.exec && !readOnly && <p className="nx-hint">{t("Shell commands can read or change files even without file tools.")}</p>}
    </fieldset>
  );
}

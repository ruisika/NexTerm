import { useQuery } from "@tanstack/react-query";
import { useAppLocked } from "../../../app/appLockState";
import { t } from "../../../i18n";
import { vaultApi, type Credential, type CredentialAccount } from "../../../ipc/commands";
import { IconEye, IconEyeOff, IconKey, IconLoader } from "../../../ui/icons";
import { LoadError } from "../../../ui/LoadError";
import { accountLogin, passwordAccounts } from "../../credentials/credentialAccounts";
import { useCredentialReveal } from "../../credentials/useCredentialReveal";
import { useVaultUnlock } from "../../credentials/useVaultUnlock";

// Only the asset IDs come from the tool. Resolve the current accounts against
// the signed-in user's vault and keep each reveal inside the expanded row.
export function AssetToolLogins({ assetIds }: { assetIds: string[] }) {
  const appLocked = useAppLocked();
  const unlock = useVaultUnlock();
  const status = useQuery({ queryKey: ["vault-status"], queryFn: () => vaultApi.status(), enabled: !appLocked });
  const credentials = useQuery({
    queryKey: ["credentials"],
    queryFn: () => vaultApi.listCredentials(),
    enabled: !appLocked && !!status.data?.unlocked,
  });

  if (appLocked) return null;
  if (status.isError) {
    return <LoadError title={t("Credential vault unavailable")} error={status.error} onRetry={() => void status.refetch()} />;
  }
  if (!status.data) return <span role="status">{t("Loading…")}</span>;
  if (!status.data.initialized) return <span className="nx-hint">{t("The credential vault is not set up yet")}</span>;
  if (!status.data.unlocked) {
    return (
      <div className="flex flex-wrap items-center gap-2 text-[var(--nx-fg-warning)]">
        {t("Credential vault locked")}
        <button type="button" className="nx-btn nx-btn-sm" onClick={() => void unlock()}>{t("Unlock")}</button>
      </div>
    );
  }
  if (credentials.isError) {
    return <LoadError title={t("Failed to load credential list")} error={credentials.error} onRetry={() => void credentials.refetch()} />;
  }
  if (credentials.isFetching || !credentials.data) return <span role="status">{t("Loading credentials…")}</span>;

  const accounts = new Map(passwordAccounts(credentials.data).map((login) => [login.account.id, login]));
  const matches = assetIds.flatMap((id) => accounts.get(id) ?? []);
  if (!matches.length) return <span className="nx-hint">{t("No assets use a saved password.")}</span>;

  return (
    <section className="min-w-0 rounded-md border border-neutral-800 px-2 py-1.5" aria-label={t("Asset logins")}>
      <div className="flex items-center gap-1 text-[11px] font-medium text-neutral-400">
        <IconKey size={12} /> {t("Asset logins")}
      </div>
      <ul className="max-h-64 divide-y divide-neutral-800 overflow-y-auto">
        {matches.map(({ account, credential }) => (
          <LoginRow key={account.id} account={account} credential={credential} />
        ))}
      </ul>
    </section>
  );
}

function LoginRow({ account, credential }: { account: CredentialAccount; credential: Credential }) {
  const { revealed, revealing, reveal, left } = useCredentialReveal(credential, account, false, true);
  return (
    <li className="py-1.5 last:pb-0">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <div className="min-w-0 flex-1 basis-28 break-all">
          <div className="font-medium text-neutral-200">{account.name}</div>
          <code className="text-[11px] text-neutral-400">{accountLogin(account)}</code>
        </div>
        <button
          type="button"
          className="nx-btn nx-btn-sm shrink-0"
          disabled={revealing}
          onClick={() => void reveal()}
        >
          {revealing ? <IconLoader className="animate-spin" size={12} /> : revealed ? <IconEyeOff size={12} /> : <IconEye size={12} />}
          {revealing ? t("Loading…") : revealed ? t("Hide password") : t("Show password")}
        </button>
      </div>
      {revealed && (
        <div className="mt-1" aria-live="off">
          <code className="block select-text rounded bg-neutral-950 px-2 py-1 whitespace-pre-wrap break-all text-neutral-200">
            {revealed.value || t("(empty)")}
          </code>
          <span className="text-[10.5px] text-[var(--nx-fg-warning)]">{t("Hides automatically in {left} s", { left })}</span>
        </div>
      )}
    </li>
  );
}

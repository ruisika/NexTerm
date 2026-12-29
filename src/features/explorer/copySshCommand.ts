import { isAppLocked } from "../../app/appLockState";
import { ensureVaultUnlocked, useUi } from "../../app/store";
import { t, translateMessage } from "../../i18n";
import { assetApi, vaultApi, type Asset } from "../../ipc/commands";
import { copyText } from "../../ui/clipboard";
import { copySecretText } from "../../ui/clipboardSecret";
import { describeError, ownError } from "../../ui/errorText";
import { previewRequest } from "./groupInheritance";
import { formatSshCommand, withSshPassword } from "./sshCommand";

async function sshIdentity(asset: Asset) {
  let { username, authKind, credId } = asset;
  let indirect = Boolean(asset.options?.jumpAssetId || asset.options?.proxy || asset.options?.proxyCommand);
  if (asset.groupId) {
    const [preview, groups] = await Promise.all([
      assetApi.inheritancePreview(previewRequest(asset, asset.groupId)),
      authKind?.trim() ? [] : assetApi.groupList(),
    ]);
    if (preview.error) throw ownError(translateMessage(preview.error));
    indirect ||= preview.fields.some((field) => field.applied && field.field === "jump");
    const user = preview.fields.find((field) => field.applied && field.field === "username");
    if (user) username = user.value;
    const auth = preview.fields.find((field) => field.applied && field.field === "auth");
    if (auth) {
      // Only the backend selects the source group. The preview's auth value is a display label.
      const group = groups.find((item) => item.id === auth.groupId);
      if (!group) throw ownError(t("The content was changed by another operation; refresh and try again"));
      authKind = group.defaultAuthKind ?? null;
      credId = group.defaultCredId ?? null;
    }
  }
  return { username, authKind, credId, indirect };
}

export async function copySshCommand(asset: Asset): Promise<void> {
  const { accountEpoch, workspaceRuntimeEpoch, pushToast } = useUi.getState();
  const stale = () => {
    const state = useUi.getState();
    return isAppLocked() || state.accountEpoch !== accountEpoch || state.workspaceRuntimeEpoch !== workspaceRuntimeEpoch;
  };
  try {
    const { username, authKind, credId, indirect } = await sshIdentity(asset);
    if (stale()) return;
    const command = formatSshCommand({ host: asset.host, port: asset.port, username });
    const inline = authKind === "password" && typeof asset.options?.password === "string" ? asset.options.password : "";
    if ((authKind === "password" || authKind === "keyboard-interactive") && (credId || inline)) {
      let password = inline;
      if (credId) {
        const unlocked = await ensureVaultUnlocked(t("Enter the protection password to unlock the credential vault"), workspaceRuntimeEpoch);
        if (!unlocked || stale()) return;
        const credential = await vaultApi.revealCredential(credId);
        if (stale()) return;
        if (credential.kind !== "password") throw ownError(t("Credential unavailable"));
        password = credential.value;
      }
      const secretCommand = withSshPassword(command, password);
      // Clipboard errors may contain the text that was passed to the OS.
      try {
        await copySecretText(secretCommand);
      } catch {
        throw ownError(t("Failed to write to the clipboard"));
      }
      if (!stale()) pushToast("success", t("Copied SSH command with password"));
    } else {
      await copyText(command);
      if (!stale()) pushToast("success", t("Copied SSH command: {command}", { command }));
    }
    if (indirect && !stale()) pushToast("info", t("This command omits the asset's jump host and proxy settings."));
  } catch (e) {
    if (!stale()) pushToast("error", t("Cannot copy: {value}", { value: describeError(e) }));
  }
}

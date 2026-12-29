import { t } from "../../i18n";
import type { Asset } from "../../ipc/commands";
import { shellQuote } from "../../lib/shellQuote";
import { ownError } from "../../ui/errorText";

export function sshCommandCopyable(asset: Pick<Asset, "kind" | "host">): boolean {
  return (asset.kind === "ssh" || asset.kind === "docker") && !!asset.host?.trim();
}

export function formatSshCommand(
  asset: Pick<Asset, "host" | "port" | "username">,
): string {
  const host = (asset.host ?? "").trim();
  // Match the SSH connector after group defaults have been applied.
  const username = asset.username?.trim() || "root";
  const port = asset.port || 22;
  if (!host || /[\s@]/.test(host) || !Number.isInteger(port) || port < 1 || port > 65535) {
    throw ownError(t("Enter a valid host address and port first"));
  }
  // Quoting alone cannot stop ssh from treating a leading dash as an option.
  if (username.startsWith("-")) throw ownError(t("The input is not valid. Check it and try again."));
  const target = `${username}@${host}`;
  checkTerminalArgument(target);
  const word = /^[a-zA-Z0-9._:@%+-]+$/.test(target) ? target : shellQuote(target);
  return port === 22 ? `ssh ${word}` : `ssh ${word} -p ${port}`;
}

export function withSshPassword(command: string, password: string): string {
  if (!password) throw ownError(t("Credential unavailable"));
  checkTerminalArgument(password);
  return `SSHPASS=${shellQuote(password)} sshpass -e ${command}`;
}

function checkTerminalArgument(value: string): void {
  if (/\p{Cc}/u.test(value)) throw ownError(t("Shell arguments cannot contain control characters"));
}

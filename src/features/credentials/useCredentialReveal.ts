import { useCallback, useLayoutEffect, useRef, useState } from "react";
import { useAppLocked } from "../../app/appLockState";
import { useUi } from "../../app/store";
import { t } from "../../i18n";
import { vaultApi, type Credential, type CredentialAccount, type RevealedCredential } from "../../ipc/commands";
import { describeError } from "../../ui/errorText";

const REVEAL_SECONDS = 15;

export function useCredentialReveal(cred: Credential, account: CredentialAccount | undefined, locked: boolean, visible: boolean) {
  const pushToast = useUi((s) => s.pushToast);
  const appLocked = useAppLocked();
  const [revealed, setRevealed] = useState<RevealedCredential | null>(null);
  const [left, setLeft] = useState(0);
  const [revealing, setRevealing] = useState(false);
  const timerRef = useRef<number | null>(null);
  const pendingReveal = useRef<symbol | null>(null);

  const maskNow = useCallback(() => {
    pendingReveal.current = null;
    if (timerRef.current !== null) window.clearInterval(timerRef.current);
    timerRef.current = null;
    setRevealing(false);
    setRevealed(null);
    setLeft(0);
  }, []);

  // Two logins can share a credential. Only the view that requested a reveal may show its result.
  useLayoutEffect(() => {
    maskNow();
    const onVisibility = () => {
      if (document.hidden) maskNow();
    };
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      document.removeEventListener("visibilitychange", onVisibility);
      pendingReveal.current = null;
      if (timerRef.current !== null) window.clearInterval(timerRef.current);
      timerRef.current = null;
    };
  }, [
    account?.id, account?.kind, account?.name, account?.host, account?.port, account?.username,
    appLocked, cred.id, cred.kind, cred.updatedAt, locked, maskNow, visible,
  ]);

  const reveal = async () => {
    if (revealed !== null) {
      maskNow();
      return;
    }
    // A reveal may wait on an unlock prompt; a second click must not start a second countdown.
    if (pendingReveal.current || locked || appLocked || !visible || document.hidden) return;
    if (account && cred.kind !== "password") return;
    const request = Symbol();
    pendingReveal.current = request;
    setRevealing(true);
    try {
      const res = await vaultApi.revealCredential(cred.id);
      if (pendingReveal.current !== request || document.hidden) return;
      if (account && res.kind !== "password") {
        pushToast("error", t("The content was changed by another operation; refresh and try again"));
        return;
      }
      const deadline = Date.now() + REVEAL_SECONDS * 1000;
      setRevealed(res);
      setLeft(REVEAL_SECONDS);
      timerRef.current = window.setInterval(() => {
        const remaining = Math.ceil((deadline - Date.now()) / 1000);
        if (remaining <= 0) maskNow();
        else setLeft(remaining);
      }, 1000);
    } catch (e) {
      if (pendingReveal.current === request) pushToast("error", describeError(e));
    } finally {
      if (pendingReveal.current === request) {
        pendingReveal.current = null;
        setRevealing(false);
      }
    }
  };

  return { revealed, revealing, reveal, left, maskNow };
}

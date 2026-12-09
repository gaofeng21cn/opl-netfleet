import { useCallback, useState } from "react";
import type { PublicMobileBundle, Site, Source } from "../api.js";

export type ConfirmDialogState = {
  title: string;
  message: string;
  confirmLabel: string;
  danger?: boolean;
  action: () => Promise<void>;
} | null;

export function useModalRegistry() {
  const [connectOpen, setConnectOpen] = useState(false);
  const [renameSiteTarget, setRenameSiteTarget] = useState<Site | null>(null);
  const [subDialog, setSubDialog] = useState<{
    open: boolean;
    source: Source | null;
  }>({
    open: false,
    source: null,
  });
  const [mobileBundleDialog, setMobileBundleDialog] = useState<{
    open: boolean;
    bundle: PublicMobileBundle | null;
  }>({
    open: false,
    bundle: null,
  });
  const [issuedToken, setIssuedToken] = useState<{
    id: string;
    device_token: string;
  } | null>(null);
  const [issuedBundleToken, setIssuedBundleToken] = useState<{
    bundle: PublicMobileBundle;
    bundle_token: string;
  } | null>(null);
  const [confirmState, setConfirmState] = useState<ConfirmDialogState>(null);
  const [paletteOpen, setPaletteOpen] = useState(false);

  const modalOpen =
    connectOpen ||
    !!renameSiteTarget ||
    subDialog.open ||
    mobileBundleDialog.open ||
    !!issuedToken ||
    !!issuedBundleToken ||
    !!confirmState ||
    paletteOpen;

  const resetModals = useCallback(() => {
    setIssuedToken(null);
    setIssuedBundleToken(null);
    setConfirmState(null);
    setConnectOpen(false);
    setRenameSiteTarget(null);
    setSubDialog({ open: false, source: null });
    setMobileBundleDialog({ open: false, bundle: null });
    setPaletteOpen(false);
  }, []);

  const togglePalette = useCallback(() => {
    setPaletteOpen((prev) => !prev);
  }, []);

  return {
    connectOpen,
    setConnectOpen,
    renameSiteTarget,
    setRenameSiteTarget,
    subDialog,
    setSubDialog,
    mobileBundleDialog,
    setMobileBundleDialog,
    issuedToken,
    setIssuedToken,
    issuedBundleToken,
    setIssuedBundleToken,
    confirmState,
    setConfirmState,
    paletteOpen,
    setPaletteOpen,
    togglePalette,
    modalOpen,
    resetModals,
  };
}

export type ModalRegistry = ReturnType<typeof useModalRegistry>;

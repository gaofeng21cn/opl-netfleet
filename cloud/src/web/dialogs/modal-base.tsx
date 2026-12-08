import { useEffect, useRef, type MouseEvent, type ReactNode } from "react";
import { IconClose } from "../charts.js";

export function ModalDialog({
  open,
  title,
  labelledBy,
  onClose,
  initialFocusRef,
  className,
  children,
}: {
  open: boolean;
  title?: string;
  labelledBy: string;
  onClose: () => void;
  initialFocusRef?: { current: HTMLElement | null };
  className?: string;
  children: ReactNode;
}) {
  const ref = useRef<HTMLDialogElement>(null);

  useEffect(() => {
    const dialog = ref.current;
    if (!dialog) return;
    if (open && !dialog.open) {
      dialog.returnValue = "";
      dialog.showModal();
      if (initialFocusRef?.current) {
        initialFocusRef.current.focus();
      }
    } else if (!open && dialog.open) {
      dialog.close();
      dialog.returnValue = "";
    }
  }, [open, initialFocusRef]);

  function handleBackdropClick(event: MouseEvent<HTMLDialogElement>) {
    const dialog = ref.current;
    if (!dialog || "closedBy" in HTMLDialogElement.prototype) return;
    if (event.target !== dialog) return;
    const rect = dialog.getBoundingClientRect();
    const inside =
      rect.top <= event.clientY &&
      event.clientY <= rect.top + rect.height &&
      rect.left <= event.clientX &&
      event.clientX <= rect.left + rect.width;
    if (!inside) onClose();
  }

  return (
    <dialog
      ref={ref}
      {...({ closedby: "any" } as Record<string, string>)}
      aria-labelledby={labelledBy}
      className={className ? `modal ${className}` : "modal"}
      onClose={() => {
        if (ref.current) ref.current.returnValue = "";
        onClose();
      }}
      onClick={handleBackdropClick}
    >
      {title && (
        <header className="modal-head">
          <h2 id={labelledBy}>{title}</h2>
          <button
            type="button"
            className="icon-btn"
            aria-label="关闭弹窗"
            onClick={onClose}
          >
            <IconClose />
          </button>
        </header>
      )}
      {children}
    </dialog>
  );
}

export function ConfirmDialog({
  state,
  busy,
  onClose,
  onConfirm,
}: {
  state: {
    title: string;
    message: string;
    confirmLabel: string;
    danger?: boolean;
  } | null;
  busy: boolean;
  onClose: () => void;
  onConfirm: () => Promise<void> | void;
}) {
  const cancelRef = useRef<HTMLButtonElement>(null);

  return (
    <ModalDialog
      open={!!state}
      title={state?.title ?? "确认操作"}
      labelledBy="confirm-dialog-title"
      initialFocusRef={cancelRef}
      onClose={onClose}
      className="modal-sm"
    >
      {state && (
        <div className="modal-body">
          <p className="muted-copy">{state.message}</p>
          <footer className="modal-actions">
            <button
              ref={cancelRef}
              type="button"
              className="btn secondary"
              autoFocus
              disabled={busy}
              onClick={onClose}
            >
              取消
            </button>
            <button
              type="button"
              className={state.danger ? "btn danger" : "btn primary"}
              disabled={busy}
              onClick={() => void onConfirm()}
            >
              {busy ? "处理中…" : state.confirmLabel}
            </button>
          </footer>
        </div>
      )}
    </ModalDialog>
  );
}

import type { ReactNode } from "react";
import { Modal as HeroModal } from "@heroui/react";
import { cx } from "../../lib/utils";

export interface ModalProps {
  open: boolean;
  onClose: () => void;
  title?: ReactNode;
  children: ReactNode;
  footer?: ReactNode;
  showClose?: boolean;
  closeOnOverlay?: boolean;
}

/** 兼容全站既有 Modal 接口，底层统一采用 HeroUI v3 Modal。 */
export function Modal({
  open,
  onClose,
  title,
  children,
  footer,
  showClose = true,
  closeOnOverlay = true,
}: ModalProps) {
  return (
    <HeroModal>
      <HeroModal.Backdrop
        isOpen={open}
        isDismissable={closeOnOverlay}
        onOpenChange={(nextOpen) => {
          if (!nextOpen) onClose();
        }}
        className="z-[3000] backdrop-blur-sm"
      >
        <HeroModal.Container placement="center" size="md" className="p-2.5 sm:p-4">
          <HeroModal.Dialog className="max-h-[calc(100dvh-1.5rem-env(safe-area-inset-top)-env(safe-area-inset-bottom))] w-full max-w-[min(680px,96vw)] rounded-2xl p-0 sm:max-h-[calc(100dvh-2rem)]">
            {showClose ? <HeroModal.CloseTrigger className="top-3 right-3 sm:top-4 sm:right-4" /> : null}
            {title ? (
              <HeroModal.Header className="shrink-0 px-4 pt-4 pb-3 pr-11 sm:px-6 sm:pt-5">
                <HeroModal.Heading className="truncate text-base font-bold">{title}</HeroModal.Heading>
              </HeroModal.Header>
            ) : null}
            <HeroModal.Body className={cx("min-h-0 flex-1 overflow-y-auto px-4 pb-4 sm:px-6 sm:pb-5", !title && "pt-4 sm:pt-5")}>
              {children}
            </HeroModal.Body>
            {footer ? (
              <HeroModal.Footer className="shrink-0 flex-wrap gap-2.5 px-4 pb-4 sm:gap-3 sm:px-6 sm:pb-5">
                {footer}
              </HeroModal.Footer>
            ) : null}
          </HeroModal.Dialog>
        </HeroModal.Container>
      </HeroModal.Backdrop>
    </HeroModal>
  );
}

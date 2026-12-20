import { lazy, useEffect, useRef, useState, type ReactNode } from "react";
import { Dialog as DialogPrimitive } from "radix-ui";
import { setTerminalViewObscured } from "@/presence/activeSessionStore";
import { CatchUpContext, CatchUpOpenContext, CloseCatchUpContext } from "@/lib/useCatchUp";
import { Dialog, DialogPortal, DialogTitle } from "@/components/ui/dialog";
import { ContentBoundary } from "@/components/ContentBoundary";

const CatchUpSession = lazy(() => import("./CatchUp"));

export function CatchUpProvider({ children }: { children: ReactNode }) {
  const [open, setOpen] = useState(false);
  const opener = useRef<HTMLElement | null>(null);
  useEffect(() => {
    setTerminalViewObscured(open);
    return () => setTerminalViewObscured(false);
  }, [open]);
  function launch() {
    opener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    setOpen(true);
  }
  return (
    <CatchUpContext.Provider value={launch}>
      <CatchUpOpenContext.Provider value={open}>
        <Dialog open={open} onOpenChange={setOpen}>
          <CloseCatchUpContext.Provider value={() => setOpen(false)}>
            {children}
          </CloseCatchUpContext.Provider>
          {open && (
            <DialogPortal>
              <DialogPrimitive.Overlay className="fixed inset-0 z-50 bg-background" />
              <DialogPrimitive.Content
                data-kamacu-catch-up=""
                aria-describedby={undefined}
                className="fixed inset-0 z-50 flex h-dvh min-h-0 w-full flex-col overflow-hidden bg-background text-foreground outline-none"
                onCloseAutoFocus={(event) => {
                  event.preventDefault();
                  if (opener.current?.isConnected) opener.current.focus();
                }}
              >
                <ContentBoundary fallback={<DialogTitle className="p-6">Opening Catch up…</DialogTitle>}>
                  <CatchUpSession onClose={() => setOpen(false)} />
                </ContentBoundary>
              </DialogPrimitive.Content>
            </DialogPortal>
          )}
        </Dialog>
      </CatchUpOpenContext.Provider>
    </CatchUpContext.Provider>
  );
}

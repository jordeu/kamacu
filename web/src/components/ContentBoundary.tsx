import { Component, Suspense, type ReactNode } from "react";
import { Button } from "@/components/ui/button";

// A tab may outlive the version of the server that supplied its asset URLs.
// Keep navigation and other live terminals usable if a later import fails.
export class ContentBoundary extends Component<
  { children: ReactNode; fallback?: ReactNode },
  { failed: boolean }
> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  render() {
    if (this.state.failed) {
      return (
        <div role="alert" className="space-y-3 p-6 text-sm">
          <p>Kamacu couldn’t load this view. Check the server connection, then reload the page.</p>
          <Button variant="outline" onClick={() => window.location.reload()}>
            Reload page
          </Button>
        </div>
      );
    }
    return (
      <Suspense
        fallback={
          this.props.fallback ?? (
            <p role="status" className="p-6 text-muted-foreground">
              Loading…
            </p>
          )
        }
      >
        {this.props.children}
      </Suspense>
    );
  }
}

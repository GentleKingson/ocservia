import type { Page } from "@playwright/test";

export async function installEventSourceStub(
  page: Page,
  options?: { record?: boolean },
): Promise<void> {
  await page.addInitScript((record) => {
    const sources: Array<{
      url: string;
      closed: boolean;
      emitError: () => void;
    }> = [];
    class EventSourceStub {
      static readonly CONNECTING = 0;
      static readonly OPEN = 1;
      static readonly CLOSED = 2;
      readonly CONNECTING = 0;
      readonly OPEN = 1;
      readonly CLOSED = 2;
      readonly withCredentials = false;
      readonly readyState = 1;
      readonly url: string;
      onerror: ((event: Event) => void) | null = null;
      onmessage: ((event: MessageEvent) => void) | null = null;
      onopen: ((event: Event) => void) | null = null;
      private readonly entry?: {
        url: string;
        closed: boolean;
        emitError: () => void;
      };
      constructor(url: string | URL) {
        this.url = String(url);
        if (record) {
          this.entry = {
            url: this.url,
            closed: false,
            emitError: () => this.onerror?.(new Event("error")),
          };
          sources.push(this.entry);
        }
      }
      addEventListener(): void {}
      removeEventListener(): void {}
      dispatchEvent(): boolean {
        return true;
      }
      close(): void {
        if (this.entry) this.entry.closed = true;
      }
    }
    Object.defineProperty(window, "EventSource", { value: EventSourceStub });
    if (record) {
      Object.defineProperty(window, "__eventSources", { value: sources });
    }
  }, Boolean(options?.record));
}
